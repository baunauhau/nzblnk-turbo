package tiles

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
)

//go:embed view.html
var viewHTML []byte

// FirstMonth: the view starts here (the oldest articles servers keep are from 2008).
const FirstMonth = "2009-01"

// ViewGroup is one group in the view: per month from FirstMonth to the current month.
type ViewGroup struct {
	Name     string    `json:"name"`
	Articles []float64 `json:"articles"` // estimated articles per month (0 = unknown or none)
	Rough    []bool    `json:"rough"`    // the estimate interpolates over more than a month
	Lanes    []int     `json:"lanes"`    // lanes read (0..Lanes)
	Imported []bool    `json:"imported"` // names from the local header index (extent unknown)
	Records  []int     `json:"records"`
	Bytes    []int64   `json:"bytes"`
}

// View is what the page shows.
type View struct {
	First       string      `json:"first"`
	Months      int         `json:"months"`
	Lanes       int         `json:"lanes"`
	Groups      []ViewGroup `json:"groups"`
	Connections int         `json:"connections"` // for the estimates
	Rate        int         `json:"rate"`        // subjects per second and connection (measured on old ranges)
	Network     bool        `json:"network"`     // false: no network yet
}

// monthIndex is the number of month m counted from first.
func monthIndex(first, m time.Time) int {
	return (m.Year()-first.Year())*12 + int(m.Month()) - int(first.Month())
}

// BuildView sums up the store and the date points of the cache for the page.
func BuildView(st *Store, cacheDir string, connections int, now time.Time) (View, error) {
	first, _ := MonthStart(FirstMonth)
	cur, _ := MonthStart(MonthOf(now))
	n := monthIndex(first, cur) + 1
	v := View{First: FirstMonth, Months: n, Lanes: Lanes, Connections: connections, Rate: 3000}
	groups := map[string]*ViewGroup{}
	get := func(name string) *ViewGroup {
		g := groups[name]
		if g == nil {
			g = &ViewGroup{Name: name, Articles: make([]float64, n), Rough: make([]bool, n), Lanes: make([]int, n),
				Imported: make([]bool, n), Records: make([]int, n), Bytes: make([]int64, n)}
			groups[name] = g
		}
		return g
	}
	// volumes: the date points of the server that has the most of them for the group
	best := map[string]datePoints{}
	servers, _ := os.ReadDir(filepath.Join(cacheDir, "dates"))
	for _, sv := range servers {
		files, _ := filepath.Glob(filepath.Join(cacheDir, "dates", sv.Name(), "*.txt"))
		dc := index.NewDateCache(filepath.Join(cacheDir, "dates"), sv.Name())
		for _, f := range files {
			name := strings.ToLower(strings.TrimSuffix(filepath.Base(f), ".txt"))
			pts := datePoints(dc.Points(name))
			if len(pts) > len(best[name]) {
				sort.Slice(pts, func(i, j int) bool { return pts[i].Date.Before(pts[j].Date) })
				best[name] = pts
			}
		}
	}
	for name, pts := range best {
		g := get(name)
		for i := 0; i < n; i++ {
			a, sa, ok1 := pts.atTime(first.AddDate(0, i, 0))
			b, sb, ok2 := pts.atTime(first.AddDate(0, i+1, 0))
			if !ok1 {
				continue // before the oldest point: nothing known (usually nothing kept)
			}
			if !ok2 {
				b, sb = pts[len(pts)-1].Article, 0
			}
			if b > a {
				g.Articles[i] = float64(b - a)
				g.Rough[i] = sa > 15*24*time.Hour || sb > 15*24*time.Hour
			}
		}
	}
	tiles, err := st.Tiles()
	if err != nil {
		return v, err
	}
	for _, t := range tiles {
		m, err := MonthStart(t.Month)
		if err != nil {
			continue
		}
		i := monthIndex(first, m)
		if i < 0 || i >= n {
			continue
		}
		g := get(t.Group)
		g.Lanes[i] = LaneCount(t.Lanes)
		g.Imported[i] = t.Imported
		g.Records[i] += t.Records
		g.Bytes[i] += t.Bytes
	}
	for _, g := range groups {
		v.Groups = append(v.Groups, *g)
	}
	sort.Slice(v.Groups, func(i, j int) bool { return v.Groups[i].Name < v.Groups[j].Name })
	return v, nil
}

// atTime is the article number at time t, interpolated; slack as in at.
func (p datePoints) atTime(t time.Time) (article int, slack time.Duration, ok bool) {
	i := sort.Search(len(p), func(i int) bool { return !p[i].Date.Before(t) })
	if i < len(p) && p[i].Date.Equal(t) {
		return p[i].Article, 0, true
	}
	if i == 0 || i == len(p) {
		return 0, 0, false
	}
	a, b := p[i-1], p[i]
	span := b.Date.Sub(a.Date)
	frac := float64(t.Sub(a.Date)) / float64(span)
	return a.Article + int(frac*float64(b.Article-a.Article)), span / 2, true
}

// LookupResult is a hit as the page shows it.
type LookupResult struct {
	Group      string  `json:"group"`
	Time       string  `json:"time"`
	SlackHours float64 `json:"slack_hours"`
	HashBits   int     `json:"hash_bits"`
}

// Handler serves the page and its data.
func Handler(st *Store, cacheDir string, connections int) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(viewHTML)
	})
	mux.HandleFunc("GET /api/view", func(w http.ResponseWriter, r *http.Request) {
		v, err := BuildView(st, cacheDir, connections, time.Now())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	})
	mux.HandleFunc("GET /api/lookup", func(w http.ResponseWriter, r *http.Request) {
		hits, err := st.Lookup(r.URL.Query().Get("h"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		out := []LookupResult{}
		for _, h := range hits {
			out = append(out, LookupResult{Group: h.Group, Time: h.Time.UTC().Format("2006-01-02 15:04"), SlackHours: h.SlackHours, HashBits: h.HashBits})
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(out)
	})
	return mux
}

// Serve runs the page on 127.0.0.1 (port 0 = any free one) until ctx ends; ready gets the
// address once it listens.
func Serve(ctx context.Context, port int, h http.Handler, ready func(url string)) error {
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	if ready != nil {
		ready("http://" + ln.Addr().String() + "/")
	}
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
