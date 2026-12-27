// Package stats keeps two local records of the requests, for tuning the search later:
// the widths of the posts found per group (always, without names), and, if switched on,
// a log of every request with its header, what was found and how long it took. Nothing
// leaves the computer.
package stats

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Tensai75/nzbparser"
)

// Source is one source asked for a request.
type Source struct {
	Engine  string  `json:"engine"`
	Widen   int     `json:"widen,omitempty"` // the window was this many times as wide
	Seconds float64 `json:"seconds"`
	Result  string  `json:"result"` // e.g. "10/10 files", "nothing found", "failed"
}

// Span is where a direct search found the post in one group.
type Span struct {
	Group    string  `json:"group"`
	Articles int     `json:"articles"` // from its first to its last article, others between included
	Rate     float64 `json:"rate"`     // articles per second of the group there (0 = unknown)
}

// Record is one request.
type Record struct {
	Time       time.Time `json:"time"` // when it ended
	Header     string    `json:"header"`
	LinkGroups []string  `json:"link_groups,omitempty"`
	LinkDate   string    `json:"link_date,omitempty"` // YYYY-MM-DD, or to the minute (UTC) if exact
	// DateEntered: the link had no date, the user typed LinkDate
	DateEntered bool `json:"date_entered,omitempty"`
	// Outcome: complete, incomplete, rejected (too much missing), nothing, cancelled, error
	Outcome string   `json:"outcome"`
	Engine  string   `json:"engine,omitempty"` // the source of the NZB
	Seconds float64  `json:"seconds"`          // the whole request
	Sources []Source `json:"sources,omitempty"`
	// the post, if one was found
	PostTime    string   `json:"post_time,omitempty"` // its first file, UTC
	PostGroups  []string `json:"post_groups,omitempty"`
	Files       int      `json:"files,omitempty"`
	TotalFiles  int      `json:"total_files,omitempty"`
	Segments    int      `json:"segments,omitempty"`
	GB          float64  `json:"gb,omitempty"`
	SpanSeconds int64    `json:"span_seconds,omitempty"` // from its first to its last file
	Spans       []Span   `json:"spans,omitempty"`

	first int64
	bytes int64
}

// SetPost fills in the post from its NZB.
func (r *Record) SetPost(n *nzbparser.Nzb) {
	if n == nil {
		return
	}
	var first, last int
	groups := map[string]bool{}
	for _, f := range n.Files {
		if f.Date > 0 && (first == 0 || f.Date < first) {
			first = f.Date
		}
		last = max(last, f.Date)
		for _, g := range f.Groups {
			groups[strings.ToLower(g)] = true
		}
	}
	r.PostGroups = r.PostGroups[:0]
	for g := range groups {
		r.PostGroups = append(r.PostGroups, g)
	}
	sort.Strings(r.PostGroups)
	if first > 0 {
		r.first = int64(first)
		r.PostTime = time.Unix(r.first, 0).UTC().Format("2006-01-02 15:04")
		r.SpanSeconds = int64(last - first)
	}
	r.Files, r.TotalFiles, r.Segments, r.bytes = len(n.Files), n.TotalFiles, n.Segments, n.Bytes
	r.GB = float64(int64(float64(n.Bytes)/1e7)) / 100
}

// Log writes the records into Dir: widths.tsv always, found.jsonl only with Found.
type Log struct {
	Dir   string
	Found bool
	// MaxWidthBytes: widths.tsv is cut to its newer half beyond this (0 = 4 MB)
	MaxWidthBytes int64
}

var mu sync.Mutex

// Add writes one request. Errors are returned for the debug log; they never stop a request.
func (l Log) Add(r Record) error {
	if l.Dir == "" {
		return nil
	}
	mu.Lock()
	defer mu.Unlock()
	if err := os.MkdirAll(l.Dir, 0o700); err != nil {
		return err
	}
	var errs []error
	if r.first > 0 && r.Outcome != "rejected" {
		if err := l.addWidths(r); err != nil {
			errs = append(errs, err)
		}
	}
	if l.Found {
		b, err := json.Marshal(r)
		if err == nil {
			err = appendFile(filepath.Join(l.Dir, "found.jsonl"), append(b, '\n'))
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("stats: %v", errs)
	}
	return nil
}

// WidthsHeader is the first line of widths.tsv.
const WidthsHeader = "# group\tpost (unix)\tsegments\tbytes\tspan seconds\tarticles\tarticles per second\n"

// addWidths: one line per group of the post (no names): when, how big, how long the upload
// took, and, from a direct search, how many articles of the group it spanned.
func (l Log) addWidths(r Record) error {
	spans := map[string]Span{}
	for _, s := range r.Spans {
		spans[strings.ToLower(s.Group)] = s
	}
	var b bytes.Buffer
	for _, g := range r.PostGroups {
		s := spans[g]
		fmt.Fprintf(&b, "%s\t%d\t%d\t%d\t%d\t%d\t%.0f\n", g, r.first, r.Segments, r.bytes, r.SpanSeconds, s.Articles, s.Rate)
	}
	path := filepath.Join(l.Dir, "widths.tsv")
	limit := l.MaxWidthBytes
	if limit <= 0 {
		limit = 4 << 20
	}
	if fi, err := os.Stat(path); err == nil && fi.Size() > limit {
		if err := cutHalf(path); err != nil {
			return err
		}
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		b = *bytes.NewBuffer(append([]byte(WidthsHeader), b.Bytes()...))
	}
	return appendFile(path, b.Bytes())
}

func appendFile(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// cutHalf keeps the newer half of the lines (and the header line).
func cutHalf(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	var lines []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if t := sc.Text(); t != "" && !strings.HasPrefix(t, "#") {
			lines = append(lines, t)
		}
	}
	f.Close()
	if err := sc.Err(); err != nil {
		return err
	}
	keep := lines[len(lines)/2:]
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(WidthsHeader+strings.Join(keep, "\n")+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
