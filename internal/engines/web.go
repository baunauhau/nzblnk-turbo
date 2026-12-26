package engines

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Tensai75/nzbparser"
)

// UserAgent is sent to the web engines.
var UserAgent = "nzblnk-turbo"

// Time limits of a web request: the answer must start within webTimeout; after that it is
// cut only when nothing arrives for webIdle (a large NZB on a busy line takes longer than
// any fixed limit) or after webMax in all.
const (
	webTimeout = 30 * time.Second
	webIdle    = 30 * time.Second
	webMax     = 10 * time.Minute
)

// web is an engine that finds an id on a search page and downloads the NZB for it.
type web struct {
	name     string
	base     string // scheme and host, replaced in tests
	search   string // path and query, %s = escaped header
	download string // path, %s = id
	id       func(body []byte) (string, error)
	client   *http.Client
	// time limits; zero = the defaults above (tests set them shorter)
	timeout, idle, maxTime time.Duration
	// login: where the login is configured, named when the engine refuses it
	login string
}

func (w *web) Name() string { return w.name }

func or(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

func (w *web) get(ctx context.Context, u string) ([]byte, error) {
	return w.do(ctx, http.MethodGet, u, nil, nil)
}

// do sends a request (body and header may be nil) and reads the answer within the time
// limits.
func (w *web) do(ctx context.Context, method, u string, body io.Reader, header http.Header) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, or(w.maxTime, webMax))
	defer cancel()
	var stalled atomic.Bool
	timer := time.AfterFunc(or(w.timeout, webTimeout), func() { stalled.Store(true); cancel() })
	defer timer.Stop()
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("User-Agent", UserAgent)
	resp, err := w.client.Do(req)
	if err != nil {
		if stalled.Load() {
			return nil, fmt.Errorf("no answer within %s", or(w.timeout, webTimeout))
		}
		return nil, err
	}
	defer resp.Body.Close()
	idle := or(w.idle, webIdle)
	timer.Reset(idle)
	out, err := io.ReadAll(io.LimitReader(idleReader{resp.Body, timer, idle}, 256<<20))
	if err != nil {
		if stalled.Load() {
			return nil, fmt.Errorf("no data for %s", idle)
		}
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized && w.login != "" {
		return nil, fmt.Errorf("%s: %s: check %s", w.name, resp.Status, w.login)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", w.name, resp.Status)
	}
	return out, nil
}

// idleReader restarts the idle timer whenever data arrives.
type idleReader struct {
	r     io.Reader
	timer *time.Timer
	idle  time.Duration
}

func (r idleReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if n > 0 {
		r.timer.Reset(r.idle)
	}
	return n, err
}

func (w *web) Search(ctx context.Context, q Query) (*nzbparser.Nzb, error) {
	body, err := w.get(ctx, w.base+fmt.Sprintf(w.search, url.QueryEscape(q.Header)))
	if err != nil {
		return nil, fmt.Errorf("%s search: %w", w.name, err)
	}
	id, err := w.id(body)
	if err != nil {
		return nil, err
	}
	body, err = w.get(ctx, w.base+fmt.Sprintf(w.download, id))
	if err != nil {
		return nil, fmt.Errorf("%s download: %w", w.name, err)
	}
	n, err := nzbparser.ParseString(string(body))
	if err != nil {
		return nil, fmt.Errorf("%s: not an NZB: %w", w.name, err)
	}
	if n.Files.Len() == 0 {
		return nil, fmt.Errorf("%s: the NZB is empty", w.name)
	}
	return n, nil
}

// NZBIndex searches nzbindex.com (JSON API, first result).
func NZBIndex() Engine {
	return &web{name: "NZBIndex", base: "https://nzbindex.com", search: "/api/search?q=%s",
		download: "/api/download/%s.nzb", client: &http.Client{},
		id: func(body []byte) (string, error) {
			var r struct {
				Data struct {
					Content []struct {
						ID json.RawMessage `json:"id"`
					} `json:"content"`
				} `json:"data"`
			}
			if err := json.Unmarshal(body, &r); err != nil {
				return "", fmt.Errorf("NZBIndex: unexpected answer: %w", err)
			}
			if len(r.Data.Content) == 0 || len(r.Data.Content[0].ID) == 0 {
				return "", ErrNotFound
			}
			id := strings.Trim(string(r.Data.Content[0].ID), `"`) // number or string
			if id == "" || id == "null" {
				return "", ErrNotFound
			}
			if !reID.MatchString(id) { // an object, an array or anything else: not an id
				return "", fmt.Errorf("NZBIndex: unexpected answer: id %.40q", id)
			}
			return url.PathEscape(id), nil
		}}
}

var (
	reBinsearch = regexp.MustCompile(`href="/details/([^"]+)"`)
	reID        = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

// Binsearch searches binsearch.info (HTML, first result).
func Binsearch() Engine {
	return &web{name: "Binsearch", base: "https://binsearch.info", search: "/search?q=%s",
		download: "/nzb?%s=on", client: &http.Client{},
		id: func(body []byte) (string, error) {
			m := reBinsearch.FindSubmatch(body)
			if m == nil {
				return "", ErrNotFound
			}
			return url.QueryEscape(string(m[1])), nil
		}}
}
