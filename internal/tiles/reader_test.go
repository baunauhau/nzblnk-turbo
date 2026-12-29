package tiles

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

// TestReadChunksPartnerCut: two parts go on one connection and the first hangs. A copy on
// the other connection wins it and cuts the first connection; the part behind it is read
// again, and that counts as no failure (one try only here). Each part is committed once.
func TestReadChunksPartnerCut(t *testing.T) {
	var mu sync.Mutex
	asked := map[int]int{}
	g := testkit.Group{Name: "alt.binaries.test", First: 1, Last: 4000, Article: testkit.DefaultArticle}
	s := testkit.Start(t, testkit.Options{Groups: []testkit.Group{g}, Faults: testkit.Faults{
		DelayFor: func(_, cmd string, first, _ int) time.Duration {
			if cmd != "XOVER" {
				return 0
			}
			mu.Lock()
			defer mu.Unlock()
			if asked[first]++; first == 1 && asked[first] == 1 {
				return 3 * time.Second
			}
			return 0
		}}})
	pl := pool.New(pool.Config{MaxConns: 2, NNTP: nntp.Config{Addr: s.Addr(), Compress: true, DialTimeout: 5 * time.Second}})
	defer pl.Close()
	ranges := []nntp.Range{{First: 1, Last: 1000}, {First: 1001, Last: 2000}, {First: 2001, Last: 3000}, {First: 3001, Last: 4000}}
	var limit atomic.Int32
	limit.Store(2)
	commits := map[int]int{}
	lines := map[int]int64{}
	t0 := time.Now()
	err := readChunks(context.Background(), pl, g.Name, ranges, []int{0, 1, 2, 3}, 2, &limit, &progress{},
		Hedge{After: 200 * time.Millisecond, Times: 3, Stall: 30 * time.Second, Tries: 1, Depth: 2},
		func(owner int, _ []seenLine, n int64) {
			mu.Lock()
			commits[owner]++
			lines[owner] += n
			first := commits[0]+commits[1] == 1
			mu.Unlock()
			if first {
				// the winning copy is busy for a while: the cut connection gives its other
				// part back first, rather than this one copying that too
				time.Sleep(300 * time.Millisecond)
			}
		})
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(t0); d > 2500*time.Millisecond {
		t.Fatalf("waited for the hanging part: %s", d)
	}
	mu.Lock()
	defer mu.Unlock()
	for o := range 4 {
		if commits[o] != 1 || lines[o] != 1000 {
			t.Fatalf("part %d: %d commits, %d lines", o, commits[o], lines[o])
		}
	}
	if asked[1] != 2 { // (the server never got to the cut connection's second request)
		t.Fatalf("asked %v", asked)
	}
}
