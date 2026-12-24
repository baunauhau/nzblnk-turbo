package search

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/pool"
	"github.com/baunauhau/nzblnk-turbo/internal/testkit"
)

var dateBase = time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC)

// postedAt: two articles a second for the first million, then one every three seconds.
func postedAt(n int) time.Time {
	if n <= 1_000_000 {
		return dateBase.Add(time.Duration(n) * 500 * time.Millisecond)
	}
	return dateBase.Add(500_000*time.Second + time.Duration(n-1_000_000)*3*time.Second)
}

// articleAt: the inverse of postedAt.
func articleAt(t time.Time) int {
	d := t.Sub(dateBase)
	if d <= 500_000*time.Second {
		return int(d / (500 * time.Millisecond))
	}
	return 1_000_000 + int((d-500_000*time.Second)/(3*time.Second))
}

// dateGroup: 2 M articles; every 7th claims to be two hours older (a long upload), and
// 500,001-560,000 have no date at all (as if expired).
func dateGroup() testkit.Group {
	return testkit.Group{Name: "alt.binaries.dates", First: 1, Last: 2_000_000, Article: func(n int) testkit.Article {
		a := testkit.DefaultArticle(n)
		a.Date = postedAt(n)
		if n%7 == 0 {
			a.Date = a.Date.Add(-2 * time.Hour)
		}
		if n > 500_000 && n <= 560_000 {
			a.Date = time.Time{}
		}
		return a
	}}
}

type memCache struct {
	mu  sync.Mutex
	pts map[string][]DatePoint
}

func (c *memCache) Points(g string) []DatePoint {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]DatePoint(nil), c.pts[g]...)
}

func (c *memCache) Add(g string, p []DatePoint) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pts[g] = append(c.pts[g], p...)
}

func datePool(t *testing.T, f testkit.Faults) (*pool.Pool, testkit.Group) {
	g := dateGroup()
	s := testkit.Start(t, testkit.Options{Groups: []testkit.Group{g}, MaxConns: 16, Faults: f})
	p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr(), Compress: true}, MaxConns: 16})
	t.Cleanup(p.Close)
	return p, g
}

func checkBracket(t *testing.T, b Bracket, o DateOptions) {
	t.Helper()
	want := articleAt(b.Target)
	if b.Low.Article > want+probeWindow || b.High.Article < want-probeWindow {
		t.Errorf("%s: bracket %d..%d misses article %d", b.Target, b.Low.Article, b.High.Article, want)
	}
	if b.High.Article-b.Low.Article > o.MinSpan && b.High.Date.Sub(b.Low.Date) > o.Tolerance {
		t.Errorf("%s: bracket %d..%d (%s) too wide", b.Target, b.Low.Article, b.High.Article, b.High.Date.Sub(b.Low.Date))
	}
}

func TestDates(t *testing.T) {
	p, g := datePool(t, testkit.Faults{Compress4K: true})
	o := DateOptions{Group: g.Name, First: g.First, Last: g.Last, Workers: 16}
	targets := []time.Time{postedAt(300_000), postedAt(1_500_000), postedAt(999_000), postedAt(400_000).Add(17 * time.Minute)}
	var rounds, probes int
	o.Rounds = func(r, n int) { rounds, probes = r, n }
	res, err := Dates(context.Background(), p, o, targets)
	if err != nil {
		t.Fatal(err)
	}
	o.MinSpan, o.Tolerance = 5000, 5*time.Minute
	for _, b := range res {
		checkBracket(t, b, o)
		if b.FromCache {
			t.Error("from cache without a cache")
		}
	}
	t.Logf("%d rounds, %d probes", rounds, probes)
	if rounds > 6 || probes > 250 {
		t.Errorf("%d rounds, %d probes", rounds, probes)
	}
}

// TestDatesOldDate: an old date without a cache. Round 1 uses every connection (galloping
// alone brackets an old date only in most of the group), and the coarse precision of the
// search window needs few rounds.
func TestDatesOldDate(t *testing.T) {
	p, g := datePool(t, testkit.Faults{})
	o := DateOptions{Group: g.Name, First: g.First, Last: g.Last, Workers: 16, MinSpan: 50_000, Tolerance: 15 * time.Minute}
	targets := []time.Time{postedAt(80_000), postedAt(120_000), postedAt(100_000)}
	var perRound []int
	o.Rounds = func(_, n int) { perRound = append(perRound, n) }
	res, err := Dates(context.Background(), p, o, targets)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range res {
		checkBracket(t, b, o)
	}
	t.Logf("probes after each round: %v", perRound)
	if len(perRound) == 0 || perRound[0] < o.Workers-2 {
		t.Errorf("round 1 used %v probes, want about %d", perRound, o.Workers)
	}
	if len(perRound) > 3 {
		t.Errorf("%d rounds for an old date: %v", len(perRound), perRound)
	}
}

// TestDatesRecentNoSpread: a recent date gets no evenly spread probes in round 1 (they
// would land in the oldest, slowest parts of the group).
func TestDatesRecentNoSpread(t *testing.T) {
	p, g := datePool(t, testkit.Faults{})
	target := postedAt(1_900_000)
	o := DateOptions{Group: g.Name, First: g.First, Last: g.Last, Workers: 16, MinSpan: 50_000,
		Tolerance: 15 * time.Minute, Now: func() time.Time { return target.Add(48 * time.Hour) }}
	var perRound []int
	o.Rounds = func(_, n int) { perRound = append(perRound, n) }
	res, err := Dates(context.Background(), p, o, []time.Time{target})
	if err != nil {
		t.Fatal(err)
	}
	checkBracket(t, res[0], o)
	if len(perRound) == 0 || perRound[0] >= o.Workers {
		t.Errorf("round 1 of a recent date used %v probes", perRound)
	}
}

func TestDatesOutside(t *testing.T) {
	p, g := datePool(t, testkit.Faults{})
	o := DateOptions{Group: g.Name, First: g.First, Last: g.Last, Workers: 8}
	res, err := Dates(context.Background(), p, o, []time.Time{dateBase.Add(-48 * time.Hour), postedAt(2_000_000).Add(48 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Low.Article != g.First || res[0].High.Article != g.First {
		t.Errorf("before the group: %+v", res[0])
	}
	if res[1].High.Article != g.Last || !res[1].High.Date.IsZero() || res[1].Low.Article < g.Last-probeWindow {
		t.Errorf("after the group: %+v", res[1])
	}
}

func TestDatesInGap(t *testing.T) {
	p, g := datePool(t, testkit.Faults{})
	o := DateOptions{Group: g.Name, First: g.First, Last: g.Last, Workers: 8}
	res, err := Dates(context.Background(), p, o, []time.Time{postedAt(530_000)})
	if err != nil {
		t.Fatal(err)
	}
	b := res[0] // nothing inside the gap has a date: the bracket spans it
	if b.Low.Article > 500_000 || b.High.Article <= 560_000 || b.High.Article > 560_000+5000 {
		t.Errorf("gap: %d..%d", b.Low.Article, b.High.Article)
	}
}

func TestDatesCache(t *testing.T) {
	p, g := datePool(t, testkit.Faults{})
	c := &memCache{pts: map[string][]DatePoint{}}
	o := DateOptions{Group: g.Name, First: g.First, Last: g.Last, Workers: 16, Cache: c}
	var probes int
	o.Rounds = func(_, n int) { probes = n }
	if _, err := Dates(context.Background(), p, o, []time.Time{postedAt(700_000)}); err != nil {
		t.Fatal(err)
	}
	cold := probes
	targets := []time.Time{postedAt(705_000)} // a later search a little later
	res, err := Dates(context.Background(), p, o, targets)
	if err != nil {
		t.Fatal(err)
	}
	o.MinSpan, o.Tolerance = 5000, 5*time.Minute
	checkBracket(t, res[0], o)
	if !res[0].FromCache || probes >= cold {
		t.Errorf("cached run: from cache %v, %d probes (cold %d)", res[0].FromCache, probes, cold)
	}
	t.Logf("probes cold %d, cached %d", cold, probes)

	// a wrong cache costs time, not the result
	c.pts[g.Name] = []DatePoint{{Article: 100_000, Date: postedAt(900_000)}, {Article: 1_900_000, Date: postedAt(950_000)}}
	res, err = Dates(context.Background(), p, o, []time.Time{postedAt(920_000)})
	if err != nil {
		t.Fatal(err)
	}
	checkBracket(t, res[0], o)
}

func TestDatesHedge(t *testing.T) {
	var stalls atomic.Int32
	stall := func(cmd string, first, last int) (int, bool) {
		return 0, cmd == "XHDR Date" && stalls.Add(1) <= 3 // the first three probes hang
	}
	p, g := datePool(t, testkit.Faults{Stall: stall})
	o := DateOptions{Group: g.Name, First: g.First, Last: g.Last, Workers: 8, hedgeAfter: 100 * time.Millisecond}
	t0 := time.Now()
	res, err := Dates(context.Background(), p, o, []time.Time{postedAt(1_200_000)})
	if err != nil {
		t.Fatal(err)
	}
	o.MinSpan, o.Tolerance = 5000, 5*time.Minute
	checkBracket(t, res[0], o)
	if d := time.Since(t0); d > 5*time.Second {
		t.Fatalf("took %s with hanging probes", d)
	}
}

func TestDatesCancel(t *testing.T) {
	p, g := datePool(t, testkit.Faults{Delay: 200 * time.Millisecond})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := Dates(ctx, p, DateOptions{Group: g.Name, First: g.First, Last: g.Last, Workers: 4}, []time.Time{postedAt(5)}); err == nil {
		t.Fatal("no error after cancel")
	}
}

func TestBracketProbes(t *testing.T) {
	lo, hi := 1000, 101_000
	got := bracketProbes(lo, hi, time.Time{}, time.Time{}, []time.Time{dateBase}, 4, 5000)
	if len(got) != 4 || got[0] != 21_000 || got[3] != 81_000 {
		t.Fatalf("even: %v", got)
	}
	got = bracketProbes(lo, hi, dateBase, dateBase.Add(100*time.Hour), []time.Time{dateBase.Add(25 * time.Hour)}, 9, 5000)
	near := 0
	for _, n := range got {
		if n <= lo || n >= hi {
			t.Fatalf("outside: %v", got)
		}
		if n > 20_000 && n < 32_000 {
			near++
		}
	}
	if near < 3 {
		t.Fatalf("not clustered around 26,000: %v", got)
	}
}
