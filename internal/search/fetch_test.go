package search

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/pool"
	"github.com/baunauhau/nzblnk-turbo/internal/testkit"
)

// TestPoolHeadersDrains: a request cancelled while its answer comes in returns at once,
// gets no line after that, and its connection goes back to the pool (not cut); one whose
// answer stopped is cut.
func TestPoolHeadersDrains(t *testing.T) {
	g := testkit.Group{Name: "a.b.drain", First: 1, Last: 2_000_000}
	f := testkit.Faults{Stall: func(cmd string, first, last int) (int, bool) { return 10, first == 1_000_001 }}
	s := testkit.Start(t, testkit.Options{Groups: []testkit.Group{g}, MaxConns: 4, Faults: f})
	p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr()}, MaxConns: 4, AbortGrace: 3 * time.Second})
	t.Cleanup(p.Close)
	fetch := PoolHeaders(p, g.Name, 20*time.Second)

	// flowing: cancelled after its first lines
	ctx, cancel := context.WithCancel(context.Background())
	var returned atomic.Bool
	var late atomic.Int64
	n := 0
	var tc time.Time
	err := fetch(ctx, 1, 20_000, func(int, []byte) {
		if returned.Load() {
			late.Add(1)
		}
		if n++; n == 100 {
			tc = time.Now()
			cancel()
		}
	})
	returned.Store(true)
	if err == nil || tc.IsZero() || time.Since(tc) > 500*time.Millisecond {
		t.Fatalf("cancelled request: err %v, returned %s after the cancel", err, time.Since(tc))
	}
	deadline := time.Now().Add(drainMax + time.Second)
	for p.Stats().Idle == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	st := p.Stats()
	t.Logf("flowing: %d lines, %+v", n, st)
	if late.Load() > 0 || st.Discarded != 0 || st.Idle != 1 {
		t.Fatalf("flowing: %d lines after return, discarded %d, idle %d", late.Load(), st.Discarded, st.Idle)
	}

	// stopped answer: cancelled once it has been silent for longer than drainQuiet
	ctx, cancel = context.WithCancel(context.Background())
	n = 0
	go func() { time.Sleep(drainQuiet + 300*time.Millisecond); cancel() }()
	err = fetch(ctx, 1_000_001, 1_100_000, func(int, []byte) { n++ })
	if st := p.Stats(); err == nil || st.Discarded != 1 {
		t.Fatalf("stopped: err %v, %d lines, %+v", err, n, st)
	}
}

// A server that answers beyond the range asked for: only the lines of the range count
// (Subject and overview reads alike).
func TestFetchDropsLinesOutside(t *testing.T) {
	g := testkit.Group{Name: "a.b.beyond", First: 1, Last: 1000}
	s := testkit.Start(t, testkit.Options{Groups: []testkit.Group{g}, Faults: testkit.Faults{Beyond: 50}})
	p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr()}, MaxConns: 2})
	t.Cleanup(p.Close)
	for name, fetch := range map[string]FetchFunc{"headers": PoolHeaders(p, g.Name, 5*time.Second), "overview": PoolOverview(p, g.Name, 5*time.Second)} {
		var got []int
		if err := fetch(context.Background(), 100, 199, func(n int, _ []byte) { got = append(got, n) }); err != nil {
			t.Fatal(err)
		}
		if len(got) != 100 || got[0] != 100 || got[99] != 199 {
			t.Fatalf("%s: %d lines, %v .. %v", name, len(got), got[0], got[len(got)-1])
		}
	}
}
