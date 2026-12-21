package search

import (
	"context"
	"fmt"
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
	return FindRequest{Header: "Cross Post", Groups: groups, Workers: 16, StopWhenComplete: true,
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
	p, s := findSetup(t, big, small)
	req, log := findReq(small.Name, big.Name)
	ix := &fakeIndex{at: map[string][]int{big.Name: {1_200_090}}, collected: map[string]int{}}
	req.Index, req.IndexWindow = ix, 100_000
	res, err := Find(context.Background(), p, req)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Complete || len(res.Groups) != 1 || !res.Groups[0].Plan.FromIndex || res.Groups[0].Plan.Group != big.Name {
		t.Fatalf("%+v\n%s", res.Groups, strings.Join(*log, "\n"))
	}
	if n := s.Count("XHDR Date"); n != 0 {
		t.Fatalf("%d date probes with an index hit", n)
	}
	if ix.collected[big.Name] == 0 {
		t.Fatal("subjects not collected for the index")
	}
}

func TestFindIndexWrong(t *testing.T) {
	small := crossGroup("alt.binaries.small", 200_000, 5*time.Second, 1, nil)
	p, _ := findSetup(t, small)
	req, log := findReq(small.Name)
	req.Index, req.IndexWindow = &fakeIndex{at: map[string][]int{small.Name: {20_000}}, collected: map[string]int{}}, 5_000
	res, err := Find(context.Background(), p, req)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Complete || len(res.Groups) != 2 || res.Groups[1].Plan.FromIndex {
		t.Fatalf("%+v\n%s", res.Groups, strings.Join(*log, "\n"))
	}
}

func TestFindCacheOrder(t *testing.T) {
	big := crossGroup("alt.binaries.big", 2_000_000, 500*time.Millisecond, 3, nil)
	small := crossGroup("alt.binaries.small", 200_000, 5*time.Second, 1, nil)
	p, _ := findSetup(t, big, small)
	req, log := findReq(big.Name, small.Name)
	req.Dates = &memCache{pts: map[string][]DatePoint{}}
	if _, err := Find(context.Background(), p, req); err != nil { // fills the cache
		t.Fatal(err)
	}
	req.Groups = []string{big.Name, small.Name}
	*log = nil
	res, err := Find(context.Background(), p, req)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(*log, "\n")
	// the small group was searched first, so the cache knows only it: no order from the cache
	if !res.Complete || res.Groups[0].Plan.Group != small.Name {
		t.Fatalf("%+v\n%s", res.Groups, all)
	}
	// with both groups in the cache, the order comes from it
	if _, err := Dates(context.Background(), p, DateOptions{Group: big.Name, First: 1, Last: 2_000_000, Workers: 16, Cache: req.Dates},
		[]time.Time{req.From, req.To}); err != nil {
		t.Fatal(err)
	}
	*log = nil
	if res, err = Find(context.Background(), p, req); err != nil || !res.Complete {
		t.Fatal(err)
	}
	if all = strings.Join(*log, "\n"); !strings.Contains(all, "from the date cache") {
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
