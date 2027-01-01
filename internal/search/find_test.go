package search

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/nzb"
	"github.com/baunauhau/nzblnk-turbo/internal/pool"
	"github.com/baunauhau/nzblnk-turbo/internal/testkit"
)

const postAt = 600_000 * time.Second // after dateBase

// crossGroup: a group with one article every step; the post (3 files x 20 segments) is
// crossposted at postAt, every `every`-th article; skip drops some of its articles.
func crossGroup(name string, last int, step time.Duration, every int, skip func(file, seg int) bool) testkit.Group {
	start := int(postAt / step)
	return testkit.Group{Name: name, First: 1, Last: last, Article: func(n int) testkit.Article {
		a := testkit.DefaultArticle(n)
		a.Date = dateBase.Add(time.Duration(n) * step)
		if k := n - start; k >= 0 && k%every == 0 && k/every < 60 {
			file, seg := k/every/20+1, k/every%20+1
			if skip == nil || !skip(file, seg) {
				a.Subject = fmt.Sprintf(`Cross Post [%d/3] - "cross%d.part%d.rar" yEnc (%d/20)`, file, file, file, seg)
				a.MessageID = fmt.Sprintf("<cross-%d-%d@testkit>", file, seg)
				a.From = "poster@example.com"
			}
		}
		return a
	}}
}

func findSetup(t *testing.T, groups ...testkit.Group) (*pool.Pool, *testkit.Server) {
	s := testkit.Start(t, testkit.Options{Groups: groups, MaxConns: 16, Faults: testkit.Faults{Compress4K: true}})
	p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr(), Compress: true}, MaxConns: 16})
	t.Cleanup(p.Close)
	return p, s
}

func findReq(groups ...string) (FindRequest, *[]string) {
	var mu sync.Mutex
	var log []string
	center := dateBase.Add(postAt + 30*time.Minute)
	return FindRequest{Header: "Cross Post", Groups: groups, Workers: 16, StopWhenComplete: true, DateMinSpan: 5000,
		From: center.Add(-12 * time.Hour), To: center.Add(12 * time.Hour), Center: center,
		Log:  func(s string) { mu.Lock(); log = append(log, s); mu.Unlock() },
		scan: ScanOptions{HedgeAfter: 200 * time.Millisecond, IdleHedge: 100 * time.Millisecond}}, &log
}

func TestFindSmallestFirst(t *testing.T) {
	big := crossGroup("alt.binaries.big", 2_000_000, 500*time.Millisecond, 3, nil)
	small := crossGroup("alt.binaries.small", 200_000, 5*time.Second, 1, nil)
	p, _ := findSetup(t, big, small)
	req, log := findReq(big.Name, small.Name)
	res, err := Find(context.Background(), p, req)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Complete || len(res.Groups) != 1 || res.Groups[0].Plan.Group != small.Name {
		t.Fatalf("complete %v, groups %+v\n%s", res.Complete, res.Groups, strings.Join(*log, "\n"))
	}
	n := res.NZBs[0]
	if n.Files.Len() != 3 || n.Segments != 60 || n.Files[0].Groups[0] != small.Name {
		t.Fatalf("NZB %d files %d segments", n.Files.Len(), n.Segments)
	}
}

// TestFindStartsBeforeAllLookups: the lookup in the big group is slow; the small group is
// searched as soon as its window is known and the big one's is known to be larger.
func TestFindStartsBeforeAllLookups(t *testing.T) {
	big := crossGroup("alt.binaries.big", 2_000_000, 500*time.Millisecond, 3, nil)
	small := crossGroup("alt.binaries.small", 200_000, 5*time.Second, 1, nil)
	slow := func(group, cmd string, _, _ int) time.Duration {
		if group == big.Name && cmd == "XHDR Date" {
			return 150 * time.Millisecond
		}
		return 0
	}
	s := testkit.Start(t, testkit.Options{Groups: []testkit.Group{big, small}, MaxConns: 16, Faults: testkit.Faults{DelayFor: slow}})
	p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr(), Compress: true}, MaxConns: 16})
	t.Cleanup(p.Close)
	req, _ := findReq(big.Name, small.Name)
	var mu sync.Mutex
	var events []string
	add := func(m string) { mu.Lock(); events = append(events, m); mu.Unlock() }
	inner := req.Log
	req.Log = func(m string) { inner(m); add(m) }
	req.Detail = add
	res, err := Find(context.Background(), p, req)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(events, "\n")
	if !res.Complete || res.Groups[0].Plan.Group != small.Name {
		t.Fatalf("complete %v\n%s", res.Complete, all)
	}
	searching, bigDone := -1, -1
	for i, e := range events {
		if strings.HasPrefix(e, "Searching "+small.Name) && searching < 0 {
			searching = i
		}
		if strings.HasPrefix(e, "dates "+big.Name+":") {
			bigDone = i
		}
	}
	if searching < 0 || (bigDone >= 0 && bigDone < searching) {
		t.Fatalf("the small group was searched only after the big lookup:\n%s", all)
	}
	if !strings.Contains(all, "still being looked up, all larger") {
		t.Fatalf("no early start logged:\n%s", all)
	}
}

func TestFindNarrowsAfterIncomplete(t *testing.T) {
	big := crossGroup("alt.binaries.big", 2_000_000, 500*time.Millisecond, 3, nil)
	small := crossGroup("alt.binaries.small", 200_000, 5*time.Second, 1, func(file, _ int) bool { return file == 3 })
	p, _ := findSetup(t, big, small)
	req, log := findReq(big.Name, small.Name)
	res, err := Find(context.Background(), p, req)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(*log, "\n")
	if !res.Complete || len(res.Groups) != 2 || len(res.NZBs) != 2 || nzb.Complete(res.NZBs[0]) || !nzb.Complete(res.NZBs[1]) {
		t.Fatalf("complete %v, %d groups, %d NZBs\n%s", res.Complete, len(res.Groups), len(res.NZBs), all)
	}
	if !strings.Contains(all, "only from") {
		t.Fatalf("not narrowed:\n%s", all)
	}
	if sz := res.Groups[1].Plan.Size(); sz > 3*3600*2+20_000 { // 2 h 20 min of 2 articles a second
		t.Fatalf("big group window %d articles", sz)
	}
}

// TestFindNarrowsAllRemaining: after an incomplete post, both remaining groups are
// searched only in its time span (their windows are looked up together).
func TestFindNarrowsAllRemaining(t *testing.T) {
	big := crossGroup("alt.binaries.big", 2_000_000, 500*time.Millisecond, 3, nil)
	mid := crossGroup("alt.binaries.mid", 1_000_000, time.Second, 2, func(file, _ int) bool { return file == 3 })
	small := crossGroup("alt.binaries.small", 200_000, 5*time.Second, 1, func(file, _ int) bool { return file == 3 })
	p, _ := findSetup(t, big, mid, small)
	req, log := findReq(big.Name, mid.Name, small.Name)
	res, err := Find(context.Background(), p, req)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(*log, "\n")
	if !res.Complete || len(res.Groups) != 3 || res.Groups[2].Plan.Group != big.Name {
		t.Fatalf("complete %v, %d groups\n%s", res.Complete, len(res.Groups), all)
	}
	if n := strings.Count(all, "only from"); n != 2 {
		t.Fatalf("%d groups narrowed, want 2:\n%s", n, all)
	}
	if sz := res.Groups[1].Plan.Size(); sz > 3600*2+10_000 { // mid: 2 h 20 min of 1 article a second
		t.Fatalf("mid group window %d articles", sz)
	}
	if sz := res.Groups[2].Plan.Size(); sz > 3*3600*2+20_000 {
		t.Fatalf("big group window %d articles", sz)
	}
}

type fakeIndex struct {
	at        map[string][]int
	collected map[string]int
	mu        sync.Mutex
}

func (f *fakeIndex) Lookup(group, _ string) []int { return f.at[group] }

func (f *fakeIndex) Collect(group string) (func(int, []byte), func() error) {
	return func(int, []byte) {
		f.mu.Lock()
		f.collected[group]++
		f.mu.Unlock()
	}, func() error { return nil }
}

func TestFindFromIndex(t *testing.T) {
	big := crossGroup("alt.binaries.big", 2_000_000, 500*time.Millisecond, 3, nil)
	small := crossGroup("alt.binaries.small", 200_000, 5*time.Second, 1, nil)
	p, _ := findSetup(t, big, small)
	req, log := findReq(small.Name, big.Name)
	ix := &fakeIndex{at: map[string][]int{big.Name: {1_200_090}}, collected: map[string]int{}}
	req.Index = ix
	res, err := Find(context.Background(), p, req)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(*log, "\n")
	if !res.Complete || len(res.Groups) != 1 || !res.Groups[0].Plan.FromIndex || res.Groups[0].Plan.Group != big.Name {
		t.Fatalf("%+v\n%s", res.Groups, all)
	}
	// inside the time window: the window itself, started at the remembered article
	pl := res.Groups[0].Plan
	if pl.Center != 1_200_090 || pl.Size() > 24*3600*2+20_000 || !strings.Contains(all, "inside the time window") {
		t.Fatalf("plan %+v\n%s", pl, all)
	}
	if ix.collected[big.Name] == 0 {
		t.Fatal("subjects not collected for the index")
	}
}

// The remembered post lies before the time window (the link's date is wrong): found in
// IndexWindow articles around it.
func TestFindIndexOutside(t *testing.T) {
	small := crossGroup("alt.binaries.small", 200_000, 5*time.Second, 1, nil)
	p, _ := findSetup(t, small)
	req, log := findReq(small.Name)
	req.From, req.To, req.Center = req.From.Add(48*time.Hour), req.To.Add(48*time.Hour), req.Center.Add(48*time.Hour)
	req.Index, req.IndexWindow = &fakeIndex{at: map[string][]int{small.Name: {120_030}}, collected: map[string]int{}}, 10_000
	res, err := Find(context.Background(), p, req)
	all := strings.Join(*log, "\n")
	if err != nil || !res.Complete || len(res.Groups) != 1 || !res.Groups[0].Plan.FromIndex {
		t.Fatalf("%v %+v\n%s", err, res.Groups, all)
	}
	if pl := res.Groups[0].Plan; pl.First != 110_030 || pl.Last != 130_030 || !strings.Contains(all, "outside the time window") {
		t.Fatalf("plan %+v\n%s", pl, all)
	}
}

// A wrong position costs only the check around it, not a read of the whole IndexWindow.
func TestFindIndexWrong(t *testing.T) {
	small := crossGroup("alt.binaries.small", 200_000, 5*time.Second, 1, nil)
	p, s := findSetup(t, small)
	req, log := findReq(small.Name)
	req.Index = &fakeIndex{at: map[string][]int{small.Name: {30_000}}, collected: map[string]int{}}
	res, err := Find(context.Background(), p, req)
	all := strings.Join(*log, "\n")
	if err != nil || !res.Complete || len(res.Groups) != 1 || res.Groups[0].Plan.FromIndex {
		t.Fatalf("%v %+v\n%s", err, res.Groups, all)
	}
	if !strings.Contains(all, "not at the remembered position") {
		t.Fatalf("no index miss:\n%s", all)
	}
	// the check reads 2*indexCheck articles; the window search reads ~17,280 (24 h at 5 s)
	if n := s.Count("XHDR"); n > (2*indexCheck+1+17_280)/1000+40 {
		t.Fatalf("%d XHDR requests", n)
	}
}

func TestFindDateCache(t *testing.T) {
	big := crossGroup("alt.binaries.big", 2_000_000, 500*time.Millisecond, 3, nil)
	small := crossGroup("alt.binaries.small", 200_000, 5*time.Second, 1, nil)
	p, s := findSetup(t, big, small)
	req, log := findReq(big.Name, small.Name)
	req.Dates = &memCache{pts: map[string][]DatePoint{}}
	res, err := Find(context.Background(), p, req)
	if err != nil || !res.Complete || res.Groups[0].Plan.Group != small.Name {
		t.Fatalf("%v %+v\n%s", err, res.Groups, strings.Join(*log, "\n"))
	}
	cold := s.Count("XHDR Date")
	*log = nil
	res, err = Find(context.Background(), p, req)
	if err != nil || !res.Complete || res.Groups[0].Plan.Group != small.Name {
		t.Fatalf("%v %+v\n%s", err, res.Groups, strings.Join(*log, "\n"))
	}
	if warm := s.Count("XHDR Date") - cold; warm >= cold {
		t.Fatalf("date probes: cold %d, with the cache %d", cold, warm)
	}
	// the cache knows both groups now: the order comes from it, without waiting for lookups
	if all := strings.Join(*log, "\n"); !strings.Contains(all, "Search order from the date cache") {
		t.Fatalf("order not from the cache:\n%s", all)
	}
}

func TestEstimateAndSpan(t *testing.T) {
	pts := []DatePoint{{Article: 300, Date: dateBase.Add(2 * time.Hour)}, {Article: 100, Date: dateBase}}
	if a, ok := estimateArticle(pts, dateBase.Add(time.Hour)); !ok || a != 200 {
		t.Fatalf("estimate %d %v", a, ok)
	}
	if _, ok := estimateArticle(pts, dateBase.Add(3*time.Hour)); ok {
		t.Fatal("estimate outside the points")
	}
	if dateSpan(nil) != nil {
		t.Fatal("span of nothing")
	}
}

func TestCacheWindow(t *testing.T) {
	now := time.Now()
	pts := []DatePoint{{Article: 1000, Date: now.Add(-48 * time.Hour)}, {Article: 2000, Date: now.Add(-24 * time.Hour)}, {Article: 3000, Date: now.Add(-2 * time.Hour)}}
	req := FindRequest{Groups: []string{"g"}, Dates: &memCache{pts: map[string][]DatePoint{"g": pts}},
		From: now.Add(-36 * time.Hour), To: now.Add(-30 * time.Hour)}
	if w, ok := cacheWindow(req, "g", [2]int{1, 5000}); !ok || w[0] > 1500 || w[1] < 1750 || w[1]-w[0] > 400 {
		t.Fatalf("window %v %v", w, ok)
	}
	// past the newest point, which is recent: up to the newest article
	req.From, req.To = now.Add(-12*time.Hour), now.Add(12*time.Hour)
	if w, ok := cacheWindow(req, "g", [2]int{1, 5000}); !ok || w[1] != 5000 {
		t.Fatalf("window %v %v", w, ok)
	}
	// the newest point is old: no estimate
	req.Dates = &memCache{pts: map[string][]DatePoint{"g": pts[:2]}}
	req.From, req.To = now.Add(-30*time.Hour), now.Add(-6*time.Hour)
	if _, ok := cacheWindow(req, "g", [2]int{1, 5000}); ok {
		t.Fatal("estimate from an old cache")
	}
	if _, ok := cacheWindow(FindRequest{}, "g", [2]int{1, 5000}); ok {
		t.Fatal("estimate without a cache")
	}
}

// Several groups remember the post: the smallest time window is checked and searched first.
func TestFindIndexSmallestFirst(t *testing.T) {
	big := crossGroup("alt.binaries.big", 2_000_000, 500*time.Millisecond, 3, nil)
	small := crossGroup("alt.binaries.small", 200_000, 5*time.Second, 1, nil)
	p, _ := findSetup(t, big, small)
	req, log := findReq(big.Name, small.Name)
	req.Dates = &memCache{pts: map[string][]DatePoint{}}
	for _, g := range []string{big.Name, small.Name} { // fill the cache for both groups
		r := [2]int{1, 2_000_000}
		if g == small.Name {
			r[1] = 200_000
		}
		if _, err := Dates(context.Background(), p, DateOptions{Group: g, First: r[0], Last: r[1], Workers: 16, Cache: req.Dates},
			[]time.Time{req.From, req.To}); err != nil {
			t.Fatal(err)
		}
	}
	req.Index = &fakeIndex{at: map[string][]int{big.Name: {1_200_090}, small.Name: {120_030}}, collected: map[string]int{}}
	res, err := Find(context.Background(), p, req)
	if err != nil || !res.Complete || len(res.Groups) != 1 || res.Groups[0].Plan.Group != small.Name || !res.Groups[0].Plan.FromIndex {
		t.Fatalf("%v %+v\n%s", err, res.Groups, strings.Join(*log, "\n"))
	}
}

// TestFindExactCenter: a small post (12 articles) made at the exact time the link gives, in
// a busy group (100 articles a second, a 24-hour window of 8.6 M articles). The scan starts
// where the post is (the start is placed between the date probes, not up to 15 minutes
// early) and does not wait for the probes of the whole window: it is found in the first
// round of chunks.
func TestFindExactCenter(t *testing.T) {
	const step, at = 10 * time.Millisecond, 6_000_000
	g := testkit.Group{Name: "alt.binaries.busy", First: 1, Last: 9_000_000, Article: func(n int) testkit.Article {
		a := testkit.DefaultArticle(n)
		a.Date = dateBase.Add(time.Duration(n) * step)
		if k := n - at; k >= 0 && k%3 == 0 && k/3 < 12 {
			a.Subject = fmt.Sprintf(`Small Post [%d/3] - "small%d.rar" yEnc (%d/4)`, k/3/4+1, k/3/4+1, k/3%4+1)
			a.MessageID = fmt.Sprintf("<small-%d@testkit>", k)
			a.From = "poster@example.com"
		}
		return a
	}}
	p, _ := findSetup(t, g)
	req, log := findReq(g.Name)
	center := dateBase.Add(at * step)
	req.Header, req.Center, req.From, req.To, req.Probing, req.ExactCenter = "Small Post", center, center.Add(-12*time.Hour), center.Add(12*time.Hour), true, true
	res, err := Find(context.Background(), p, req)
	if err != nil || !res.Complete {
		t.Fatalf("%v complete %v\n%s", err, res.Complete, strings.Join(*log, "\n"))
	}
	pl, s := res.Groups[0].Plan, res.Groups[0].Result.Subjects
	if d := pl.Center - at; d < -5000 || d > 5000 {
		t.Errorf("starts %d articles from the post", d)
	}
	if s.ChunksDone > 16 {
		t.Errorf("%d chunks done: not found in the first round", s.ChunksDone)
	}
	r := res.Groups[0].Result
	if r.HitLow != at || r.HitHigh != at+33 || r.ReadToFirst <= 0 || r.ReadToComplete < r.ReadToFirst || r.ReadToComplete > s.Lines {
		t.Errorf("hits %d..%d, read %d to the first, %d to complete, %d in all", r.HitLow, r.HitHigh, r.ReadToFirst, r.ReadToComplete, s.Lines)
	}
}

func TestInterpolate(t *testing.T) {
	t0 := dateBase
	b := Bracket{Target: t0.Add(15 * time.Minute), Low: DatePoint{Article: 1000, Date: t0}, High: DatePoint{Article: 5000, Date: t0.Add(20 * time.Minute)}}
	if got := interpolate(b); got != 4000 {
		t.Fatal(got)
	}
	for _, x := range []Bracket{
		{Target: t0, Low: DatePoint{Article: 1000, Date: t0}},                                                    // no High date
		{Target: t0.Add(time.Hour), Low: b.Low, High: b.High},                                                    // outside
		{Target: t0.Add(time.Minute), Low: b.Low, High: DatePoint{Article: 900, Date: t0.Add(20 * time.Minute)}}, // articles reversed
	} {
		if got := interpolate(x); got != 1000 {
			t.Fatal(x, got)
		}
	}
}

func TestPackPositions(t *testing.T) {
	hits := map[int]string{16_000_000_123: "a", 16_000_000_007: "b", 16_000_090_000: "c"}
	b, err := base64.StdEncoding.DecodeString(packPositions(hits))
	if err != nil {
		t.Fatal(err)
	}
	z, err := zlib.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(z)
	var got []int
	prev := 0
	for len(raw) > 0 {
		d, k := binary.Uvarint(raw)
		raw = raw[k:]
		prev += int(d)
		got = append(got, prev)
	}
	if fmt.Sprint(got) != "[16000000007 16000000123 16000090000]" {
		t.Fatal(got)
	}
	if q := quantiles([]time.Duration{3 * time.Second, time.Second, 2 * time.Second}); !strings.HasPrefix(q, "n 3 p10 1s p50 2s") {
		t.Fatal(q)
	}
}

func TestPackPoints(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	pts := []DatePoint{{100, t0}, {5000, t0.Add(time.Hour)}, {5001, t0.Add(30 * time.Minute)}, {90_000, t0.Add(48 * time.Hour)}}
	b, err := base64.StdEncoding.DecodeString(packPoints(pts))
	if err != nil {
		t.Fatal(err)
	}
	z, err := zlib.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(z)
	var got []DatePoint
	a, ts := 0, int64(0)
	for len(raw) > 0 {
		d, k := binary.Uvarint(raw)
		raw = raw[k:]
		dt, k2 := binary.Varint(raw)
		raw = raw[k2:]
		a, ts = a+int(d), ts+dt
		got = append(got, DatePoint{a, time.Unix(ts, 0).UTC()})
	}
	if len(got) != len(pts) {
		t.Fatalf("%v", got)
	}
	for i := range pts {
		if got[i].Article != pts[i].Article || !got[i].Date.Equal(pts[i].Date) {
			t.Fatalf("%d: %v want %v", i, got[i], pts[i])
		}
	}
}

func TestPackTrace(t *testing.T) {
	tr := []TraceReq{
		{Kind: 'c', From: 1_002_500, To: 1_004_999, Sent: 30 * time.Millisecond, First: 120 * time.Millisecond, Done: 900 * time.Millisecond, Lines: 2500, Result: 'o'},
		{Kind: 'p', From: 1_000_000, To: 1_000_099, Sent: 0, First: 0, Done: 5 * time.Second, Lines: 0, Result: 'n'},
		{Kind: 'h', From: 1_003_000, To: 1_004_999, Sent: 4 * time.Second, First: time.Microsecond, Done: 2 * time.Second, Lines: 7, Result: 's'},
	}
	b, err := base64.StdEncoding.DecodeString(packTrace(tr, 1_000_000))
	if err != nil {
		t.Fatal(err)
	}
	z, err := zlib.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(z)
	var got []string
	sent := uint64(0)
	for len(raw) > 0 {
		kind, res := raw[0], raw[1]
		raw = raw[2:]
		var v [6]uint64
		for i := range v {
			x, k := binary.Uvarint(raw)
			if k <= 0 {
				t.Fatal("short")
			}
			v[i], raw = x, raw[k:]
		}
		sent += v[0]
		got = append(got, fmt.Sprintf("%c%c sent %d first %d done %d from %d to %d lines %d", kind, res, sent, v[1], v[2],
			1_000_000+v[3], 1_000_000+v[3]+v[4], v[5]))
	}
	want := "pn sent 0 first 0 done 5000 from 1000000 to 1000099 lines 0|" +
		"co sent 30 first 121 done 900 from 1002500 to 1004999 lines 2500|" +
		"hs sent 4000 first 1 done 2000 from 1003000 to 1004999 lines 7"
	if g := strings.Join(got, "|"); g != want {
		t.Fatalf("%s\nwant %s", g, want)
	}
}

func TestRisingDatesAndDateAt(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	pts := risingDates([]DatePoint{{5000, t0.Add(time.Hour)}, {1000, t0}, {3000, t0.Add(2 * time.Hour)}, {9000, t0.Add(5 * time.Hour)},
		{9000, t0.Add(6 * time.Hour)}, {7000, time.Time{}}})
	if len(pts) != 3 || pts[0].Article != 1000 || pts[1].Article != 3000 || pts[2].Article != 9000 {
		t.Fatalf("%v", pts) // 5000 (earlier than 3000), the second 9000 and the undated 7000 are left out
	}
	if got := dateAt(pts, 2000); got != float64(t0.Add(time.Hour).Unix()) {
		t.Fatalf("between: %v", got)
	}
	if dateAt(pts, 1) != float64(t0.Unix()) || dateAt(pts, 99_999) != float64(t0.Add(5*time.Hour).Unix()) {
		t.Fatal("outside the points")
	}
	if got := articleAtTime(pts, t0.Add(time.Hour)); got != 2000 {
		t.Fatalf("article at 1:00: %d", got)
	}
	if articleAtTime(pts, t0) != 1000 || articleAtTime(pts, t0.Add(5*time.Hour)) != 9000 ||
		articleAtTime(pts, t0.Add(-time.Minute)) != 0 || articleAtTime(pts, t0.Add(6*time.Hour)) != 0 {
		t.Fatal("article at the ends or outside")
	}
}

// TestFindAlso: a small post 10 h before the start; a second start at its time finds it
// after a few chunks, a single start only after reading the hours in between on both sides.
func TestFindAlso(t *testing.T) {
	g := crossGroup("alt.binaries.day", 1_000_000, time.Second, 1, nil)
	p, _ := findSetup(t, g)
	read := func(also bool) int {
		req, log := findReq(g.Name)
		post := dateBase.Add(postAt)
		req.From, req.To, req.Center = post.Add(-4*time.Hour), post.Add(14*time.Hour), post.Add(10*time.Hour)
		req.Workers = 4 // few chunks at once: the order shows
		if also {
			req.Also = post.Add(-time.Minute)
		}
		res, err := Find(context.Background(), p, req)
		if err != nil || !res.Complete {
			t.Fatalf("also %v: %v %v\n%s", also, err, res.Complete, strings.Join(*log, "\n"))
		}
		return res.Groups[0].Result.ReadToFirst
	}
	one, two := read(false), read(true)
	if two*3 > one {
		t.Fatalf("read to the first hit: one start %d, two %d", one, two)
	}
}

// coverIdx: a local index that has read the spans whole and knows no header there.
type coverIdx struct{ spans [][2]time.Time }

func (c *coverIdx) Lookup(group, header string) []int { return nil }
func (c *coverIdx) Collect(group string) (func(int, []byte), func() error) {
	return func(int, []byte) {}, func() error { return nil }
}
func (c *coverIdx) Covered(group, header string, from, to time.Time) [][2]time.Time { return c.spans }

func TestUnskipped(t *testing.T) {
	got := unskipped(1, 100, [][2]int{{0, 0}, {50, 60}, {10, 20}, {95, 200}})
	if fmt.Sprint(got) != "[[1 9] [21 49] [61 94]]" {
		t.Fatal(got)
	}
	if got := unskipped(10, 20, [][2]int{{1, 30}}); len(got) != 0 {
		t.Fatal(got)
	}
}

// TestFindCovered: the hours the local index read whole (without the post) are read last;
// if the index was wrong and the post is there, the second pass still finds it.
func TestFindCovered(t *testing.T) {
	g := crossGroup("alt.binaries.day", 1_000_000, time.Second, 1, nil)
	p, _ := findSetup(t, g)
	post := dateBase.Add(postAt)
	run := func(spans [][2]time.Time) (FindResult, string) {
		req, log := findReq(g.Name)
		req.From, req.To, req.Center = post.Add(-4*time.Hour), post.Add(14*time.Hour), post.Add(10*time.Hour)
		req.Workers = 4
		var pts []DatePoint // as the index's reads leave them: points every few hours
		for n := 1; n <= 1_000_000; n += 3 * 3600 {
			pts = append(pts, DatePoint{Article: n, Date: dateBase.Add(time.Duration(n) * time.Second)})
		}
		req.Dates = &memCache{pts: map[string][]DatePoint{g.Name: pts}}
		req.Index = &coverIdx{spans}
		res, err := Find(context.Background(), p, req)
		if err != nil || !res.Complete {
			t.Fatalf("%v %v\n%s", err, res.Complete, strings.Join(*log, "\n"))
		}
		return res, strings.Join(*log, "\n")
	}
	plain, _ := run(nil)
	// the 9 hours between the start and the post are known: read last
	skip, log := run([][2]time.Time{{post.Add(time.Hour), post.Add(10 * time.Hour)}})
	if !strings.Contains(log, "the local index read") || strings.Contains(log, "not in the rest") {
		t.Fatal(log)
	}
	if a, b := plain.Groups[0].Result.ReadToFirst, skip.Groups[0].Result.ReadToFirst; b*3 > a*2 {
		t.Fatalf("read to the first hit: plain %d, skipping %d", a, b)
	}
	// the index is wrong: the post lies in the span it knows
	_, log = run([][2]time.Time{{post.Add(-4 * time.Hour), post.Add(4 * time.Hour)}})
	if !strings.Contains(log, "not in the rest") {
		t.Fatal(log)
	}
}

// TestFindParallelGroups: the first group (the smaller window) answers every subject
// request slowly and holds no post; with ParallelGroups the group with the post starts
// next to it and is found long before the slow one ends; one after another it waits.
func TestFindParallelGroups(t *testing.T) {
	big := crossGroup("alt.binaries.big", 2_000_000, 500*time.Millisecond, 3, nil)
	slowGroup := testkit.Group{Name: "alt.binaries.slow", First: 1, Last: 200_000, Article: func(n int) testkit.Article {
		a := testkit.DefaultArticle(n)
		a.Date = dateBase.Add(time.Duration(n) * 5 * time.Second)
		return a
	}}
	const lag = 3 * time.Second
	slow := func(group, cmd string, _, _ int) time.Duration {
		if group == slowGroup.Name && !strings.Contains(cmd, "Date") && (strings.Contains(cmd, "HDR") || strings.Contains(cmd, "OVER")) {
			return lag
		}
		return 0
	}
	for _, parallel := range []bool{false, true} {
		s := testkit.Start(t, testkit.Options{Groups: []testkit.Group{big, slowGroup}, MaxConns: 16, Faults: testkit.Faults{DelayFor: slow}})
		p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr(), Compress: true}, MaxConns: 16})
		req, log := findReq(slowGroup.Name, big.Name)
		req.ParallelGroups = parallel
		req.scan.HedgeAfter = 10 * time.Second // (no copies of the slow requests)
		t0 := time.Now()
		res, err := Find(context.Background(), p, req)
		took := time.Since(t0)
		p.Close()
		if err != nil || !res.Complete {
			t.Fatalf("parallel %v: complete %v, err %v\n%s", parallel, res.Complete, err, strings.Join(*log, "\n"))
		}
		switch {
		case parallel && took >= lag:
			t.Errorf("parallel: found after %s, want before the slow group's first answers (%s)\n%s", took, lag, strings.Join(*log, "\n"))
		case !parallel && took < lag:
			t.Errorf("one after another: found after %s, before the slow group could end", took)
		}
	}
}

// TestFindParallelRestarts: groups at the same time; the small one finds the post
// incomplete while the big one still scans its whole window without a hit: the big one
// stops and is searched again only in the post's time span, where the rest is.
func TestFindParallelRestarts(t *testing.T) {
	old := restartSize
	restartSize = 10_000
	defer func() { restartSize = old }()
	big := crossGroup("alt.binaries.big", 2_000_000, 500*time.Millisecond, 3, nil)
	small := crossGroup("alt.binaries.small", 200_000, 5*time.Second, 1, func(file, _ int) bool { return file == 3 })
	var narrowed sync.Once
	var bigFirst time.Time
	slow := func(group, cmd string, _, _ int) time.Duration {
		if strings.Contains(cmd, "Date") || !(strings.Contains(cmd, "HDR") || strings.Contains(cmd, "OVER")) {
			return 0
		}
		switch group {
		case small.Name:
			return 1500 * time.Millisecond
		case big.Name:
			narrowed.Do(func() { bigFirst = time.Now() })
			return 3 * time.Second // (no answer before the small group ends)
		}
		return 0
	}
	s := testkit.Start(t, testkit.Options{Groups: []testkit.Group{big, small}, MaxConns: 16, Faults: testkit.Faults{DelayFor: slow}})
	p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr(), Compress: true}, MaxConns: 16})
	t.Cleanup(p.Close)
	req, log := findReq(big.Name, small.Name)
	req.ParallelGroups = true
	req.scan.HedgeAfter = 10 * time.Second
	res, err := Find(context.Background(), p, req)
	all := strings.Join(*log, "\n")
	if err != nil || !res.Complete {
		t.Fatalf("complete %v, err %v\n%s", res.Complete, err, all)
	}
	if bigFirst.IsZero() || !strings.Contains(all, "searching "+big.Name+" only from") {
		t.Fatalf("the big group was not searched again in the narrower window:\n%s", all)
	}
	last := res.Groups[len(res.Groups)-1]
	if last.Plan.Group != big.Name || last.Plan.Size() > 3*3600*2+20_000 {
		t.Fatalf("last group %s, %d articles\n%s", last.Plan.Group, last.Plan.Size(), all)
	}
}
