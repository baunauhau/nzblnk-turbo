package tiles

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/search"
	"github.com/baunauhau/nzblnk-turbo/internal/testkit"
)

// crawlServer: 100,000 articles 20 s apart from 1 August 2016, a post of 150 articles in
// the middle, every other article a subject of its own.
func crawlServer(t *testing.T, faults ...testkit.Faults) (*Crawler, *Store) {
	base := time.Date(2016, 8, 1, 0, 0, 0, 0, time.UTC)
	g := testkit.Group{Name: "alt.binaries.test", First: 1, Last: 100_000, Article: func(n int) testkit.Article {
		a := testkit.DefaultArticle(n)
		a.Date = base.Add(time.Duration(n) * 20 * time.Second)
		if n >= 50_000 && n < 50_150 {
			f := (n-50_000)/50 + 1
			a.Subject = fmt.Sprintf(`Garden.Photos.2016 [%d/3] - "garden.photos.2016.part%d.rar" yEnc (%d/50)`, f, f, (n-50_000)%50+1)
		}
		return a
	}}
	o := testkit.Options{Groups: []testkit.Group{g}, MaxConns: 8}
	if len(faults) > 0 {
		o.Faults = faults[0]
	}
	s := testkit.Start(t, o)
	cache := t.TempDir()
	st := NewStore(filepath.Join(cache, "tiles"))
	cr := NewCrawler(st, nntp.Config{Addr: s.Addr(), Compress: true, DialTimeout: 5 * time.Second}, "test", 4,
		func(server string) search.DateCache { return index.NewDateCache(filepath.Join(cache, "dates"), server) })
	cr.Now = func() time.Time { return time.Date(2016, 9, 15, 0, 0, 0, 0, time.UTC) }
	return cr, st
}

func waitJobs(t *testing.T, cr *Crawler) []Job {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		jobs := cr.Jobs()
		busy := false
		for _, j := range jobs {
			busy = busy || j.State == StateQueued || j.State == StateRunning
		}
		if !busy {
			return jobs
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("jobs did not finish")
	return nil
}

func TestCrawl(t *testing.T) {
	cr, st := crawlServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go cr.Run(ctx)
	// the day of the post (article 50,000 is 1,000,000 s after the start: 12 August 13:46)
	if _, err := cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-08-12"}); err != nil {
		t.Fatal(err)
	}
	j := waitJobs(t, cr)[0]
	if j.State != StateDone || j.Read < 4_320 || j.Read > 7_000 || j.Total != j.Read || j.Names == 0 {
		t.Fatalf("day: %+v", j)
	}
	if d := DaysRead(st, "alt.binaries.test", "2016-08"); d != 1<<11 {
		t.Fatalf("days %b", d)
	}
	hits, _ := st.Lookup("Garden.Photos.2016")
	want := time.Date(2016, 8, 1, 0, 0, 0, 0, time.UTC).Add(50_000 * 20 * time.Second).Truncate(time.Minute)
	if len(hits) != 1 || !hits[0].Time.Equal(want) || hits[0].HashBits != 64 {
		t.Fatalf("%+v want %s", hits, want)
	}
	if c := Candidates(hits); len(c) != 1 || c[0].Weak {
		t.Fatalf("%+v", c)
	}
	// the rest of the month: the other days only
	cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-08"})
	jobs := waitJobs(t, cr)
	if j := jobs[1]; j.State != StateDone || j.Read < 95_000 || j.Read > 97_000 || j.Note == "" {
		t.Fatalf("month: %+v", j)
	}
	if d := DaysRead(st, "alt.binaries.test", "2016-08"); d != AllDays("2016-08") {
		t.Fatalf("days %b", d)
	}
	// single subjects are not kept
	if n := len(jobsNames(st)); n > 10 {
		t.Fatalf("%d names kept", n)
	}
	cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-08"})
	if j := waitJobs(t, cr)[2]; j.State != StateDone || j.Note != "already read" {
		t.Fatalf("%+v", j)
	}
}

func jobsNames(st *Store) []Record {
	sfs, _ := st.shards("alt.binaries.test")
	var out []Record
	for _, sf := range sfs {
		out = append(out, make([]Record, sf.n)...)
	}
	return out
}

func TestCrawlYearMapCancel(t *testing.T) {
	cr, _ := crawlServer(t)
	jobs, err := cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016"})
	if err != nil || len(jobs) != 9 || jobs[0].Month != "2016-01" || jobs[8].Month != "2016-09" {
		t.Fatalf("%v %+v", err, jobs)
	}
	cr.Cancel(0)
	for _, j := range cr.Jobs() {
		if j.State != StateCancelled {
			t.Fatalf("%+v", j)
		}
	}
	for _, bad := range []JobSpec{{Kind: "x", Group: "a.b"}, {Kind: KindCrawl, Group: "../a", Span: "2016-08"},
		{Kind: KindCrawl, Group: "a.b", Span: "2016-13"}, {Kind: KindCrawl, Group: "a.b", Span: "2016-09-15"},
		{Kind: KindCrawl, Group: "a.b", Span: "2016-10"}, {Kind: KindCrawl, Group: "a.b"}} {
		if _, err := cr.Add(bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go cr.Run(ctx)
	cr.Add(JobSpec{Kind: KindMap, Group: "alt.binaries.test"})
	all := waitJobs(t, cr)
	if j := all[len(all)-1]; j.State != StateDone || j.Kind != KindMap {
		t.Fatalf("%+v", j)
	}
	if pts := cr.Dates("test").Points("alt.binaries.test"); len(pts) < 2 {
		t.Fatalf("%d date points", len(pts))
	}
	// a running job is cancelled
	cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-08"})
	for cr.Jobs()[len(cr.Jobs())-1].State == StateQueued {
		time.Sleep(time.Millisecond)
	}
	cr.Cancel(0)
	if j := waitJobs(t, cr); j[len(j)-1].State != StateCancelled && j[len(j)-1].State != StateDone {
		t.Fatalf("%+v", j[len(j)-1])
	}
}

// A part that hangs is read again, a slow part gets a second copy: the month is read
// completely once and in about the time of the fast parts.
func TestCrawlSlowParts(t *testing.T) {
	var mu sync.Mutex
	asked := map[int]int{} // XOVER of a part: times asked
	count := func(first int) int {
		mu.Lock()
		defer mu.Unlock()
		asked[first]++
		return asked[first]
	}
	const hang, slow = 40_001, 60_001 // parts of 20,000 (the month starts at article 1)
	cr, st := crawlServer(t, testkit.Faults{
		Stall: func(cmd string, first, last int) (int, bool) {
			return 10, cmd == "XOVER" && first == hang && count(first) == 1
		},
		DelayFor: func(group, cmd string, first, last int) time.Duration {
			if cmd == "XOVER" && first == slow && count(first) == 1 {
				return 8 * time.Second
			}
			return 0
		},
	})
	cr.Hedge = Hedge{After: 300 * time.Millisecond, Stall: 4 * time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go cr.Run(ctx)
	cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-08"})
	j := waitJobs(t, cr)[0]
	if j.State != StateDone || j.Read < 100_000 || j.Read > 100_100 {
		t.Fatalf("%+v", j)
	}
	mu.Lock()
	defer mu.Unlock()
	if asked[hang] < 2 || asked[slow] < 2 {
		t.Fatalf("parts not read again: %v", asked)
	}
	if hits, _ := st.Lookup("Garden.Photos.2016"); len(hits) != 1 {
		t.Fatalf("%+v", hits)
	}
}

func TestOnDays(t *testing.T) {
	start := time.Date(2016, 8, 1, 0, 0, 0, 0, time.UTC)
	days := uint64(1<<11 | 1<<12) // 12 and 13 August
	for _, c := range []struct {
		t  time.Time
		ok bool
	}{
		{time.Date(2016, 8, 12, 0, 0, 0, 0, time.UTC), true},
		{time.Date(2016, 8, 13, 23, 59, 0, 0, time.UTC), true},
		{time.Date(2016, 8, 11, 23, 30, 0, 0, time.UTC), true}, // within the edge
		{time.Date(2016, 8, 11, 20, 0, 0, 0, time.UTC), false},
		{time.Date(2016, 8, 14, 2, 0, 0, 0, time.UTC), false},
		{time.Date(2016, 7, 31, 23, 30, 0, 0, time.UTC), false},
		{time.Time{}, true},
	} {
		if onDays(c.t, start, days) != c.ok {
			t.Errorf("%s: %v", c.t, !c.ok)
		}
	}
}
