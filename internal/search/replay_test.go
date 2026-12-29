package search

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/nzb"
	"github.com/baunauhau/nzblnk-turbo/internal/pool"
	"github.com/baunauhau/nzblnk-turbo/internal/testkit"
)

// TestReplay replays recorded searches against the test server: the post's real hits
// (article numbers and subjects), the group's dates from the recorded date points, and a
// model of the server's answer times from the recorded request times, all scale times
// faster than real. It compares variants of the algorithm on the same cases and seeds.
// Only run by hand:
//
//	NZBL_REPLAY='<dir>/*.json' [NZBL_REPLAY_REPS=3] [NZBL_REPLAY_SCALE=10] \
//	  [NZBL_REPLAY_VARIANTS=old,slow,early4] go test -run TestReplay -v -timeout 2h ./internal/search/
//
// A case file comes from a debug log (a private tool turns it into JSON, see replayCase).
func TestReplay(t *testing.T) {
	pat := os.Getenv("NZBL_REPLAY")
	if pat == "" {
		t.Skip("NZBL_REPLAY not set")
	}
	files, _ := filepath.Glob(pat)
	if len(files) == 0 {
		t.Fatalf("no case files: %s", pat)
	}
	reps := envInt("NZBL_REPLAY_REPS", 3)
	scale := float64(envInt("NZBL_REPLAY_SCALE", 10))
	variants := replayVariants()
	if v := os.Getenv("NZBL_REPLAY_VARIANTS"); v != "" {
		var keep []replayVariant
		for _, name := range strings.Split(v, ",") {
			for _, x := range variants {
				if x.name == name {
					keep = append(keep, x)
				}
			}
		}
		variants = keep
	}
	sums := map[string]float64{}
	worst := map[string]float64{}
	for _, f := range files {
		c, err := loadReplayCase(f)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Printf("== %s (%d groups, %d hits)\n", c.Name, len(c.Groups), c.hits())
		for _, v := range variants {
			var runs []replayRun
			for rep := range reps {
				r := c.run(t, v, scale, int64(rep+1))
				runs = append(runs, r)
			}
			sort.Slice(runs, func(i, j int) bool { return runs[i].total < runs[j].total })
			m := runs[len(runs)/2]
			fmt.Printf("   %-8s total %6.1f s (min %6.1f max %6.1f)  subjects %6.1f  overview %5.1f  early %4d ranges  late %4d ranges  xover %4d chunks  lines %8d  %s\n",
				v.name, m.total, runs[0].total, runs[len(runs)-1].total, m.subjects, m.overview, m.early, m.late, m.xover, m.lines, m.result)
			sums[v.name] += m.total
			worst[v.name] = math.Max(worst[v.name], m.total)
		}
	}
	fmt.Println("== sum of the medians (real seconds)")
	for _, v := range variants {
		fmt.Printf("   %-8s %7.1f s, worst case %6.1f s\n", v.name, sums[v.name], worst[v.name])
	}
}

type replayVariant struct {
	name string
	set  func(o *ScanOptions, workers int)
}

func replayVariants() []replayVariant {
	return []replayVariant{
		{"old", func(o *ScanOptions, _ int) { o.noSide, o.noSlowCopies, o.eager = true, true, -1 }},
		{"slow", func(o *ScanOptions, _ int) { o.noSide, o.eager = true, -1 }},
		{"split", func(o *ScanOptions, _ int) { o.noSide, o.split, o.eager = true, true, -1 }},
		{"copies", func(o *ScanOptions, _ int) { o.noSide = true }},
		{"copsplit", func(o *ScanOptions, _ int) { o.noSide, o.split = true, true }},
		{"copearly", func(o *ScanOptions, w int) { o.sideMax = max(1, w/4) }}, // the default
		// scan chunks read as overview lines (ScanOptions.xover) on top of the default
		{"xscanhit", func(o *ScanOptions, w int) { o.sideMax, o.xover = max(1, w/4), "scanhit" }},
		{"xhit", func(o *ScanOptions, w int) { o.sideMax, o.xover = max(1, w/4), "hit" }},
		{"xnear", func(o *ScanOptions, w int) { o.sideMax, o.xover = max(1, w/4), "near" }},
		{"xall", func(o *ScanOptions, w int) { o.sideMax, o.xover = max(1, w/4), "all" }},
	}
}

func envInt(k string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(k)); err == nil && n > 0 {
		return n
	}
	return def
}

// replayCase is a recorded search (the JSON of the private tool replaycase).
type replayCase struct {
	Name                   string
	Header                 string
	From, To, Center, Also int64
	Exact                  bool
	Workers                int
	Groups                 []replayGroup
}

type replayGroup struct {
	Name           string
	First, Last    int
	Points         [][2]int64
	Hits           [][2]string
	ChunkQ, ProbeQ []float64
	OverviewLine   float64

	hits map[int]string
}

func loadReplayCase(path string) (*replayCase, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c replayCase
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for i := range c.Groups {
		g := &c.Groups[i]
		g.hits = map[int]string{}
		for _, h := range g.Hits {
			n, _ := strconv.Atoi(h[0])
			g.hits[n] = h[1]
		}
		g.Hits = nil
	}
	return &c, nil
}

func (c *replayCase) hits() (n int) {
	for _, g := range c.Groups {
		n += len(g.hits)
	}
	return n
}

type replayRun struct {
	total, subjects, overview float64 // real seconds (scaled back)
	early, late, lines, xover int
	result                    string
}

// dateAt: the date of article n, between the recorded points.
func (g *replayGroup) dateAt(n int) time.Time {
	p := g.Points
	if len(p) == 0 {
		return time.Unix(1_700_000_000+int64(n), 0)
	}
	i := sort.Search(len(p), func(i int) bool { return p[i][0] >= int64(n) })
	switch {
	case i == 0:
		return time.Unix(p[0][1], 0)
	case i == len(p):
		return time.Unix(p[len(p)-1][1], 0)
	}
	a, b := p[i-1], p[i]
	f := float64(int64(n)-a[0]) / float64(b[0]-a[0])
	return time.Unix(a[1]+int64(f*float64(b[1]-a[1])), 0)
}

// replayDead: the share of requests the server leaves unanswered (NZBL_REPLAY_DEAD, in
// per mille; default 35)
var replayDead = float64(envInt("NZBL_REPLAY_DEAD", 35)) / 1000

// replayXover: an overview request costs this many percent of a subject request of the
// same size (NZBL_REPLAY_XOVER; measured live 29.12.2026 with 40 connections and 2,500
// lines: about the same, so 100); "old" = the earlier model (overviewQ, measured with 10
// connections, apart from the subject requests).
var replayXover = func() float64 {
	v := os.Getenv("NZBL_REPLAY_XOVER")
	if v == "old" {
		return -1
	}
	return float64(envInt("NZBL_REPLAY_XOVER", 100)) / 100
}()

// overviewQ: quantiles 10/50/90/99/100 of an overview request of about 1,000 lines.
var overviewQ = []float64{0.25, 0.85, 3.2, 6.0, 7.5}

// quantile: the time at u (0..1) of the recorded quantiles 10/50/90/99/100 (0 taken as
// 0.7 x the 10 %).
func quantile(q []float64, u float64) float64 {
	at := []float64{0, 0.1, 0.5, 0.9, 0.99, 1}
	v := append([]float64{0.7 * q[0]}, q...)
	for i := 1; i < len(at); i++ {
		if u <= at[i] {
			return v[i-1] + (v[i]-v[i-1])*(u-at[i-1])/(at[i]-at[i-1])
		}
	}
	return v[len(v)-1]
}

func (c *replayCase) run(t *testing.T, v replayVariant, scale float64, seed int64) replayRun {
	var groups []testkit.Group
	byName := map[string]*replayGroup{}
	for i := range c.Groups {
		g := &c.Groups[i]
		byName[g.Name] = g
		groups = append(groups, testkit.Group{Name: g.Name, First: g.First, Last: g.Last, Article: func(n int) testkit.Article {
			a := testkit.DefaultArticle(n)
			if s, ok := g.hits[n]; ok {
				a.Subject = s
			}
			a.Date = g.dateAt(n)
			return a
		}})
	}
	var rmu sync.Mutex
	rnd := rand.New(rand.NewSource(seed))
	delay := func(group, cmd string, first, last int) time.Duration {
		g := byName[group]
		rmu.Lock()
		u := rnd.Float64()
		rmu.Unlock()
		q := g.ChunkQ
		if len(q) != 5 {
			q = []float64{0.2, 0.8, 2.5, 5, 8}
		}
		shape := quantile(q, u) / q[1] // around 1
		lines := float64(last - first + 1)
		var s float64
		switch cmd {
		case "XHDR":
			if lines <= 1000 && len(g.ProbeQ) == 5 {
				s = quantile(g.ProbeQ, u)
			} else {
				s = quantile(q, u) * math.Max(0.4, lines/2500)
			}
		case "XOVER":
			if replayXover > 0 {
				s = quantile(q, u) * math.Max(0.4, lines/2500) * replayXover
				break
			}
			// measured live 29.12.2026 (fresh ranges, 10 connections, 30 requests per size):
			// mostly a fixed time with a long tail, a little more for more lines
			s = quantile(overviewQ, u) * (0.7 + lines/2500)
		default: // dates
			s = 0.2 * shape
		}
		return time.Duration(s / scale * float64(time.Second))
	}
	// dead requests: no answer at all (measured live 29.12.2026: 21 of 594 with 40
	// connections, none of 150 with 10; the server gave up after 30 s)
	dead := func(cmd string, first, last int) (int, bool) {
		if cmd == "XHDR Date" {
			return 0, false
		}
		rmu.Lock()
		defer rmu.Unlock()
		return 0, rnd.Float64() < replayDead
	}
	s := testkit.Start(t, testkit.Options{MaxConns: c.Workers + 5, Groups: groups, Faults: testkit.Faults{DelayFor: delay, Stall: dead}})
	p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr(), Compress: true}, MaxConns: c.Workers})
	defer p.Close()
	sd := func(d time.Duration) time.Duration { return time.Duration(float64(d) / scale) }
	o := ScanOptions{HedgeAfter: sd(4 * time.Second), IdleHedge: sd(time.Second), DeadAfter: sd(8 * time.Second), stall: sd(20 * time.Second)}
	v.set(&o, c.Workers)
	var names []string
	for _, g := range c.Groups {
		names = append(names, g.Name)
	}
	req := FindRequest{Header: c.Header, Groups: names, From: time.Unix(c.From, 0), To: time.Unix(c.To, 0),
		Center: time.Unix(c.Center, 0), Workers: c.Workers, StopWhenComplete: true, Probing: true, ExactCenter: c.Exact, scan: o}
	if c.Also != 0 {
		req.Also = time.Unix(c.Also, 0)
	}
	t0 := time.Now()
	res, err := Find(context.Background(), p, req)
	r := replayRun{total: time.Since(t0).Seconds() * scale}
	if err != nil {
		r.result = "error: " + err.Error()
	}
	for _, g := range res.Groups {
		gr := g.Result
		r.subjects += gr.SubjectTime.Seconds() * scale
		r.overview += gr.OverviewTime.Seconds() * scale
		r.early += gr.EarlyRanges
		r.late += gr.OverviewRanges
		r.lines += gr.Subjects.Lines
		r.xover += gr.ScanXover
	}
	best := ""
	for _, n := range res.NZBs {
		if x := fmt.Sprintf("%d/%d files, %d/%d segments", n.Files.Len(), n.TotalFiles, n.Segments, n.TotalSegments); nzb.Complete(n) || best == "" {
			best = x
			if nzb.Complete(n) {
				break
			}
		}
	}
	if r.result == "" {
		r.result = best
	}
	return r
}
