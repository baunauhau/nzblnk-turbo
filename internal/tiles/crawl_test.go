package tiles

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/search"
	"github.com/baunauhau/nzblnk-turbo/internal/share"
	"github.com/baunauhau/nzblnk-turbo/internal/testkit"
)

// crawlServer: 100,000 articles 20 s apart from 1 August 2016, a post of 150 articles in
// the middle, every other article a subject of its own.
func crawlServer(t *testing.T, faults ...testkit.Faults) (*Crawler, *Store) {
	cr, st, _ := crawlServer2(t, faults...)
	return cr, st
}

func crawlServer2(t *testing.T, faults ...testkit.Faults) (*Crawler, *Store, *testkit.Server) {
	return crawlServerTuned(t, nil, faults...)
}

func crawlServerTuned(t *testing.T, tune func(*testkit.Options), faults ...testkit.Faults) (*Crawler, *Store, *testkit.Server) {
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
	if tune != nil {
		tune(&o)
	}
	s := testkit.Start(t, o)
	cache := t.TempDir()
	st := NewStore(filepath.Join(cache, "tiles"))
	cr := NewCrawler(st, nntp.Config{Addr: s.Addr(), Compress: true, DialTimeout: 5 * time.Second}, "test", 4,
		func(server string) search.DateCache { return index.NewDateCache(filepath.Join(cache, "dates"), server) })
	cr.Now = func() time.Time { return time.Date(2016, 9, 15, 0, 0, 0, 0, time.UTC) }
	return cr, st, s
}

func waitJobs(t *testing.T, cr *Crawler) []Job {
	t.Helper()
	deadline := time.Now().Add(120 * time.Second) // slow under -race with all packages at once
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
	runCrawler(t, ctx, cr)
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
	if j := jobs[1]; j.State != StateDone || j.Read < 95_000 || j.Read > 120_000 || j.Note == "" {
		t.Fatalf("month: %+v", j)
	}
	if d := DaysRead(st, "alt.binaries.test", "2016-08"); d != AllDays("2016-08") {
		t.Fatalf("days %b", d)
	}
	// the test articles are files of one article "(1/1)": each name is kept
	if n := len(jobsNames(st)); n < 90_000 || !strings.Contains(jobs[1].Note, " seen once, in the first part of a file)") {
		t.Fatalf("%d names kept, note %q", n, jobs[1].Note)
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
	runCrawler(t, ctx, cr)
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
	// the parts (a day each here) holding these articles hang or are slow the first time
	hang, slow := -1, -1
	cr, st := crawlServer(t, testkit.Faults{
		Stall: func(cmd string, first, last int) (int, bool) {
			if cmd != "XOVER" || first > 45_000 || last < 45_000 {
				return 0, false
			}
			mu.Lock()
			if hang < 0 {
				hang = first
			}
			mu.Unlock()
			return 10, count(first) == 1
		},
		DelayFor: func(group, cmd string, first, last int) time.Duration {
			if cmd != "XOVER" || first > 65_000 || last < 65_000 {
				return 0
			}
			mu.Lock()
			if slow < 0 {
				slow = first
			}
			mu.Unlock()
			if count(first) == 1 {
				return 8 * time.Second
			}
			return 0
		},
	})
	cr.Hedge = Hedge{After: 300 * time.Millisecond, Stall: 4 * time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runCrawler(t, ctx, cr)
	cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-08"})
	j := waitJobs(t, cr)[0]
	if j.State != StateDone || j.Read < 100_000 || j.Read > 125_000 {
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

// A paused read keeps the days it has done; resumed, it reads the rest. The day shards
// end up as one.
func TestCrawlPauseResume(t *testing.T) {
	cr, st := crawlServer(t, testkit.Faults{DelayFor: func(group, cmd string, first, last int) time.Duration {
		if cmd == "XOVER" && last-first > 1_000 {
			return 150 * time.Millisecond
		}
		return 0
	}})
	cr.SetConnections(1)
	cr.Hedge = Hedge{After: time.Minute}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runCrawler(t, ctx, cr)
	jobs, _ := cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-08"})
	id := jobs[0].ID
	deadline := time.Now().Add(20 * time.Second)
	for DayCount(DaysRead(st, "alt.binaries.test", "2016-08")) < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cr.Pause(id)
	for cr.Jobs()[0].State != StatePaused && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	got := DaysRead(st, "alt.binaries.test", "2016-08")
	if j := cr.Jobs()[0]; j.State != StatePaused || DayCount(got) < 3 || got == AllDays("2016-08") {
		t.Fatalf("%+v days %b", j, got)
	}
	cr.Resume(id)
	j := waitJobs(t, cr)[0]
	if j.State != StateDone || DaysRead(st, "alt.binaries.test", "2016-08") != AllDays("2016-08") {
		t.Fatalf("%+v", j)
	}
	if sfs, _ := st.shards("alt.binaries.test"); len(sfs) != 1 {
		t.Fatalf("%d shards", len(sfs))
	}
	if hits, _ := st.Lookup("Garden.Photos.2016"); len(hits) != 1 {
		t.Fatalf("%+v", hits)
	}
}

// While a search from a link runs on the same server, a read uses two connections and
// says so; afterwards it goes on with all, and nothing is lost or read twice.
func TestCrawlGivesWay(t *testing.T) {
	cr, st, srv := crawlServer2(t, testkit.Faults{DelayFor: func(group, cmd string, first, last int) time.Duration {
		if cmd == "XOVER" && last-first > 1_000 {
			return time.Second
		}
		return 0
	}})
	cr.MaxConns = 6
	cr.SetConnections(6)
	cr.Share = t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runCrawler(t, ctx, cr)
	cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-08"})
	deadline := time.Now().Add(20 * time.Second)
	for cr.Jobs()[0].Read == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	release := share.Search(cr.Share, "test")
	ok := false
	for time.Now().Before(deadline) {
		if j := cr.Jobs()[0]; j.Yielding && share.IndexConns(cr.Share, "test") == 2 && srv.Active() <= 2 {
			ok = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !ok {
		t.Fatalf("did not give way: %+v, index says %d, server has %d", cr.Jobs()[0], share.IndexConns(cr.Share, "test"), srv.Active())
	}
	release()
	j := waitJobs(t, cr)[0]
	if j.State != StateDone || j.Yielding || DaysRead(st, "alt.binaries.test", "2016-08") != AllDays("2016-08") || j.Read > 125_000 {
		t.Fatalf("%+v", j)
	}
	if share.IndexConns(cr.Share, "test") != 0 {
		t.Fatal("index still says it reads")
	}
}

// TestCrawlLeavesDownloader: while a downloader holds connections on the provider, a read
// uses only the plan's rest, and all again once it is done.
func TestCrawlLeavesDownloader(t *testing.T) {
	cr, st, srv := crawlServer2(t, testkit.Faults{DelayFor: func(group, cmd string, first, last int) time.Duration {
		if cmd == "XOVER" && last-first > 1_000 {
			return time.Second
		}
		return 0
	}})
	cr.MaxConns = 6
	cr.SetConnections(6)
	var others atomic.Int32
	others.Store(4)
	cr.Others = func() int { return int(others.Load()) }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runCrawler(t, ctx, cr)
	cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-08"})
	// from the start: the date lookup too, before the first read
	deadline := time.Now().Add(20 * time.Second)
	most, samples := 0, 0
	for (cr.Jobs()[0].Read == 0 || samples < 50) && time.Now().Before(deadline) {
		most = max(most, srv.Active())
		if cr.Jobs()[0].Read > 0 {
			samples++
		}
		time.Sleep(20 * time.Millisecond)
	}
	if most > 2 || !cr.Jobs()[0].Yielding {
		t.Fatalf("used %d connections beside the downloader: %+v", most, cr.Jobs()[0])
	}
	others.Store(0)
	j := waitJobs(t, cr)[0]
	if j.State != StateDone || j.Yielding || DaysRead(st, "alt.binaries.test", "2016-08") != AllDays("2016-08") {
		t.Fatalf("%+v", j)
	}
}

func TestCrawlSpans(t *testing.T) {
	cr, _ := crawlServer(t)
	jobs, err := cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Spans: []string{"2016-07", "2016-08"}})
	if err != nil || len(jobs) != 2 || jobs[0].Month != "2016-07" || jobs[1].Month != "2016-08" {
		t.Fatalf("%v %+v", err, jobs)
	}
}

// TestCrawlDays: a day map gives every day of the month with articles a date point inside
// that day; the days after the newest article are counted as outside. A second run has
// nothing left to do. A map of one month and one of a year are accepted.
func TestCrawlDays(t *testing.T) {
	cr, _ := crawlServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runCrawler(t, ctx, cr)
	if _, err := cr.Add(JobSpec{Kind: KindDays, Group: "alt.binaries.test", Span: "2016-08"}); err != nil {
		t.Fatal(err)
	}
	j := waitJobs(t, cr)[0]
	if j.State != StateDone || !strings.Contains(j.Note, "points mapped") || !strings.Contains(j.Note, "outside") {
		t.Fatalf("%+v", j)
	}
	slots := map[int]bool{} // day*8 + slot
	for _, p := range cr.Dates("test").Points("alt.binaries.test") {
		if u := p.Date.UTC(); u.Month() == time.August {
			slots[u.Day()*8+u.Hour()/3] = true
		}
	}
	for d := 1; d <= 22; d++ { // the articles end on the 24th
		for k := 0; k < 8; k++ {
			if !slots[d*8+k] {
				t.Fatalf("no point on day %d in slot %d", d, k)
			}
		}
	}
	cr.Add(JobSpec{Kind: KindDays, Group: "alt.binaries.test", Span: "2016-08"})
	if j := waitJobs(t, cr)[1]; j.State != StateDone || !strings.HasPrefix(j.Note, "0 points mapped") {
		t.Fatalf("second run: %+v", j)
	}
	for _, sp := range []JobSpec{{Kind: KindMap, Group: "alt.binaries.test", Span: "2016-08"}, {Kind: KindMap, Group: "alt.binaries.test", Span: "2016"},
		{Kind: KindDays, Group: "alt.binaries.test", Span: "2016"}} {
		if _, err := cr.Add(sp); err != nil {
			t.Fatalf("%+v: %v", sp, err)
		}
	}
	for _, j := range waitJobs(t, cr)[2:] {
		if j.State != StateDone {
			t.Fatalf("%+v", j)
		}
	}
	for _, bad := range []JobSpec{{Kind: KindDays, Group: "alt.binaries.test"}, {Kind: KindDays, Group: "alt.binaries.test", Span: "2017"},
		{Kind: KindDays, Group: "alt.binaries.test", Span: "2016-13"}} {
		if _, err := cr.Add(bad); err == nil {
			t.Fatalf("%+v accepted", bad)
		}
	}
}

// TestCrawlFillsDates: a day read with names to keep leaves a date point in every slot of
// the day in the date cache.
func TestCrawlFillsDates(t *testing.T) {
	cr, _ := crawlServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runCrawler(t, ctx, cr)
	for _, day := range []string{"2016-08-12", "2016-08-05"} { // the post is on the 12th
		if _, err := cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: day}); err != nil {
			t.Fatal(err)
		}
	}
	for _, j := range waitJobs(t, cr) {
		if j.State != StateDone {
			t.Fatalf("%+v", j)
		}
	}
	slots := map[int]map[int]bool{}
	for _, p := range cr.Dates("test").Points("alt.binaries.test") {
		u := p.Date.UTC()
		if slots[u.Day()] == nil {
			slots[u.Day()] = map[int]bool{}
		}
		slots[u.Day()][u.Hour()/3] = true
	}
	if len(slots[12]) != 8 {
		t.Fatalf("day 12: slots %v", slots[12])
	}
}

func TestSlotPoints(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	var lines []seenLine
	for i := 0; i < 9; i++ { // slot 0: articles 100..108; 104 has a wrong clock (another slot)
		d := base.Add(time.Duration(i) * time.Minute)
		if i == 4 {
			d = base.Add(30 * time.Hour)
		}
		lines = append(lines, seenLine{date: d, article: 100 + i})
	}
	for i := 0; i < 3; i++ { // slot 1: too few lines
		lines = append(lines, seenLine{date: base.Add(4 * time.Hour), article: 200 + i})
	}
	pts := slotPoints(lines)
	if len(pts) != 1 || pts[0].Article != 105 || !pts[0].Date.Equal(base.Add(5*time.Minute)) {
		t.Fatalf("%v", pts)
	}
}

// Force runs a queued job at once: the running one is paused with its days done kept, the
// forced one finishes, then the queue goes on without the paused one.
func TestCrawlForce(t *testing.T) {
	cr, st := crawlServer(t, testkit.Faults{DelayFor: func(group, cmd string, first, last int) time.Duration {
		if cmd == "XOVER" && last-first > 1_000 {
			return 150 * time.Millisecond
		}
		return 0
	}})
	cr.SetConnections(1)
	cr.Hedge = Hedge{After: time.Minute}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runCrawler(t, ctx, cr)
	add := func(span string) int {
		jobs, err := cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: span})
		if err != nil || len(jobs) != 1 {
			t.Fatal(jobs, err)
		}
		return jobs[0].ID
	}
	first, mid, last := add("2016-08"), add("2016-08-30"), add("2016-08-31")
	deadline := time.Now().Add(20 * time.Second)
	for DayCount(DaysRead(st, "alt.binaries.test", "2016-08")) < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cr.Force(last)
	state := func(id int) Job {
		for _, j := range cr.Jobs() {
			if j.ID == id {
				return j
			}
		}
		return Job{}
	}
	for state(last).State != StateDone && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if j := state(first); j.State != StatePaused {
		t.Fatalf("the month: %+v", j)
	}
	if j := state(last); j.State != StateDone || DaysRead(st, "alt.binaries.test", "2016-08")&(1<<30) == 0 {
		t.Fatalf("the forced day: %+v", j)
	}
	for state(mid).State != StateDone && time.Now().Before(deadline) { // the queue goes on
		time.Sleep(10 * time.Millisecond)
	}
	if j := state(first); j.State != StatePaused {
		t.Fatalf("the month after the queue: %+v", j)
	}
}

// A further server reads jobs at the same time as the first; maps run on the first unless
// a job names the server; a server whose budget is read takes no more jobs.
func TestCrawlTwoServers(t *testing.T) {
	slow := testkit.Faults{DelayFor: func(group, cmd string, first, last int) time.Duration {
		if cmd == "XOVER" && last-first > 1_000 {
			return 100 * time.Millisecond
		}
		return 0
	}}
	cr, st, _ := crawlServer2(t, slow)
	_, _, s2 := crawlServer2(t, slow) // the same articles on another server
	b2 := &Backend{NNTP: nntp.Config{Addr: s2.Addr(), Compress: true, DialTimeout: 5 * time.Second}, Host: "second", MaxConns: 4}
	cr.More = []*Backend{b2}
	cr.Hedge = Hedge{After: time.Minute}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runCrawler(t, ctx, cr)
	for _, d := range []string{"2016-08-03", "2016-08-04", "2016-08-05", "2016-08-06"} {
		if _, err := cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: d}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := cr.Add(JobSpec{Kind: KindDays, Group: "alt.binaries.test", Span: "2016-08", Server: "nowhere"}); err == nil {
		t.Fatal("a map on an unknown server was taken")
	}
	both := false
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		on := map[string]bool{}
		for _, j := range cr.Jobs() {
			if j.State == StateRunning {
				on[j.Server] = true
			}
		}
		if on["test"] && on["second"] {
			both = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !both {
		t.Fatal("the two servers never read at the same time")
	}
	jobs := waitJobs(t, cr)
	by := map[string]int{}
	for _, j := range jobs {
		if j.State != StateDone {
			t.Fatalf("%+v", j)
		}
		by[j.Server]++
	}
	if by["test"] == 0 || by["second"] == 0 || b2.Read() == 0 {
		t.Fatalf("jobs by server %v, second read %d bytes", by, b2.Read())
	}
	if got := DaysRead(st, "alt.binaries.test", "2016-08"); got != 0b111100 {
		t.Fatalf("days %b", got)
	}
	// the budget is read: the second server takes no more jobs, the first reads them
	b2.Budget = 1
	cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-08-07"})
	cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-08-08"})
	for _, j := range waitJobs(t, cr)[len(jobs):] {
		if j.State != StateDone || j.Server != "test" {
			t.Fatalf("after the budget: %+v", j)
		}
	}
}

// TestNamesSingle: a name seen once is dropped, unless its file is a single article.
func TestNamesSingle(t *testing.T) {
	x := newNames(&progress{})
	at := time.Date(2016, 8, 2, 10, 0, 0, 0, time.UTC)
	x.add([]uint64{1}, at, false) // a random subject, once
	x.add([]uint64{2}, at, true)  // "book.epub" yEnc (1/1)
	x.add([]uint64{3}, at, false) // a file of two articles
	x.add([]uint64{3}, at.Add(time.Minute), false)
	if x.kept.find(1) != nil || x.kept.len() != 2 || *x.kept.find(2)&1 != 1 || *x.kept.find(3)&1 != 0 {
		t.Fatalf("kept %d", x.kept.len())
	}
}

// TestCrawlDatesBeside: a date job runs beside a read on the same server, not after it.
func TestCrawlDatesBeside(t *testing.T) {
	cr, _ := crawlServer(t, testkit.Faults{DelayFor: func(group, cmd string, first, last int) time.Duration {
		if cmd == "XOVER" && last-first > 1_000 {
			return 150 * time.Millisecond
		}
		return 0
	}})
	cr.SetConnections(6)
	cr.Hedge = Hedge{After: time.Minute}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runCrawler(t, ctx, cr)
	read, err := cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-08"})
	if err != nil {
		t.Fatal(err)
	}
	dates, err := cr.Add(JobSpec{Kind: KindDays, Group: "alt.binaries.test", Span: "2016-08"})
	if err != nil || len(read) != 1 || len(dates) != 1 {
		t.Fatal(read, dates, err)
	}
	state := func(id int) Job {
		for _, j := range cr.Jobs() {
			if j.ID == id {
				return j
			}
		}
		return Job{}
	}
	deadline := time.Now().Add(60 * time.Second)
	both := false // seen running at the same time
	for (state(dates[0].ID).State != StateDone || state(read[0].ID).State != StateDone) && time.Now().Before(deadline) {
		both = both || (state(dates[0].ID).State == StateRunning && state(read[0].ID).State == StateRunning)
		time.Sleep(5 * time.Millisecond)
	}
	if !both || state(dates[0].ID).State != StateDone || state(read[0].ID).State != StateDone {
		t.Fatalf("together %v: %+v\n%+v", both, state(read[0].ID), state(dates[0].ID))
	}
}

// TestCrawlCheck: a day read, then half its names lost (an older read that kept fewer):
// the check finds them missing and reads the day again, replacing it (no name twice).
func TestCrawlCheck(t *testing.T) {
	cr, st := crawlServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runCrawler(t, ctx, cr)
	g := "alt.binaries.test"
	if _, err := cr.Add(JobSpec{Kind: KindCrawl, Group: g, Span: "2016-08-03"}); err != nil {
		t.Fatal(err)
	}
	waitJobs(t, cr)
	full := len(jobsNames(st))
	// nothing missing: nothing queued
	cr.Add(JobSpec{Kind: KindCheck, Group: g})
	jobs := waitJobs(t, cr)
	if j := jobs[len(jobs)-1]; j.State != StateDone || !strings.HasPrefix(j.Note, "1 days checked: 0 of ") {
		t.Fatalf("%+v", j)
	}
	sfs, _ := st.shards(g)
	for _, sf := range sfs { // lose every second name
		data, _ := os.ReadFile(sf.path)
		sh, _ := Decode(data)
		var half []Record
		for i, r := range sh.Records {
			if i%2 == 0 {
				half = append(half, r)
			}
		}
		sh.Records, sh.Created = half, ""
		os.Remove(sf.path)
		st.Put(sh)
	}
	cr.Add(JobSpec{Kind: KindCheck, Group: g, Span: "2016-08"})
	jobs = waitJobs(t, cr)
	check, again := jobs[len(jobs)-2], jobs[len(jobs)-1]
	if !strings.Contains(check.Note, "read again: day 3") || again.Kind != KindCrawl || !again.Again || again.State != StateDone {
		t.Fatalf("%+v\n%+v", check, again)
	}
	// the same names, none twice (the day's edges may move a little: the second read
	// finds them with the date points the first one left)
	h, _ := st.Hashes(g, "2016-08")
	n := len(jobsNames(st))
	if n != len(h) || n < full*9/10 || n > full*11/10 || DaysRead(st, g, "2016-08") != 1<<2 {
		t.Fatalf("names %d (%d different, first read %d), days %b", n, len(h), full, DaysRead(st, g, "2016-08"))
	}
}

// TestDropDays: the records and marks of the days go; other days stay.
func TestDropDays(t *testing.T) {
	st := NewStore(t.TempDir())
	g := "alt.binaries.test"
	st.Put(Shard{Header: Header{Group: g, Month: "2016-08", HashBits: 64, Days: 1<<1 | 1<<2, Articles: 1000, Source: CrawlSource},
		Records: []Record{{Hash: 1, Minute: 1*1440 + 5}, {Hash: 2, Minute: 2*1440 + 5}}})
	st.Put(Shard{Header: Header{Group: g, Month: "2016-08", HashBits: 64, Days: 1 << 4, Articles: 300, Source: CrawlSource},
		Records: []Record{{Hash: 3, Minute: 4*1440 + 5}}})
	if err := st.DropDays(g, "2016-08", 1<<1|1<<4); err != nil {
		t.Fatal(err)
	}
	h, _ := st.Hashes(g, "2016-08")
	if DaysRead(st, g, "2016-08") != 1<<2 || len(h) != 1 || !h[2] {
		t.Fatalf("days %b, hashes %v", DaysRead(st, g, "2016-08"), h)
	}
}

// TestForget: reads and takes from the network of the days go, names from searches stay;
// a running read of the month refuses it.
func TestForget(t *testing.T) {
	st := NewStore(t.TempDir())
	g := "alt.binaries.test"
	st.Put(Shard{Header: Header{Group: g, Month: "2016-08", HashBits: 64, Days: 1<<1 | 1<<2, Articles: 1000, Source: CrawlSource},
		Records: []Record{{Hash: 1, Minute: 1*1440 + 5}, {Hash: 2, Minute: 2*1440 + 5}}})
	st.Put(Shard{Header: Header{Group: g, Month: "2016-08", HashBits: 64, Days: 1 << 2, Articles: 300, Source: PeerSource},
		Records: []Record{{Hash: 3, Minute: 2*1440 + 9}}})
	st.Put(Shard{Header: Header{Group: g, Month: "2016-08", HashBits: 64, Source: SearchSource},
		Records: []Record{{Hash: 4, Minute: 2*1440 + 7}}})
	month, days, ok := forgetSpan("2016-08-03")
	if !ok || month != "2016-08" || days != 1<<2 {
		t.Fatalf("span: %s %b %v", month, days, ok)
	}
	if err := st.Forget(g, month, days); err != nil {
		t.Fatal(err)
	}
	h, _ := st.Hashes(g, "2016-08")
	if DaysRead(st, g, "2016-08") != 1<<1 || len(h) != 2 || !h[1] || !h[4] {
		t.Fatalf("days %b, hashes %v", DaysRead(st, g, "2016-08"), h)
	}
	if m, d, ok := forgetSpan("2016-08"); !ok || m != "2016-08" || d&(1<<30) == 0 {
		t.Fatal("a month is all its days")
	}
	if _, _, ok := forgetSpan("2016-8-3"); ok {
		t.Fatal("not a day")
	}
	c := &Crawler{jobs: []*Job{{Kind: KindCrawl, Group: g, Month: "2016-08", State: StateRunning}}}
	if !c.Writing("ALT.binaries.test", "2016-08") || c.Writing(g, "2016-09") {
		t.Fatal("Writing")
	}
}

// TestCrawlPreferred: a server with From reads the months from then on, the first server
// the earlier ones; once its budget is used up, the first one reads them as well.
func TestCrawlPreferred(t *testing.T) {
	c := &Crawler{}
	first, late := &Backend{Host: "first"}, &Backend{Host: "late", From: "2023-09"}
	c.all = []*Backend{first, late}
	old, recent := &Job{Kind: KindCrawl, Month: "2016-08"}, &Job{Kind: KindCrawl, Month: "2024-01"}
	if !c.preferred(old, first) || c.preferred(old, late) || c.preferred(recent, first) || !c.preferred(recent, late) {
		t.Fatal("months not given to the right server")
	}
	if dates := (&Job{Kind: KindMap, Month: "2024-01"}); !c.preferred(dates, first) {
		t.Fatal("date jobs are not read jobs")
	}
	// the late server reads another job: the first one takes this rather than wait
	busy := &Job{Kind: KindCrawl, Month: "2024-02", State: StateRunning, Server: "late"}
	c.jobs = []*Job{busy, recent}
	if !c.preferred(recent, first) || c.preferred(old, late) {
		t.Fatal("busy: the first server should read the recent month")
	}
	busy.Kind = KindDays // its date lane busy: its read lane is free
	if c.preferred(recent, first) {
		t.Fatal("a date job does not make the read lane busy")
	}
	c.jobs = nil
	late.Budget = 1
	late.read.Store(2)
	if !c.preferred(recent, first) {
		t.Fatal("budget used up: the first server should read")
	}
}

// TestCrawlUntil: a server with Until never reads the later months, even when it is the
// first one; months no server may read are not queued, and leave a queue read back.
func TestCrawlUntil(t *testing.T) {
	st := NewStore(t.TempDir())
	c := NewCrawler(st, nntp.Config{}, "old", 4, nil)
	c.Until = "2023-08"
	c.More = []*Backend{{Host: "new", From: "2023-09", Until: "2024-12"}}
	c.backends()
	first, late := c.all[0], c.all[1]
	old, recent := &Job{Kind: KindCrawl, Month: "2016-08"}, &Job{Kind: KindCrawl, Month: "2024-01"}
	if !c.preferred(old, first) || c.preferred(old, late) || c.preferred(recent, first) || !c.preferred(recent, late) {
		t.Fatal("months not given to the right server")
	}
	// the later server busy: the first one still leaves its months alone
	c.jobs = []*Job{{Kind: KindCrawl, Month: "2024-02", State: StateRunning, Server: "new"}}
	if c.preferred(recent, first) {
		t.Fatal("the first server read a month after its index_until")
	}
	c.jobs = nil
	c.Now = func() time.Time { return time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC) }
	if _, err := c.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2025-03"}); err == nil || !strings.Contains(err.Error(), "index_until") {
		t.Fatalf("a month no server reads: %v", err)
	}
	jobs, err := c.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2024"})
	if err != nil || len(jobs) != 12 {
		t.Fatalf("2024: %d jobs, %v", len(jobs), err)
	}
	if jobs, _ := c.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2025"}); len(jobs) != 0 {
		t.Fatalf("2025: %d jobs", len(jobs))
	}
	// a queue of an earlier configuration: its months after 2024 are left out
	q := filepath.Join(t.TempDir(), "q.json")
	os.WriteFile(q, []byte(`[{"kind":"crawl","group":"alt.binaries.test","month":"2025-01"},{"kind":"crawl","group":"alt.binaries.test","month":"2016-08"}]`), 0o600)
	c2 := NewCrawler(st, nntp.Config{}, "old", 4, nil)
	c2.Until, c2.More, c2.QueueFile = "2023-08", []*Backend{{Host: "new", From: "2023-09", Until: "2024-12"}}, q
	if n := c2.LoadQueue(); n != 1 {
		t.Fatalf("%d jobs read back", n)
	}
}

// TestCrawlQueueKept: the queue outlives a restart of the index: jobs waiting and paused
// come back as they were, a job running when the index ends runs again, and jobs over
// leave the file.
func TestCrawlQueueKept(t *testing.T) {
	var slow atomic.Bool
	slow.Store(true)
	cr, st, _ := crawlServer2(t, testkit.Faults{DelayFor: func(_, cmd string, first, last int) time.Duration {
		if slow.Load() && cmd == "XOVER" {
			return 200 * time.Millisecond
		}
		return 0
	}})
	queue := filepath.Join(t.TempDir(), "index-queue.json")
	cr.QueueFile = queue
	restart := func() *Crawler { // a new index on the same folder
		n := NewCrawler(st, cr.NNTP, cr.Host, cr.MaxConns, cr.Dates)
		n.Now, n.QueueFile = cr.Now, queue
		return n
	}

	// waiting and paused jobs, never run
	if _, err := cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-08-03"}); err != nil {
		t.Fatal(err)
	}
	js, _ := cr.Add(JobSpec{Kind: KindCheck, Group: "alt.binaries.test", Span: "2016-08"})
	cr.Pause(js[0].ID)
	n := restart()
	if got := n.LoadQueue(); got != 2 {
		t.Fatalf("%d jobs loaded", got)
	}
	jobs := n.Jobs()
	if jobs[0].Kind != KindCrawl || jobs[0].Day != 3 || jobs[0].State != StateQueued ||
		jobs[1].Kind != KindCheck || jobs[1].Month != "2016-08" || jobs[1].State != StatePaused {
		t.Fatalf("%+v", jobs)
	}

	// the index ends while the crawl runs: the next start runs it again, to the end
	n.Cancel(jobs[1].ID)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { n.Run(ctx); close(done) }()
	deadline := time.Now().Add(30 * time.Second)
	for n.Jobs()[0].State != StateRunning && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	slow.Store(false)
	m := restart()
	if got := m.LoadQueue(); got != 1 {
		t.Fatalf("%d jobs loaded after the end while running", got)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	go m.Run(ctx2)
	if j := waitJobs(t, m)[0]; j.State != StateDone || DaysRead(st, "alt.binaries.test", "2016-08") != 1<<2 {
		t.Fatalf("%+v, days %b", j, DaysRead(st, "alt.binaries.test", "2016-08"))
	}
	if b, _ := os.ReadFile(queue); strings.TrimSpace(string(b)) != "null" && strings.TrimSpace(string(b)) != "[]" {
		t.Fatalf("finished jobs left in the file: %s", b)
	}
}

// TestCrawlDaysProgress: a map of days shows its progress while a month is looked up, not
// only when the month is done (a year's first month took minutes with nothing shown).
func TestCrawlDaysProgress(t *testing.T) {
	cr, _, _ := crawlServer2(t, testkit.Faults{DelayFor: func(_, cmd string, first, last int) time.Duration {
		return 5 * time.Millisecond
	}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runCrawler(t, ctx, cr)
	if _, err := cr.Add(JobSpec{Kind: KindDays, Group: "alt.binaries.test", Span: "2016-08"}); err != nil {
		t.Fatal(err)
	}
	between, last := 0, int64(0)
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		j := cr.Jobs()[0]
		if j.Read < last {
			t.Fatalf("progress went back: %d after %d", j.Read, last)
		}
		last = j.Read
		if j.State == StateRunning && j.Read > 0 && j.Read < j.Total {
			between++
		}
		if j.State != StateQueued && j.State != StateRunning {
			if j.State != StateDone || j.Read != j.Total {
				t.Fatalf("%+v", j)
			}
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if between == 0 {
		t.Fatal("no progress shown before the month was done")
	}
}

// TestCrawlLimitedLogged: when the server refuses connections (others hold them), the job
// says how many it got and goes on; the log has the job's start, the refusal and its end.
func TestCrawlLimitedLogged(t *testing.T) {
	cr, _, s := crawlServer2(t, testkit.Faults{DelayFor: func(_, cmd string, first, last int) time.Duration {
		if cmd == "XOVER" {
			return 300 * time.Millisecond
		}
		return 0
	}})
	var logBuf syncBuffer
	cr.Log = slog.New(slog.NewTextHandler(&logBuf, nil))
	for i := 0; i < 6; i++ { // another program holds 6 of the server's 8
		c, err := net.Dial("tcp", s.Addr())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		bufio.NewReader(c).ReadString('\n')
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runCrawler(t, ctx, cr)
	if _, err := cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-08"}); err != nil {
		t.Fatal(err)
	}
	limited := 0
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) && limited == 0 {
		for _, j := range cr.Jobs() {
			limited = max(limited, j.Limited)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if limited == 0 || limited > 2 {
		t.Fatalf("limited %d, jobs %+v\n%s", limited, cr.Jobs(), logBuf.String())
	}
	if j := waitJobs(t, cr)[0]; j.State != StateDone {
		t.Fatalf("%+v", j)
	}
	log := logBuf.String()
	for _, want := range []string{`msg="job start" id=1 kind=crawl`, `msg="server refused connections" id=1`, `msg="job end" id=1 state=done`} {
		if !strings.Contains(log, want) {
			t.Fatalf("no %q in\n%s", want, log)
		}
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// TestCrawlConnectionsSayGoodbye: with no job left the connections are closed with QUIT
// (a server that counts a cut connection for a while has them free at once), and so they
// are when the index ends.
func TestCrawlConnectionsSayGoodbye(t *testing.T) {
	cr, _, s := crawlServerTuned(t, func(o *testkit.Options) { o.CutLinger = time.Minute })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { cr.Run(ctx); close(done) }()
	if _, err := cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-08-03"}); err != nil {
		t.Fatal(err)
	}
	if j := waitJobs(t, cr)[0]; j.State != StateDone {
		t.Fatalf("%+v", j)
	}
	gone := func(what string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for s.Active() != 0 {
			if time.Now().After(deadline) {
				t.Fatalf("%s: %d connections still counted by the server", what, s.Active())
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	gone("no job left")
	// a second job, and the index ends while its connections are idle
	cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-08-04"})
	waitJobs(t, cr)
	cancel()
	<-done
	gone("index ended")
}

// TestCrawlDatesAlone: a date job with no read beside it uses all the connections (it
// used a sixth, at most 8); with a read beside it both together stay within the limit.
func TestCrawlDatesAlone(t *testing.T) {
	cr, _, s := crawlServerTuned(t, func(o *testkit.Options) { o.MaxConns = 0 }, testkit.Faults{
		DelayFor: func(_, cmd string, first, last int) time.Duration {
			if cmd == "XOVER" {
				return 100 * time.Millisecond
			}
			return 30 * time.Millisecond
		}})
	cr.MaxConns = 40
	cr.SetConnections(40)
	most := func(d time.Duration) int {
		n := 0
		for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			n = max(n, s.Active())
		}
		return n
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runCrawler(t, ctx, cr)
	if _, err := cr.Add(JobSpec{Kind: KindDays, Group: "alt.binaries.test", Span: "2016-08"}); err != nil {
		t.Fatal(err)
	}
	if n := most(1500 * time.Millisecond); n <= dateConns(40) || n > datesAlone(40)+1 {
		t.Fatalf("a date job alone used %d connections (a sixth: %d, all: %d)", n, dateConns(40), datesAlone(40))
	}
	waitJobs(t, cr)
	// both at once, on new date points: never more than the server's 40
	cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-08"})
	cr.Add(JobSpec{Kind: KindDays, Group: "alt.binaries.test", Span: "2016-07"})
	if n := most(2 * time.Second); n > 41 { // (one more for a beat at most: a lane takes at least one)
		t.Fatalf("read and dates together: %d connections", n)
	}
	waitJobs(t, cr)
}

// TestCrawlPauseKeepsConnections: a pause lets the requests running end and keeps their
// connections; the next job uses them, and a server that counts cut connections for a
// while (as one provider does) refuses it nothing.
func TestCrawlPauseKeepsConnections(t *testing.T) {
	cr, _, s := crawlServerTuned(t, func(o *testkit.Options) { o.MaxConns, o.CutLinger = 4, time.Minute },
		testkit.Faults{DelayFor: func(_, cmd string, first, last int) time.Duration {
			if cmd == "XOVER" {
				return 300 * time.Millisecond
			}
			return 0
		}})
	var logBuf syncBuffer
	cr.Log = slog.New(slog.NewTextHandler(&logBuf, nil))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runCrawler(t, ctx, cr)
	js, err := cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-08"})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if j := cr.Jobs()[0]; j.State == StateRunning && j.Read > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cr.Pause(js[0].ID)
	cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-07-31"})
	jobs := waitJobs(t, cr)
	if jobs[0].State != StatePaused || jobs[1].State != StateDone {
		t.Fatalf("%+v", jobs)
	}
	if strings.Contains(logBuf.String(), "server refused connections") {
		t.Fatalf("the next job was refused (the paused one's connections cut, %d counted):\n%s", s.Active(), logBuf.String())
	}
}

// runCrawler runs cr until ctx ends, and the test waits for it to stop before its folders
// are removed (a date point written after the last job would race the removal).
func runCrawler(t *testing.T, ctx context.Context, cr *Crawler) {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { cr.Run(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Error("the crawler did not stop")
		}
	})
}

// TestCrawlOlderThanServer: a month before the group's oldest article on the server (it
// keeps no older ones) is not marked read: another server may have it. The first day of
// the group, begun before its oldest article, is read and the note says so.
func TestCrawlOlderThanServer(t *testing.T) {
	cr, st := crawlServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runCrawler(t, ctx, cr)
	if _, err := cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-07"}); err != nil {
		t.Fatal(err)
	}
	j := waitJobs(t, cr)[0]
	if j.State != StateDone || !strings.Contains(j.Note, "days 1-31: older than this server keeps (its oldest article is from 2016-08-01 ") || j.Read != 0 {
		t.Fatalf("%+v", j)
	}
	if d := DaysRead(st, "alt.binaries.test", "2016-07"); d != 0 {
		t.Fatalf("days %b marked read", d)
	}
	if have, _ := st.Shared(); len(have) != 0 {
		t.Fatalf("offered to the network: %+v", have)
	}
	if _, err := cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-08-01"}); err != nil {
		t.Fatal(err)
	}
	j = waitJobs(t, cr)[1]
	if j.State != StateDone || j.Read == 0 || !strings.Contains(j.Note, "day 1: begins before this server's oldest article") {
		t.Fatalf("%+v", j)
	}
	if d := DaysRead(st, "alt.binaries.test", "2016-08"); d != 1 {
		t.Fatalf("days %b", d)
	}
}

// A group's days are mapped with one job per year (spans).
func TestDaysJobsPerYear(t *testing.T) {
	cr := NewCrawler(NewStore(t.TempDir()), nntp.Config{}, "test", 4, nil)
	cr.Now = func() time.Time { return time.Date(2017, 3, 5, 0, 0, 0, 0, time.UTC) }
	jobs, err := cr.Add(JobSpec{Kind: KindDays, Group: "alt.binaries.test", Spans: []string{"2016", "2017"}})
	if err != nil || len(jobs) != 2 || jobs[0].Month != "2016" || jobs[1].Month != "2017" || jobs[1].Kind != KindDays {
		t.Fatalf("%+v %v", jobs, err)
	}
	if _, err := cr.Add(JobSpec{Kind: KindDays, Group: "alt.binaries.test", Spans: []string{"2018"}}); err == nil {
		t.Fatal("a year to come was queued")
	}
}
