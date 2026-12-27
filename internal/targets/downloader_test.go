package targets

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSameProvider(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"news.example.com", "news.example.com", true},
		{"News.Example.com.", "news.example.com", true},
		{"news.example.com", "ssl-eu.example.com", true},
		{"news.example.com", "news.example.net", false},
		{"example.com", "news.example.com", true},
		{"10.0.0.1", "10.0.0.2", false},
		{"10.0.0.1", "10.0.0.1", true},
		{"", "news.example.com", false},
	} {
		if got := SameProvider(c.a, c.b); got != c.want {
			t.Errorf("%q %q: %v", c.a, c.b, got)
		}
	}
}

// fakeSAB answers mode=queue, get_config, status and records the other calls.
type fakeSAB struct {
	mu       sync.Mutex
	paused   bool
	pauseInt string
	status   string
	jobs     int
	calls    []string
	noConfig bool // get_config refused (an API key without config rights)
}

func (f *fakeSAB) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	q := r.URL.Query()
	if q.Get("apikey") != "key" || q.Get("output") != "json" {
		json.NewEncoder(w).Encode(map[string]any{"status": false, "error": "API Key Incorrect"})
		return
	}
	mode := q.Get("mode")
	switch mode {
	case "queue":
		json.NewEncoder(w).Encode(map[string]any{"queue": map[string]any{"status": f.status, "paused": f.paused,
			"pause_int": f.pauseInt, "noofslots_total": f.jobs}})
	case "get_config":
		if f.noConfig {
			json.NewEncoder(w).Encode(map[string]any{"status": false, "error": "API Key Required"})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"config": map[string]any{"servers": []map[string]any{
			{"name": "main", "displayname": "Main", "host": "news.example.com"},
			{"name": "fill", "displayname": "fill.other.net", "host": "fill.other.net"}}}})
	case "status":
		json.NewEncoder(w).Encode(map[string]any{"status": map[string]any{"servers": []map[string]any{
			{"servername": "Main", "serveractive": true, "serveractiveconn": 30, "servertotalconn": 45},
			{"servername": "fill.other.net", "serveractive": true, "serveractiveconn": 2, "servertotalconn": 8}}}})
	default:
		f.calls = append(f.calls, mode+" "+q.Get("name")+" "+q.Get("value"))
		switch {
		case mode == "config" && q.Get("name") == "set_pause":
			f.paused, f.pauseInt = true, q.Get("value")+":00"
		case mode == "resume":
			f.paused, f.pauseInt = false, "0"
		}
		json.NewEncoder(w).Encode(map[string]any{"status": true})
	}
}

func sabFor(t *testing.T, f *fakeSAB) SABnzbd {
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	return SABnzbd{Host: u.Hostname(), Port: port, APIKey: "key"}
}

func TestSABnzbdDownloader(t *testing.T) {
	ctx := context.Background()
	f := &fakeSAB{status: "Downloading", pauseInt: "0", jobs: 2}
	s := sabFor(t, f)
	st, err := s.State(ctx, "ssl.example.com")
	if err != nil || !st.Downloading || st.Paused || st.Conns != 45 || st.Open != 30 {
		t.Fatalf("%+v %v", st, err)
	}
	if st, _ := s.State(ctx, "news.third.org"); st.Conns != 0 || st.Open != 0 {
		t.Fatalf("other provider: %+v", st)
	}
	if err := s.Pause(ctx, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := s.Disconnect(ctx); err != nil {
		t.Fatal(err)
	}
	if st, _ := s.State(ctx, "news.example.com"); !st.Paused || !st.Timed || st.Downloading {
		t.Fatalf("after pause: %+v", st)
	}
	if err := s.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.calls, "|"); got != "config set_pause 5|disconnect  |resume  " {
		t.Fatalf("calls %q", got)
	}
	// a pause by hand has no resume time
	f.paused, f.pauseInt, f.status = true, "0", "Paused"
	if st, _ := s.State(ctx, "news.example.com"); !st.Paused || st.Timed {
		t.Fatalf("pause by hand: %+v", st)
	}
	// without config rights the display names are compared
	f.noConfig = true
	if st, _ := s.State(ctx, "fill.other.net"); st.Conns != 8 {
		t.Fatalf("by display name: %+v", st)
	}
	s.APIKey = "wrong"
	if _, err := s.State(ctx, "news.example.com"); err == nil || !strings.Contains(err.Error(), "API Key Incorrect") ||
		strings.Contains(err.Error(), "wrong") {
		t.Fatalf("bad key: %v", err)
	}
}

// fakeNZBGet answers status and config and records the other methods.
type fakeNZBGet struct {
	mu      sync.Mutex
	paused  bool
	resume  int64
	standBy bool
	calls   []string
}

func (f *fakeNZBGet) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, _ := io.ReadAll(r.Body)
	var req struct {
		Method string
		Params []any
	}
	json.Unmarshal(raw, &req)
	var result any = true
	switch req.Method {
	case "status":
		result = map[string]any{"DownloadPaused": f.paused, "ServerStandBy": f.standBy, "ResumeTime": f.resume}
	case "config":
		result = []map[string]string{
			{"Name": "Server1.Host", "Value": "news.example.com"}, {"Name": "Server1.Connections", "Value": "40"},
			{"Name": "Server1.Active", "Value": "yes"},
			{"Name": "Server2.Host", "Value": "eu.example.com"}, {"Name": "Server2.Connections", "Value": "5"},
			{"Name": "Server2.Active", "Value": "no"},
			{"Name": "Server3.Host", "Value": "news.other.net"}, {"Name": "Server3.Connections", "Value": "8"},
			{"Name": "MainDir", "Value": "/x"}}
	default:
		p, _ := json.Marshal(req.Params)
		f.calls = append(f.calls, req.Method+string(p))
		switch req.Method {
		case "pausedownload":
			f.paused, f.resume = true, 0
		case "scheduleresume":
			f.resume = time.Now().Unix() + 300
		case "resumedownload":
			f.paused, f.resume = false, 0
		}
	}
	json.NewEncoder(w).Encode(map[string]any{"version": "1.1", "result": result})
}

func TestNZBGetDownloader(t *testing.T) {
	ctx := context.Background()
	f := &fakeNZBGet{}
	srv := httptest.NewServer(f)
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	n := NZBGet{Host: u.Hostname(), Port: port}
	st, err := n.State(ctx, "news.example.com")
	if err != nil || !st.Downloading || st.Paused || st.Conns != 40 || st.Open != -1 {
		t.Fatalf("%+v %v", st, err)
	}
	if err := n.Pause(ctx, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	if st, _ := n.State(ctx, "news.example.com"); !st.Paused || !st.Timed {
		t.Fatalf("after pause: %+v", st)
	}
	if err := n.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.calls, "|"); got != "pausedownload[]|scheduleresume[300]|resumedownload[]" {
		t.Fatalf("calls %q", got)
	}
	f.standBy = true
	if st, _ := n.State(ctx, "news.example.com"); st.Downloading {
		t.Fatalf("idle: %+v", st)
	}
}
