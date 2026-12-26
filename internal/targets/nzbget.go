package targets

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// NZBGet adds the NZB to an NZBGet queue (JSON-RPC method append, as nzb-monkey-go did).
type NZBGet struct {
	Host      string
	Port      int
	SSL       bool
	SkipCheck bool // do not verify the TLS certificate
	User      string
	Pass      string
	BasePath  string // when NZBGet runs below a path
	Category  string // when the link gives none
	AddPaused bool
	Priority  int          // -100 very low ... 0 normal ... 100 very high, 900 force
	Client    *http.Client // optional, for tests
}

func (n NZBGet) Name() string { return "NZBGet" }

func (n NZBGet) endpoint() string {
	scheme := "http"
	if n.SSL {
		scheme = "https"
	}
	host := n.Host
	if n.Port > 0 {
		host += ":" + strconv.Itoa(n.Port)
	}
	p := strings.Trim(n.BasePath, "/")
	if p != "" {
		p = "/" + p
	}
	return scheme + "://" + host + p + "/jsonrpc"
}

// Send appends the NZB and returns its id in the queue.
func (n NZBGet) Send(ctx context.Context, nzb []byte, m Meta) (string, error) {
	cat := m.Category
	if cat == "" {
		cat = n.Category
	}
	// PPParameters: NZBGet takes each key of the object as a parameter name (a list of
	// {Name, Value} would become the parameters "Name" and "Value")
	pp := map[string]string{}
	if m.Password != "" {
		pp["*unpack:password"] = m.Password
	}
	body, err := json.Marshal(map[string]any{
		"version": "1.1",
		"id":      1,
		"method":  "append",
		"params": []any{
			FileName(m.Title, 200) + ".nzb",        // NZBFilename
			base64.StdEncoding.EncodeToString(nzb), // Content
			cat,                                    // Category
			n.Priority,                             // Priority
			false,                                  // AddToTop
			n.AddPaused,                            // AddPaused
			"",                                     // DupeKey
			0,                                      // DupeScore
			"ALL",                                  // DupeMode: a click is meant, add it even if NZBGet knows the post
			pp,                                     // PPParameters
		},
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.endpoint(), bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if n.User != "" || n.Pass != "" {
		req.SetBasicAuth(n.User, n.Pass)
	}
	resp, err := httpClient(n.Client, n.SkipCheck).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return "", fmt.Errorf("NZBGet: %s: check username and password in [nzbget]", resp.Status)
	case resp.StatusCode != http.StatusOK:
		return "", fmt.Errorf("NZBGet: %s", resp.Status)
	}
	var r struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return "", fmt.Errorf("NZBGet: unexpected answer: %w", err)
	}
	if r.Error != nil {
		return "", fmt.Errorf("NZBGet: %s", r.Error.Message)
	}
	var id int
	if err := json.Unmarshal(r.Result, &id); err != nil || id <= 0 {
		return "", fmt.Errorf("NZBGet: not added (answer %s)", strings.TrimSpace(string(r.Result)))
	}
	return strconv.Itoa(id), nil
}

// httpClient is c, or a client with a timeout (and, if asked, no certificate check).
func httpClient(c *http.Client, skipCheck bool) *http.Client {
	if c != nil {
		return c
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if skipCheck {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // the user asked for it
	}
	return &http.Client{Timeout: 60 * time.Second, Transport: tr}
}
