package targets

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DownloaderState is what a downloader does now, as far as a news server is concerned.
type DownloaderState struct {
	Downloading bool // it downloads now (not paused, and data comes)
	Paused      bool
	// Timed: paused with a time to resume, as Pause sets it. A pause by hand has none (in
	// both programs pausing by hand clears that time), so a pause that is not timed is
	// not ours and is left alone.
	Timed bool
	// Conns: the connections of its active servers at the news server's provider
	Conns int
	// Open: of them, the ones connected now; -1 when the downloader does not say
	Open int
}

// Downloader is a SABnzbd or NZBGet that can be paused while nzblnk-turbo reads from the
// same news server.
type Downloader interface {
	Name() string
	// State for the news server host.
	State(ctx context.Context, host string) (DownloaderState, error)
	// Pause pauses the downloads; the downloader resumes by itself after d. Calling it
	// again moves that time.
	Pause(ctx context.Context, d time.Duration) error
	// Disconnect closes the downloader's connections at once, where it can (SABnzbd);
	// NZBGet closes unused ones by itself after a few seconds.
	Disconnect(ctx context.Context) error
	Resume(ctx context.Context) error
}

// SameProvider: hosts of one provider (the same last two labels, or the same address)
// share the plan's connections.
func SameProvider(a, b string) bool {
	a, b = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(a)), "."), strings.TrimSuffix(strings.ToLower(strings.TrimSpace(b)), ".")
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	if net.ParseIP(a) != nil || net.ParseIP(b) != nil {
		return false
	}
	return domain(a) == domain(b)
}

func domain(h string) string {
	parts := strings.Split(h, ".")
	if len(parts) <= 2 {
		return h
	}
	return strings.Join(parts[len(parts)-2:], ".")
}

// --- SABnzbd ---

// api calls the SABnzbd API (GET, output=json) and decodes the answer into out.
func (s SABnzbd) api(ctx context.Context, q url.Values, out any) error {
	q.Set("output", "json")
	q.Set("apikey", s.APIKey)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.endpoint()+"?"+q.Encode(), nil)
	if err != nil {
		return s.clean(err)
	}
	if s.BasicUser != "" {
		req.SetBasicAuth(s.BasicUser, s.BasicPass)
	}
	resp, err := httpClient(s.Client, s.SkipCheck).Do(req)
	if err != nil {
		return s.clean(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("SABnzbd: %s", resp.Status)
	}
	var e struct {
		Status *bool  `json:"status"`
		Error  string `json:"error"`
	}
	if json.Unmarshal(raw, &e) == nil && e.Error != "" {
		return fmt.Errorf("SABnzbd: %s", e.Error)
	}
	if out == nil {
		if e.Status != nil && !*e.Status {
			return fmt.Errorf("SABnzbd: %s refused", q.Get("mode"))
		}
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("SABnzbd: unexpected answer to %s: %w", q.Get("mode"), err)
	}
	return nil
}

func (s SABnzbd) State(ctx context.Context, host string) (DownloaderState, error) {
	var st DownloaderState
	var q struct {
		Queue struct {
			Status   string `json:"status"`
			Paused   bool   `json:"paused"`
			PauseInt string `json:"pause_int"`
			Jobs     int    `json:"noofslots_total"`
		} `json:"queue"`
	}
	if err := s.api(ctx, url.Values{"mode": {"queue"}, "limit": {"1"}}, &q); err != nil {
		return st, err
	}
	st.Paused = q.Queue.Paused
	st.Timed = st.Paused && q.Queue.PauseInt != "" && q.Queue.PauseInt != "0"
	// "Downloading" only while data comes: jobs in the queue may start any moment
	st.Downloading = !st.Paused && (q.Queue.Status == "Downloading" || q.Queue.Jobs > 0)
	// the hosts of the servers (the full API key is needed for this); without them the
	// display names are compared, which SABnzbd sets to the host unless changed
	hosts := map[string]string{} // display name -> host
	var c struct {
		Config struct {
			Servers []struct {
				Name        string `json:"name"`
				DisplayName string `json:"displayname"`
				Host        string `json:"host"`
			} `json:"servers"`
		} `json:"config"`
	}
	if s.api(ctx, url.Values{"mode": {"get_config"}, "section": {"servers"}}, &c) == nil {
		for _, sv := range c.Config.Servers {
			hosts[sv.DisplayName], hosts[sv.Name] = sv.Host, sv.Host
		}
	}
	var status struct {
		Status struct {
			Servers []struct {
				Name   string `json:"servername"`
				Active bool   `json:"serveractive"`
				Open   int    `json:"serveractiveconn"`
				Total  int    `json:"servertotalconn"`
			} `json:"servers"`
		} `json:"status"`
	}
	if err := s.api(ctx, url.Values{"mode": {"status"}, "skip_dashboard": {"1"}}, &status); err != nil {
		return st, err
	}
	for _, sv := range status.Status.Servers {
		h, ok := hosts[sv.Name]
		if !ok {
			h = sv.Name
		}
		if !SameProvider(h, host) {
			continue
		}
		if sv.Active {
			st.Conns += sv.Total
		}
		st.Open += sv.Open
	}
	return st, nil
}

func (s SABnzbd) Pause(ctx context.Context, d time.Duration) error {
	min := max(1, int((d+time.Minute-1)/time.Minute))
	return s.api(ctx, url.Values{"mode": {"config"}, "name": {"set_pause"}, "value": {strconv.Itoa(min)}}, nil)
}

func (s SABnzbd) Disconnect(ctx context.Context) error {
	return s.api(ctx, url.Values{"mode": {"disconnect"}}, nil)
}

func (s SABnzbd) Resume(ctx context.Context) error {
	return s.api(ctx, url.Values{"mode": {"resume"}}, nil)
}

// --- NZBGet ---

// rpc calls an NZBGet JSON-RPC method and decodes its result into out.
func (n NZBGet) rpc(ctx context.Context, method string, params []any, out any) error {
	if params == nil {
		params = []any{}
	}
	body, err := json.Marshal(map[string]any{"version": "1.1", "id": 1, "method": method, "params": params})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.endpoint(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if n.User != "" || n.Pass != "" {
		req.SetBasicAuth(n.User, n.Pass)
	}
	resp, err := httpClient(n.Client, n.SkipCheck).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("NZBGet: %s", resp.Status)
	}
	var r struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return fmt.Errorf("NZBGet: unexpected answer to %s: %w", method, err)
	}
	if r.Error != nil {
		return fmt.Errorf("NZBGet: %s: %s", method, r.Error.Message)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(r.Result, out); err != nil {
		return fmt.Errorf("NZBGet: unexpected result of %s: %w", method, err)
	}
	return nil
}

func (n NZBGet) State(ctx context.Context, host string) (DownloaderState, error) {
	st := DownloaderState{Open: -1}
	var s struct {
		DownloadPaused bool
		ServerStandBy  bool
		ResumeTime     int64
	}
	if err := n.rpc(ctx, "status", nil, &s); err != nil {
		return st, err
	}
	st.Paused = s.DownloadPaused
	st.Timed = st.Paused && s.ResumeTime > 0
	st.Downloading = !st.Paused && !s.ServerStandBy
	var cfg []struct{ Name, Value string }
	if err := n.rpc(ctx, "config", nil, &cfg); err != nil {
		return st, err
	}
	type server struct {
		host   string
		conns  int
		active bool
	}
	servers := map[string]*server{}
	for _, o := range cfg {
		id, key, ok := strings.Cut(o.Name, ".")
		if !ok || !strings.HasPrefix(strings.ToLower(id), "server") {
			continue
		}
		sv := servers[id]
		if sv == nil {
			sv = &server{active: true}
			servers[id] = sv
		}
		switch strings.ToLower(key) {
		case "host":
			sv.host = o.Value
		case "connections":
			sv.conns, _ = strconv.Atoi(o.Value)
		case "active":
			sv.active = !strings.EqualFold(o.Value, "no")
		}
	}
	for _, sv := range servers {
		if sv.active && SameProvider(sv.host, host) {
			st.Conns += sv.conns
		}
	}
	return st, nil
}

func (n NZBGet) Pause(ctx context.Context, d time.Duration) error {
	// pausedownload clears a resume time: so the time is set after it
	if err := n.rpc(ctx, "pausedownload", nil, nil); err != nil {
		return err
	}
	return n.rpc(ctx, "scheduleresume", []any{max(1, int(d/time.Second))}, nil)
}

func (n NZBGet) Disconnect(ctx context.Context) error { return nil }

func (n NZBGet) Resume(ctx context.Context) error {
	return n.rpc(ctx, "resumedownload", nil, nil)
}
