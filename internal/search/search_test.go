package search

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/match"
	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/nzb"
	"github.com/baunauhau/nzblnk-turbo/internal/pool"
	"github.com/baunauhau/nzblnk-turbo/internal/testkit"
)

// postGroup has a post of 3 files x 20 segments at every 7th article from 300,000 on,
// between other posts.
func postGroup() testkit.Group {
	const start = 300_000
	return testkit.Group{Name: "alt.binaries.test", First: 1, Last: 600_000, Article: func(n int) testkit.Article {
		a := testkit.DefaultArticle(n)
		if k := n - start; k >= 0 && k%7 == 0 && k/7 < 60 {
			file, seg := k/7/20+1, k/7%20+1
			a.Subject = fmt.Sprintf(`Hörbuch Sammlung – 2023 [%d/3] - "abc%d.part%d.rar" yEnc (%d/20)`, file, file, file, seg)
			a.From = "poster@example.com"
		}
		return a
	}}
}

func TestSearchFindsPost(t *testing.T) {
	g := postGroup()
	stall := func(cmd string, first, last int) (int, bool) { return 30, first == 300_001 } // first try of the post's chunk hangs
	s := testkit.Start(t, testkit.Options{User: "u", Pass: "p", MaxConns: 8, Groups: []testkit.Group{g},
		Faults: testkit.Faults{Compress4K: true, Stall: stall}})
	p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr(), User: "u", Pass: "p", Compress: true}, MaxConns: 8})
	defer p.Close()
	var last Progress
	t0 := time.Now()
	res, err := Search(context.Background(), p, Request{
		Group: g.Name, Header: "Hörbuch Sammlung – 2023", First: 1, Last: 600_000, Center: 280_000,
		Workers: 8, StopWhenComplete: true, Stall: 5 * time.Second,
		Progress: func(pr Progress) { last = pr },
		scan:     ScanOptions{HedgeAfter: 100 * time.Millisecond, IdleHedge: 50 * time.Millisecond},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.NZBs) != 1 {
		t.Fatalf("%d NZBs", len(res.NZBs))
	}
	n := res.NZBs[0]
	if n.Files.Len() != 3 || n.Segments != 60 || !nzb.Complete(n) {
		t.Fatalf("NZB: %d files, %d segments, complete %v", n.Files.Len(), n.Segments, nzb.Complete(n))
	}
	if !last.Complete || last.Files != 3 || res.Hits != 60 {
		t.Fatalf("progress %+v, hits %d", last, res.Hits)
	}
	// stopped once complete: the hanging chunk was taken over, the range not read to the end
	// (how far the other workers got meanwhile depends on the machine's speed)
	if !res.Subjects.Stopped || res.Subjects.Hedges == 0 || res.Subjects.Lines >= 500_000 {
		t.Fatalf("did not stop early: %+v", res.Subjects)
	}
	if time.Since(t0) > 15*time.Second { // (the stop is checked above; this only catches a hang)
		t.Fatalf("took %s", time.Since(t0))
	}
	f := n.Files[0]
	if f.Poster != "poster@example.com" || f.Groups[0] != g.Name || len(f.Segments) != 20 || f.Segments[0].Number != 1 {
		t.Fatalf("file %+v", f)
	}
}

func TestSearchNothing(t *testing.T) {
	g := testkit.Group{Name: "alt.binaries.test", First: 1, Last: 50_000}
	s := testkit.Start(t, testkit.Options{Groups: []testkit.Group{g}})
	p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr(), Compress: true}, MaxConns: 4})
	defer p.Close()
	res, err := Search(context.Background(), p, Request{Group: g.Name, Header: "not there", First: 1, Last: 50_000, Workers: 4})
	if err != nil || res.Hits != 0 || len(res.NZBs) != 0 || res.Subjects.Lines != 50_000 {
		t.Fatalf("err %v, %+v", err, res)
	}
}

func TestHitRanges(t *testing.T) {
	hits := map[int]string{}
	for _, n := range []int{10, 20, 1500, 2600, 2700, 9000} {
		hits[n] = "s"
	}
	got := fmt.Sprint(hitRanges(hits))
	if got != "[[10 20] [1500 1500] [2600 2700] [9000 9000]]" {
		t.Fatalf("ranges %s", got)
	}
	for n := 20_000; n < 25_000; n += 10 {
		hits[n] = "s"
	}
	for _, r := range hitRanges(hits) {
		if r[1]-r[0] >= overviewSpan+overviewGap {
			t.Fatalf("range too long: %v", r)
		}
	}
}

// TestSearchLoadsEarly: the files of a post lie far apart; once the first is complete, its
// overview lines are read while the scan looks for the others. The NZB is the whole post.
func TestSearchLoadsEarly(t *testing.T) {
	g := testkit.Group{Name: "alt.binaries.test", First: 1, Last: 600_000, Article: func(n int) testkit.Article {
		a := testkit.DefaultArticle(n)
		for file, at := range []int{300_000, 330_000, 360_000} {
			if k := n - at; k >= 0 && k%5 == 0 && k/5 < 20 {
				a.Subject = fmt.Sprintf(`Far Apart Post [%d/3] - "far.part%d.rar" yEnc (%d/20)`, file+1, file+1, k/5+1)
			}
		}
		return a
	}}
	s := testkit.Start(t, testkit.Options{MaxConns: 4, Groups: []testkit.Group{g},
		Faults: testkit.Faults{DelayFor: func(_, cmd string, _, _ int) time.Duration {
			if cmd == "XHDR" {
				return 20 * time.Millisecond
			}
			return 0
		}}})
	p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr(), Compress: true}, MaxConns: 4})
	defer p.Close()
	w := &loadWatch{}
	res, err := Search(context.Background(), p, Request{Group: g.Name, Header: "Far Apart Post", First: 1, Last: 600_000,
		Center: 300_000, Workers: 4, StopWhenComplete: true, Watch: w, scan: ScanOptions{Chunk: 2500}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.NZBs) != 1 || res.NZBs[0].Segments != 60 || !nzb.Complete(res.NZBs[0]) {
		t.Fatalf("NZBs %d, %+v", len(res.NZBs), res)
	}
	if res.EarlyRanges == 0 || res.Subjects.Side == 0 {
		t.Fatalf("nothing loaded early: %+v", res)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.queued == 0 || w.read < res.EarlyRanges {
		t.Fatalf("watch: %d ranges queued, %d read", w.queued, w.read)
	}
}

type loadWatch struct {
	nopWatch
	mu           sync.Mutex
	queued, read int
}

func (w *loadWatch) LoadQueued(string, int, int) { w.mu.Lock(); w.queued++; w.mu.Unlock() }
func (w *loadWatch) LoadRead(string, int, int)   { w.mu.Lock(); w.read++; w.mu.Unlock() }

// nopWatch is a Watcher that does nothing (tests embed it and keep what they look at).
type nopWatch struct{}

func (nopWatch) DatesStart(string, int, int, []time.Time, []DatePoint) {}
func (nopWatch) DateProbe(string, int)                                 {}
func (nopWatch) DateAnswer(string, int, time.Time)                     {}
func (nopWatch) DatesDone(string, []Bracket, error)                    {}
func (nopWatch) ScanStart(string, int, int, int, [2]int)               {}
func (nopWatch) ScanSample(string, int, int, int)                      {}
func (nopWatch) ScanRead(string, int, int)                             {}
func (nopWatch) ScanHit(string, int)                                   {}
func (nopWatch) ScanPost(string, []match.FileProgress, int)            {}
func (nopWatch) ScanNote(string, string)                               {}
func (nopWatch) ScanDone(string, error)                                {}
func (nopWatch) LoadQueued(string, int, int)                           {}
func (nopWatch) LoadRead(string, int, int)                             {}

// TestSearchUncounted: a post whose subjects name no file count ([n/N]) is taken as found
// once its files are complete and the articles around them hold no other file; the scan
// does not read the whole window.
func TestSearchUncounted(t *testing.T) {
	g := testkit.Group{Name: "alt.binaries.test", First: 1, Last: 600_000, Article: func(n int) testkit.Article {
		a := testkit.DefaultArticle(n)
		if k := n - 300_000; k >= 0 && k%5 == 0 && k/5 < 40 {
			a.Subject = fmt.Sprintf(`xq7 "nocount1234.part%d.rar" yEnc (%d/10)`, k/5/10+1, k/5%10+1)
		}
		return a
	}}
	s := testkit.Start(t, testkit.Options{MaxConns: 4, Groups: []testkit.Group{g}})
	p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr(), Compress: true}, MaxConns: 4})
	defer p.Close()
	res, err := Search(context.Background(), p, Request{Group: g.Name, Header: "nocount1234", First: 1, Last: 600_000,
		Center: 300_000, Workers: 4, StopWhenComplete: true, scan: ScanOptions{Chunk: 2500}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Uncounted || res.UncountedFiles != 4 || len(res.NZBs) != 1 || res.NZBs[0].Segments != 40 || !nzb.Complete(res.NZBs[0]) {
		t.Fatalf("uncounted %v (%d files), NZBs %d, %+v", res.Uncounted, res.UncountedFiles, len(res.NZBs), res.Subjects)
	}
	if !res.Subjects.Stopped || res.Subjects.Lines > 60_000 {
		t.Fatalf("read too much: %+v", res.Subjects)
	}
}

func TestSplitRanges(t *testing.T) {
	got := splitRanges([][2]int{{1, 2000}, {5000, 5100}}, 5, 250)
	if fmt.Sprint(got) != "[[1 500] [501 1000] [1001 1500] [1501 2000] [5000 5100]]" {
		t.Fatalf("%v", got)
	}
	if got := splitRanges([][2]int{{1, 400}}, 8, 250); len(got) != 1 {
		t.Fatalf("split below a piece: %v", got)
	}
	if got := splitRanges([][2]int{{1, 8000}}, 3, 250); len(got) != 3 {
		t.Fatalf("not n: %v", got)
	}
}

// TestSearchXoverModes: scan chunks read as overview lines (ScanOptions.xover, replay
// variants) build the same NZB; the hits they read need no overview read afterwards.
func TestSearchXoverModes(t *testing.T) {
	g := postGroup()
	s := testkit.Start(t, testkit.Options{MaxConns: 8, Groups: []testkit.Group{g}, Faults: testkit.Faults{Compress4K: true}})
	p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr(), Compress: true}, MaxConns: 8})
	defer p.Close()
	for _, mode := range []string{"", "scanhit", "hit", "near", "all"} {
		t.Run("mode="+mode, func(t *testing.T) {
			res, err := Search(context.Background(), p, Request{
				Group: g.Name, Header: "Hörbuch Sammlung – 2023", First: 1, Last: 600_000, Center: 280_000,
				Workers: 8, StopWhenComplete: true, Stall: 5 * time.Second, ProbeSpacing: 20_000,
				scan: ScanOptions{HedgeAfter: 100 * time.Millisecond, IdleHedge: 50 * time.Millisecond, Chunk: 2500, xover: mode},
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(res.NZBs) != 1 || res.NZBs[0].Segments != 60 || res.NZBs[0].Files.Len() != 3 || !nzb.Complete(res.NZBs[0]) {
				t.Fatalf("NZBs %d, %+v", len(res.NZBs), res)
			}
			switch mode {
			case "":
				if res.ScanXover != 0 {
					t.Fatalf("%d chunks as overview", res.ScanXover)
				}
			case "all":
				if res.ScanXover == 0 || res.OverviewRanges != 0 || res.EarlyRanges != 0 {
					t.Fatalf("all: %d chunks as overview, %d ranges after, %d early", res.ScanXover, res.OverviewRanges, res.EarlyRanges)
				}
			} // (the other modes switch after a hit: whether a chunk is still left then depends on timing)
		})
	}
}
