package search

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/pool"
	"github.com/baunauhau/nzblnk-turbo/internal/testkit"
)

// fake is a FetchFunc with per-range behaviour.
type fake struct {
	missing  func(n int) bool                              // article does not exist
	hangAt   func(first, last int, call int) int           // hang after this article (-1 = no hang)
	failAt   func(first, last int, call int) bool          // fail at once, nothing read
	errAfter func(first, last int, call int) int           // fail after this article (-1 = no)
	delay    func(first, last int) time.Duration           // per request
	slow     func(first, last int, call int) time.Duration // per line
	calls    sync.Map                                      // "first-last" -> *atomic.Int64
	requests atomic.Int64
}

func (f *fake) fetch(ctx context.Context, first, last int, line func(int, []byte)) error {
	f.requests.Add(1)
	v, _ := f.calls.LoadOrStore(fmt.Sprintf("%d", last), new(atomic.Int64)) // count per chunk (same last)
	call := int(v.(*atomic.Int64).Add(1))
	if f.delay != nil {
		select {
		case <-time.After(f.delay(first, last)):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if f.failAt != nil && f.failAt(first, last, call) {
		return errors.New("server error")
	}
	hang := -1
	if f.hangAt != nil {
		hang = f.hangAt(first, last, call)
	}
	for n := first; n <= last; n++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if f.missing != nil && f.missing(n) {
			continue
		}
		line(n, []byte(fmt.Sprintf("subject %d", n)))
		if f.slow != nil {
			if d := f.slow(first, last, call); d > 0 {
				select {
				case <-time.After(d):
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		}
		if n == hang {
			<-ctx.Done()
			return ctx.Err()
		}
		if f.errAfter != nil && n == f.errAfter(first, last, call) {
			return errors.New("connection lost")
		}
	}
	return nil
}

func quick(o ScanOptions) ScanOptions {
	o.HedgeAfter, o.IdleHedge = 60*time.Millisecond, 30*time.Millisecond
	return o
}

// run scans and checks that every existing article came exactly once.
func run(t *testing.T, o ScanOptions, f *fake) ScanStats {
	t.Helper()
	got := map[int]int{}
	st, err := Scan(context.Background(), o, f.fetch, func(n int, _ []byte) bool { got[n]++; return false })
	if err != nil {
		t.Fatal(err)
	}
	for n := o.First; n <= o.Last; n++ {
		want := 1
		if f.missing != nil && f.missing(n) {
			want = 0
		}
		if got[n] != want {
			t.Fatalf("article %d delivered %d times (stats %+v)", n, got[n], st)
		}
	}
	if st.Lines != len(got) {
		t.Fatalf("lines %d, delivered %d", st.Lines, len(got))
	}
	return st
}

func TestScanAll(t *testing.T) {
	f := &fake{missing: func(n int) bool { return n%97 == 0 || (n >= 3000 && n < 3400) }}
	o := quick(ScanOptions{First: 1, Last: 20_000, Chunk: 1000, Workers: 4})
	o.HedgeAfter, o.IdleHedge = 2*time.Second, 2*time.Second // no part is slow here: a copy would come from a busy machine only
	st := run(t, o, f)
	if st.ChunksDone != 20 || st.Hedges != 0 || st.ChunksFailed != 0 {
		t.Fatalf("stats %+v", st)
	}
}

func TestScanOrder(t *testing.T) {
	f := &fake{}
	var first []int
	_, err := Scan(context.Background(), ScanOptions{First: 1, Last: 50_000, Chunk: 1000, Workers: 1, Center: 30_500}, f.fetch,
		func(n int, _ []byte) bool {
			if len(first) == 0 || (n-1)/1000 != (first[len(first)-1]-1)/1000 {
				first = append(first, n)
			}
			return false
		})
	if err != nil {
		t.Fatal(err)
	}
	// nearest chunks first: 30001.. then its neighbours alternately
	if first[0] != 30_001 || (first[1] != 29_001 && first[1] != 31_001) {
		t.Fatalf("order %v", first[:4])
	}
}

// TestScanRank: with Rank the chunks are read in its order, here outward from two starts
// at once.
func TestScanRank(t *testing.T) {
	f := &fake{}
	var first []int
	dist := func(a, b int) float64 { return math.Abs(float64(a - b)) }
	rank := func(lo, hi int) float64 { m := (lo + hi) / 2; return math.Min(dist(m, 10_500), dist(m, 40_500)) }
	_, err := Scan(context.Background(), ScanOptions{First: 1, Last: 50_000, Chunk: 1000, Workers: 1, Center: 10_500, Rank: rank},
		f.fetch, func(n int, _ []byte) bool {
			if len(first) == 0 || (n-1)/1000 != (first[len(first)-1]-1)/1000 {
				first = append(first, n)
			}
			return false
		})
	if err != nil {
		t.Fatal(err)
	}
	starts := map[int]bool{first[0]: true, first[1]: true}
	if !starts[10_001] || !starts[40_001] {
		t.Fatalf("order %v", first[:6])
	}
	for _, n := range first[2:6] { // then the neighbours of both
		if n != 9_001 && n != 11_001 && n != 39_001 && n != 41_001 {
			t.Fatalf("order %v", first[:6])
		}
	}
}

// TestScanHedge: a chunk hangs after 10 lines; a second copy reads the rest from article 11
// on, and the scan does not wait for the hanging one.
func TestScanHedge(t *testing.T) {
	var fromSeen atomic.Int64
	f := &fake{hangAt: func(first, last, call int) int {
		if last == 5000 {
			if call == 1 {
				return 4010
			}
			fromSeen.Store(int64(first))
		}
		return -1
	}}
	t0 := time.Now()
	st := run(t, quick(ScanOptions{First: 1, Last: 10_000, Chunk: 1000, Workers: 3}), f)
	if st.Hedges == 0 || fromSeen.Load() != 4011 {
		t.Fatalf("hedge copy from %d, stats %+v", fromSeen.Load(), st)
	}
	if d := time.Since(t0); d > time.Second {
		t.Fatalf("took %s", d)
	}
}

// TestScanTrace: every request is in the trace: the chunk that hangs after 10 lines is cut
// short when its second copy (from article 11 of it) has read it; a probe that hits.
func TestScanTrace(t *testing.T) {
	f := &fake{hangAt: func(first, last, call int) int {
		if last == 5000 && call == 1 {
			return 4010
		}
		return -1
	}}
	o := quick(ScanOptions{First: 1, Last: 10_000, Chunk: 1000, Workers: 3, Trace: true, Probes: []int{7000},
		ProbeCoarse: 1, Probe: func(v []byte) bool {
			var n int
			fmt.Sscanf(string(v), "subject %d", &n)
			return n == 7050
		}})
	st := run(t, o, f)
	if len(st.Trace) != st.Copies+st.Probes {
		t.Fatalf("%d in the trace, %d copies, %d probes", len(st.Trace), st.Copies, st.Probes)
	}
	var hung, hedge, probe bool
	for _, r := range st.Trace {
		switch {
		case r.Kind == 'c' && r.From == 4001 && r.Lines == 10 && r.Result == 's' && r.First > 0:
			hung = true
		case r.Kind == 'h' && r.From == 4011 && r.To == 5000 && r.Result == 'o' && r.Lines == 990:
			hedge = true
		case r.Kind == 'p' && r.From == 7000 && r.Result == 'x':
			probe = true
		}
		if r.Done <= 0 || r.First > r.Done {
			t.Fatalf("times %+v", r)
		}
	}
	if !hung || !hedge || !probe {
		t.Fatalf("hung %v hedge %v probe %v: %+v", hung, hedge, probe, st.Trace)
	}
	if st := run(t, quick(ScanOptions{First: 1, Last: 3000, Chunk: 1000, Workers: 2}), &fake{}); st.Trace != nil {
		t.Fatal("a trace without Trace")
	}
}

// TestScanStraggler: with nothing new left, idle workers take over a slow chunk early.
func TestScanStraggler(t *testing.T) {
	f := &fake{}
	f.delay = func(first, last int) time.Duration { // the first copy of the last chunk is very slow
		v, _ := f.calls.Load(fmt.Sprintf("%d", last))
		if last == 1000 && v.(*atomic.Int64).Load() == 1 {
			return 10 * time.Second
		}
		return time.Millisecond
	}
	t0 := time.Now()
	o := ScanOptions{First: 1, Last: 8000, Chunk: 1000, Workers: 4, HedgeAfter: 5 * time.Second, IdleHedge: 50 * time.Millisecond}
	st := run(t, o, f)
	if d := time.Since(t0); d > 2*time.Second || st.Hedges == 0 {
		t.Fatalf("straggler not taken over: %s, %+v", d, st)
	}
}

func TestScanStop(t *testing.T) {
	f := &fake{delay: func(int, int) time.Duration { return 5 * time.Millisecond }}
	st, err := Scan(context.Background(), ScanOptions{First: 1, Last: 1_000_000, Chunk: 1000, Workers: 4, Center: 500_000}, f.fetch,
		func(n int, _ []byte) bool { return n == 500_500 })
	if err != nil || !st.Stopped || st.Lines > 20_000 {
		t.Fatalf("stop: %v %+v", err, st)
	}
}

func TestScanFailures(t *testing.T) {
	// requests ending at 3000 always fail: the chunk is split, the last piece given up
	f := &fake{failAt: func(first, last, call int) bool { return last == 3000 }}
	got := map[int]int{}
	st, err := Scan(context.Background(), quick(ScanOptions{First: 1, Last: 10_000, Chunk: 1000, Workers: 3}), f.fetch,
		func(n int, _ []byte) bool { got[n]++; return false })
	if err != nil || st.Split != 1 || st.ChunksFailed != 1 || st.FailedArticles != 250 || len(got) != 9750 {
		t.Fatalf("err %v, got %d, %+v", err, len(got), st)
	}
	// only the exact bounds of one chunk fail (a range fault): the pieces read all of it
	f = &fake{failAt: func(first, last, call int) bool { return first == 2001 && last == 3000 }}
	got = map[int]int{}
	st, err = Scan(context.Background(), quick(ScanOptions{First: 1, Last: 10_000, Chunk: 1000, Workers: 3}), f.fetch,
		func(n int, _ []byte) bool { got[n]++; return false })
	if err != nil || st.Split != 1 || st.ChunksFailed != 0 || len(got) != 10_000 {
		t.Fatalf("err %v, got %d, %+v", err, len(got), st)
	}
	for n, k := range got {
		if k != 1 {
			t.Fatalf("article %d delivered %d times", n, k)
		}
	}
	// requests from 4401 to 5000 fail at once, the first one after reading 4001..4400: only
	// the rest is split, nothing comes twice
	f = &fake{failAt: func(first, last, call int) bool { return first == 4401 && last == 5000 },
		errAfter: func(first, last, call int) int {
			if last == 5000 {
				return 4400
			}
			return -1
		}}
	got = map[int]int{}
	st, err = Scan(context.Background(), quick(ScanOptions{First: 1, Last: 10_000, Chunk: 1000, Workers: 3}), f.fetch,
		func(n int, _ []byte) bool { got[n]++; return false })
	if err != nil || st.Split != 1 || st.ChunksFailed != 0 || len(got) != 10_000 {
		t.Fatalf("err %v, got %d, %+v", err, len(got), st)
	}
	for n, k := range got {
		if k != 1 {
			t.Fatalf("article %d delivered %d times", n, k)
		}
	}
	// a chunk failing twice then working is read completely
	f = &fake{failAt: func(first, last, call int) bool { return last == 3000 && call <= 2 }}
	if st := run(t, quick(ScanOptions{First: 1, Last: 10_000, Chunk: 1000, Workers: 3}), f); st.ChunksFailed != 0 {
		t.Fatalf("%+v", st)
	}
	// most chunks fail: the scan fails
	f = &fake{failAt: func(first, last, call int) bool { return last%2000 != 0 || last <= 6000 }}
	if _, err := Scan(context.Background(), quick(ScanOptions{First: 1, Last: 10_000, Chunk: 1000, Workers: 3}), f.fetch,
		func(int, []byte) bool { return false }); !errors.Is(err, ErrScanFailed) {
		t.Fatalf("want ErrScanFailed, got %v", err)
	}
}

func TestScanCancel(t *testing.T) {
	f := &fake{delay: func(int, int) time.Duration { return 50 * time.Millisecond }}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := Scan(ctx, ScanOptions{First: 1, Last: 1_000_000, Chunk: 1000, Workers: 4}, f.fetch,
		func(int, []byte) bool { return false }); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancel: %v", err)
	}
}

// TestScanPool: through the pool and the fake server with stalls and the 4 KiB fault.
func TestScanPool(t *testing.T) {
	g := testkit.Group{Name: "alt.binaries.test", First: 1, Last: 60_000}
	stall := func(cmd string, first, last int) (int, bool) { return 50, first == 20_001 } // every first try of this chunk
	s := testkit.Start(t, testkit.Options{User: "u", Pass: "p", MaxConns: 8, Groups: []testkit.Group{g},
		Faults: testkit.Faults{Compress4K: true, Stall: stall}})
	p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr(), User: "u", Pass: "p", Compress: true}, MaxConns: 8})
	defer p.Close()
	got := map[int]int{}
	t0 := time.Now()
	st, err := Scan(context.Background(), quick(ScanOptions{First: 1, Last: 60_000, Chunk: 5000, Workers: 8}),
		PoolHeaders(p, g.Name, 5*time.Second), func(n int, _ []byte) bool { got[n]++; return false })
	if err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= 60_000; n++ {
		if got[n] != 1 {
			t.Fatalf("article %d: %d times (%+v)", n, got[n], st)
		}
	}
	if st.Hedges == 0 || time.Since(t0) > 20*time.Second { // the stall lasts 50 s
		t.Fatalf("stalled chunk not taken over in time: %s %+v", time.Since(t0), st)
	}
}

func TestScanProbing(t *testing.T) {
	inPost := func(n int) bool { return n >= 1_500_000 && n <= 1_540_000 && n%7 == 0 }
	num := func(v []byte) int {
		var n int
		fmt.Sscanf(string(v), "subject %d", &n)
		return n
	}
	f := &fake{delay: func(int, int) time.Duration { return 2 * time.Millisecond }}
	o := quick(ScanOptions{First: 1, Last: 2_000_000, Center: 100_000, Workers: 16,
		Probe: func(v []byte) bool { return inPost(num(v)) }})
	o.Probes, o.ProbeCoarse = ProbeGrid(o.Center, o.First, o.Last, 100_000, 10_000, 20_000)
	st, err := Scan(context.Background(), o, f.fetch, func(n int, _ []byte) bool { return inPost(n) })
	if err != nil {
		t.Fatal(err)
	}
	if !st.Stopped || !inPost(st.ProbeHit) {
		t.Fatalf("no probe hit: %+v", st)
	}
	if st.Copies > 60 {
		t.Fatalf("%d chunk requests after a probe hit (without probing: ~290)", st.Copies)
	}
	t.Logf("probes %d, hit %d after %s, chunk requests %d", st.Probes, st.ProbeHit, st.ProbeHitAfter, st.Copies)
}

func TestProbeGrid(t *testing.T) {
	got, coarse := ProbeGrid(50_000, 1, 100_000, 20_000, 5_000, 100)
	if fmt.Sprint(got[:coarse]) != "[50000 70000 30000 90000 10000]" {
		t.Fatalf("coarse %v", got[:coarse])
	}
	if fmt.Sprint(got[coarse:coarse+4]) != "[60000 40000 80000 20000]" || len(got) != 5+5+10 {
		t.Fatalf("fine %v (%d)", got[coarse:], len(got))
	}
	if g, _ := ProbeGrid(50_000, 1, 100_000, 0, 5_000, 100); g != nil {
		t.Fatal("spacing 0 probes")
	}
	if g, c := ProbeGrid(50_000, 1, 1_000_000_000, 10, 5, 7); len(g) != 7 || c != 7 {
		t.Fatalf("limit: %d %d", len(g), c)
	}
}

func TestScanSkip(t *testing.T) {
	var mu sync.Mutex
	var asked [][2]int
	f := &fake{}
	fetch := func(ctx context.Context, first, last int, line func(int, []byte)) error {
		mu.Lock()
		asked = append(asked, [2]int{first, last})
		mu.Unlock()
		return f.fetch(ctx, first, last, line)
	}
	got := map[int]int{}
	o := quick(ScanOptions{First: 1, Last: 10_000, Chunk: 1000, Workers: 3, Center: 5000, Skip: [2]int{2500, 7500},
		Probes: []int{5000, 9000}, ProbeCoarse: 2, Probe: func([]byte) bool { return false }})
	st, err := Scan(context.Background(), o, fetch, func(n int, _ []byte) bool { got[n]++; return false })
	if err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= 10_000; n++ {
		want := 1
		if n >= 2500 && n <= 7500 {
			want = 0
		}
		if got[n] != want {
			t.Fatalf("article %d delivered %d times", n, got[n])
		}
	}
	for _, r := range asked {
		if r[1] >= 2500 && r[0] <= 7500 && r[1]-r[0] >= o.ProbeWindow { // a chunk, not the probe at 9000
			t.Fatalf("request %v reaches into the skipped part", r)
		}
	}
	if st.Probes != 1 || st.Chunks != 6 {
		t.Fatalf("probes %d (want 1: 5000 is skipped), chunks %d (want 6)", st.Probes, st.Chunks)
	}
	// the skipped part inside one chunk: the parts left and right of it only
	got = map[int]int{}
	if st, err := Scan(context.Background(), ScanOptions{First: 1, Last: 5000, Skip: [2]int{2000, 3000}}, fetch,
		func(n int, _ []byte) bool { got[n]++; return false }); err != nil || st.Chunks != 2 || len(got) != 3999 || got[2000]+got[3000] != 0 {
		t.Fatalf("%+v %v, %d articles", st, err, len(got))
	}
	// all skipped: nothing to read
	if st, err := Scan(context.Background(), ScanOptions{First: 1, Last: 1000, Skip: [2]int{1, 1000}}, fetch,
		func(int, []byte) bool { return false }); err != nil || st.Chunks != 0 {
		t.Fatalf("%+v %v", st, err)
	}
}

// TestScanDeadRange: a range the server never answers (every request is aborted by the
// stall watchdog without a line) is given up although its copies overlap: each copy that
// read nothing counts as a failure, not only the last one standing.
func TestScanDeadRange(t *testing.T) {
	dead := func(first, last int) bool { return first <= 3000 && last >= 2001 }
	f := &fake{
		delay: func(first, last int) time.Duration {
			if dead(first, last) {
				return 150 * time.Millisecond // silent until the watchdog aborts it
			}
			return 0
		},
		failAt: func(first, last, call int) bool { return dead(first, last) },
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got := map[int]int{}
	st, err := Scan(ctx, quick(ScanOptions{First: 1, Last: 10_000, Chunk: 1000, Workers: 3}), f.fetch,
		func(n int, _ []byte) bool { got[n]++; return false })
	if ctx.Err() != nil {
		t.Fatalf("the scan never ended: %d requests, %+v", f.requests.Load(), st)
	}
	if err != nil || st.FailedArticles != 1000 || len(got) != 9000 {
		t.Fatalf("err %v, got %d, %+v", err, len(got), st)
	}
	if n := f.requests.Load(); n > 60 {
		t.Fatalf("%d requests for one dead range", n)
	}
}

// TestScanDeadRangeAfterSome: a range that answers its first articles and then nothing
// (on every copy) is given up with what it delivered: the rest counts as failed, not as
// read. Its copies end cut (ctx cancelled), and a cut copy counts only what it delivered.
func TestScanDeadRangeAfterSome(t *testing.T) {
	fetch := func(ctx context.Context, first, last int, line func(int, []byte)) error {
		for n := first; n <= last; n++ {
			if n > 2300 && n <= 3000 {
				<-ctx.Done()
				return ctx.Err()
			}
			line(n, []byte(fmt.Sprintf("subject %d", n)))
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got := map[int]int{}
	o := quick(ScanOptions{First: 1, Last: 10_000, Chunk: 1000, Workers: 3, DeadAfter: 150 * time.Millisecond})
	st, err := Scan(ctx, o, fetch, func(n int, _ []byte) bool { got[n]++; return false })
	if ctx.Err() != nil || err != nil {
		t.Fatalf("err %v, ctx %v, %+v", err, ctx.Err(), st)
	}
	for n := 1; n <= 10_000; n++ {
		want := 1
		if n > 2300 && n <= 3000 {
			want = 0
		}
		if got[n] != want {
			t.Fatalf("article %d delivered %d times", n, got[n])
		}
	}
	if st.FailedArticles != 700 || st.Dead == 0 {
		t.Fatalf("failed articles %d, want the 700 never delivered (%+v)", st.FailedArticles, st)
	}
}

// TestScanDeadAfter: a range that never answers is given up after DeadAfter, not after
// every copy's stall timeout (here 2 s each).
func TestScanDeadAfter(t *testing.T) {
	dead := func(first, last int) bool { return first <= 3000 && last >= 2001 }
	f := &fake{
		delay: func(first, last int) time.Duration {
			if dead(first, last) {
				return 2 * time.Second
			}
			return 0
		},
		failAt: func(first, last, call int) bool { return dead(first, last) },
	}
	got := map[int]int{}
	t0 := time.Now()
	st, err := Scan(context.Background(), quick(ScanOptions{First: 1, Last: 10_000, Chunk: 1000, Workers: 3,
		DeadAfter: 150 * time.Millisecond}), f.fetch, func(n int, _ []byte) bool { got[n]++; return false })
	if err != nil || st.FailedArticles != 1000 || len(got) != 9000 {
		t.Fatalf("err %v, got %d, %+v", err, len(got), st)
	}
	if took := time.Since(t0); took > 1500*time.Millisecond || st.Dead < 2 {
		t.Fatalf("took %v, %d dead (chunk and pieces): %+v", took, st.Dead, st)
	}
}

// ProbeWindowAt widens the read of a probe: the post lies 500 articles after the only
// probe position, out of reach of the default 100 lines.
func TestScanProbeWindowAt(t *testing.T) {
	for _, wide := range []bool{false, true} {
		inPost := func(n int) bool { return n >= 1_500_500 && n < 1_500_600 }
		num := func(v []byte) int {
			var n int
			fmt.Sscanf(string(v), "subject %d", &n)
			return n
		}
		f := &fake{delay: func(int, int) time.Duration { return time.Millisecond }}
		o := quick(ScanOptions{First: 1, Last: 2_000_000, Center: 100_000, Workers: 4, KeepProbing: 1,
			Probe: func(v []byte) bool { return inPost(num(v)) }, Probes: []int{1_500_000}})
		if wide {
			o.ProbeWindowAt = func(p int) int { return 1000 }
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		st, _ := Scan(ctx, o, f.fetch, func(n int, _ []byte) bool { return inPost(n) })
		cancel()
		if (st.ProbeHit != 0) != wide {
			t.Fatalf("wide %v: probe hit %d", wide, st.ProbeHit)
		}
	}
}

// outageFetch reads fake articles, but every request fails at once while down() says so.
func outageFetch(down func() bool, requests *atomic.Int64) FetchFunc {
	return func(ctx context.Context, first, last int, line func(int, []byte)) error {
		requests.Add(1)
		if down() {
			return errors.New("connection reset by peer")
		}
		for n := first; n <= last; n++ {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			line(n, []byte(fmt.Sprintf("subject %d", n)))
			time.Sleep(10 * time.Microsecond)
		}
		return nil
	}
}

// TestScanOutage: the server answers nothing for 1.5 s in the middle of a scan: no range is
// given up, the scan pauses instead of sending everything again at once, and reads it all.
func TestScanOutage(t *testing.T) {
	t0 := time.Now()
	var reads atomic.Int64
	var requests atomic.Int64
	down := func() bool {
		if reads.Add(1) <= 20 { // the first requests work
			return false
		}
		d := time.Since(t0)
		return d > 0 && time.Since(t0) < 1500*time.Millisecond
	}
	got := map[int]int{}
	st, err := Scan(context.Background(), quick(ScanOptions{First: 1, Last: 100_000, Chunk: 1000, Workers: 8}),
		outageFetch(down, &requests), func(n int, _ []byte) bool { got[n]++; return false })
	if err != nil || st.ChunksFailed != 0 || st.FailedArticles != 0 || len(got) != 100_000 || st.Waited == 0 {
		t.Fatalf("err %v, got %d, %+v", err, len(got), st)
	}
	// without pauses, 8 workers fail thousands of requests in 1.5 s
	if r := requests.Load(); r > 300 {
		t.Fatalf("%d requests: the scan did not pause (%+v)", r, st)
	}
}

// TestScanServerDown: a server that stops answering for good ends the scan after Outage.
func TestScanServerDown(t *testing.T) {
	var reads, requests atomic.Int64
	down := func() bool { return reads.Add(1) > 5 }
	t0 := time.Now()
	_, err := Scan(context.Background(), quick(ScanOptions{First: 1, Last: 100_000, Chunk: 1000, Workers: 4, Outage: 800 * time.Millisecond}),
		outageFetch(down, &requests), func(int, []byte) bool { return false })
	if !errors.Is(err, ErrServerDown) {
		t.Fatalf("want ErrServerDown, got %v", err)
	}
	if took := time.Since(t0); took > 6*time.Second {
		t.Fatalf("took %v", took)
	}
}

// TestScanFinal: an answer no retry changes (login refused) ends the scan at once.
func TestScanFinal(t *testing.T) {
	var requests atomic.Int64
	fetch := func(ctx context.Context, first, last int, line func(int, []byte)) error {
		requests.Add(1)
		return nntp.ErrAuth
	}
	_, err := Scan(context.Background(), quick(ScanOptions{First: 1, Last: 100_000, Chunk: 1000, Workers: 4}),
		fetch, func(int, []byte) bool { return false })
	if !errors.Is(err, nntp.ErrAuth) || requests.Load() > 10 {
		t.Fatalf("%v after %d requests", err, requests.Load())
	}
}

// TestScanRankFocusesOnHit: with two starts, the first hit of the scan orders the chunks
// left around it: the front at the other start stops taking connections while the rest of
// the post is collected (a post of 32,000 articles at the second start).
func TestScanRankFocusesOnHit(t *testing.T) {
	const first, last, a, b = 1, 300_000, 60_000, 200_000
	post := func(n int) bool { return n >= b-16_000 && n < b+16_000 && n%40 == 0 }
	want := 0
	for n := first; n <= last; n++ {
		if post(n) {
			want++
		}
	}
	dist := func(x, y int) float64 { return math.Abs(float64(x - y)) }
	rank := func(lo, hi int) float64 { m := (lo + hi) / 2; return math.Min(dist(m, a), dist(m, b)) }
	run := func(focus bool) ScanStats {
		f := &fake{}
		seen := map[int]bool{}
		o := ScanOptions{First: first, Last: last, Chunk: 1000, Workers: 4, Center: a, Rank: rank}
		if focus {
			o.IsHit = func(n int) bool { return seen[n] }
		}
		st, err := Scan(context.Background(), o, f.fetch, func(n int, _ []byte) bool {
			if post(n) {
				seen[n] = true
			}
			return len(seen) == want
		})
		if err != nil || !st.Stopped {
			t.Fatalf("%v %+v", err, st)
		}
		return st
	}
	without, with := run(false), run(true)
	if with.Focus == 0 || with.Lines > 50_000 || with.Lines >= without.Lines*3/4 {
		t.Fatalf("lines read until complete: %d with the re-sort (focus %d), %d without", with.Lines, with.Focus, without.Lines)
	}
	t.Logf("lines read until complete: %d with the re-sort, %d without", with.Lines, without.Lines)
}

// TestScanSlowTail: at the end, a chunk that keeps getting lines but slowly (never silent
// long enough for a copy by HedgeAfter) gets a copy on a free connection.
func TestScanSlowTail(t *testing.T) {
	f := &fake{slow: func(first, last, call int) time.Duration {
		if last == 8000 && call == 1 {
			return 10 * time.Millisecond // 1,000 lines: 10 s
		}
		return 0
	}}
	f.delay = func(int, int) time.Duration { return 20 * time.Millisecond }
	o := ScanOptions{First: 1, Last: 8000, Chunk: 1000, Workers: 4, HedgeAfter: 5 * time.Second, IdleHedge: 50 * time.Millisecond}
	t0 := time.Now()
	st := run(t, o, f)
	if d := time.Since(t0); d > 3*time.Second || st.Hedges == 0 {
		t.Fatalf("slow chunk not taken over: %s, %+v", d, st)
	}
}

// TestScanEagerCopies: ranges fewer than the workers get copies at once; a first copy
// that hangs does not hold the read up (no hedge timer could fire in time here).
func TestScanEagerCopies(t *testing.T) {
	f := &fake{slow: func(first, last, call int) time.Duration {
		if call == 1 {
			return 10 * time.Millisecond // every first request: 2,000 lines, 20 s
		}
		return 0
	}}
	o := ScanOptions{Ranges: [][2]int{{1, 2000}, {5001, 7000}, {9001, 11000}}, Workers: 9, EagerCopies: 3,
		HedgeAfter: time.Minute, IdleHedge: time.Minute}
	t0 := time.Now()
	var mu sync.Mutex
	got := map[int]int{}
	st, err := Scan(context.Background(), o, f.fetch, func(n int, _ []byte) bool { mu.Lock(); got[n]++; mu.Unlock(); return false })
	if d := time.Since(t0); err != nil || d > 3*time.Second || st.Hedges < 3 {
		t.Fatalf("copies not sent at once: %v, %s, %+v", err, d, st)
	}
	for _, r := range o.Ranges {
		for n := r[0]; n <= r[1]; n++ {
			if got[n] != 1 {
				t.Fatalf("article %d delivered %d times", n, got[n])
			}
		}
	}
	if len(got) != 6000 {
		t.Fatalf("%d articles", len(got))
	}
}

// TestScanSide: side work goes before new chunks; a scan stopped by its sink cuts the side
// jobs that run (their ctx ends) and returns after they have returned.
func TestScanSide(t *testing.T) {
	f := &fake{delay: func(int, int) time.Duration { return 5 * time.Millisecond }}
	var mu sync.Mutex
	jobs, started, returned, cut := 2, 0, 0, 0
	var order []string
	o := ScanOptions{First: 1, Last: 100_000, Chunk: 1000, Workers: 4, Center: 1}
	o.Side = func(bool) func(context.Context) {
		mu.Lock()
		defer mu.Unlock()
		if jobs == 0 {
			return nil
		}
		jobs--
		started++
		order = append(order, "side")
		return func(ctx context.Context) {
			defer func() { mu.Lock(); returned++; mu.Unlock() }()
			select {
			case <-time.After(2 * time.Second):
			case <-ctx.Done():
				mu.Lock()
				cut++
				mu.Unlock()
			}
		}
	}
	t0 := time.Now()
	st, err := Scan(context.Background(), o, f.fetch, func(n int, _ []byte) bool {
		mu.Lock()
		defer mu.Unlock()
		if n%1000 == 1 {
			order = append(order, "chunk")
		}
		return n == 2500 // stops while side jobs run
	})
	mu.Lock()
	defer mu.Unlock()
	if err != nil || !st.Stopped || st.Side != started || returned != started || cut != started || time.Since(t0) > time.Second {
		t.Fatalf("err %v, stats %+v, side jobs started %d, returned %d, cut %d, took %s", err, st, started, returned, cut, time.Since(t0))
	}
	if len(order) == 0 || order[0] != "side" {
		t.Fatalf("order %v", order)
	}
}

// TestScanHitEndsProbing: once the scan itself reads a line of the post, no more probes are
// sent: they would only look elsewhere and hold connections the post's area needs.
func TestScanHitEndsProbing(t *testing.T) {
	inPost := func(n int) bool { return n >= 100_200 && n < 100_300 }
	num := func(v []byte) int {
		var n int
		fmt.Sscanf(string(v), "subject %d", &n)
		return n
	}
	var probes []int
	for p := 300_000; p < 2_000_000; p += 10_000 {
		probes = append(probes, p)
	}
	for _, hitStops := range []bool{false, true} {
		f := &fake{delay: func(int, int) time.Duration { return 2 * time.Millisecond }}
		o := quick(ScanOptions{First: 1, Last: 2_000_000, Center: 100_000, Workers: 4, KeepProbing: 2, ProbeCoarse: 4,
			Probe: func(v []byte) bool { return inPost(num(v)) }, Probes: probes})
		if hitStops {
			o.IsHit = func(n int) bool { return inPost(n) }
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		// the search goes on for a while after the hit (a post without a file count): it
		// ends once the scan has read up to article 400,000
		st, _ := Scan(ctx, o, f.fetch, func(n int, _ []byte) bool { return n > 400_000 && n < 400_010 })
		cancel()
		t.Logf("hit stops probing %v: probes %d", hitStops, st.Probes)
		if hitStops && st.Probes > 12 || !hitStops && st.Probes < 50 {
			t.Fatalf("%d probes sent after the scan found the post", st.Probes)
		}
	}
}

// TestScanRevivesLostRangeInPost: a range inside the post that keeps failing (10 times: past
// its retries and those of its piece) is read again while the post needs it, so the post
// gets complete; without Needed it stays lost.
func TestScanRevivesLostRangeInPost(t *testing.T) {
	inPost := func(n int) bool { return n >= 100_000 && n < 101_000 }
	bad := func(first, last int) bool { return first <= 100_600 && last >= 100_500 }
	for _, needed := range []bool{false, true} {
		var badCalls atomic.Int64
		f := &fake{failAt: func(first, last, _ int) bool { return bad(first, last) && badCalls.Add(1) <= 10 }}
		o := quick(ScanOptions{First: 1, Last: 200_000, Center: 100_000, Workers: 4, Chunk: 2500})
		o.IsHit = inPost
		var hitSeen atomic.Bool
		if needed {
			o.Needed = func(first, last int) bool { return hitSeen.Load() && last >= 99_000 && first <= 102_000 }
		}
		var got atomic.Int64
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		st, _ := Scan(ctx, o, f.fetch, func(n int, _ []byte) bool {
			if inPost(n) {
				hitSeen.Store(true)
				return got.Add(1) == 1000 // the post complete: the search ends
			}
			return false
		})
		cancel()
		t.Logf("needed %v: post lines %d, revived %d, failed %d, stopped %v", needed, got.Load(), st.Revived, st.ChunksFailed, st.Stopped)
		if needed != (got.Load() == 1000) || needed && (!st.Stopped || st.Revived == 0) {
			t.Fatalf("needed %v: post lines %d of 1000, stats %+v", needed, got.Load(), st)
		}
	}
}

// TestScanHedgesInPostArea: the chunk holding the post answers nothing for 3 s on its
// first copy; inside the post's area it is copied after IdleHedge, not HedgeAfter.
func TestScanHedgesInPostArea(t *testing.T) {
	inPost := func(n int) bool { return n >= 100_100 && n < 100_400 }
	for _, area := range []bool{false, true} {
		f := &fake{hangAt: func(first, last, call int) int {
			if call == 1 && first <= 100_350 && last >= 100_350 {
				return 100_349 // the rest of the post comes only on a copy
			}
			return -1
		}, delay: func(int, int) time.Duration { return 5 * time.Millisecond }}
		// (4,000 chunks at 5 ms on 4 workers: the scan is far from its end for 5 s)
		o := ScanOptions{First: 1, Last: 10_000_000, Center: 100_000, Workers: 4, Chunk: 2500,
			HedgeAfter: 3 * time.Second, IdleHedge: 200 * time.Millisecond}
		o.IsHit = inPost
		var lo, hi atomic.Int64
		if area {
			o.Area = func() (int, int, bool) { return int(lo.Load()), int(hi.Load()), lo.Load() > 0 }
		}
		var got atomic.Int64
		t0 := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, _ = Scan(ctx, o, f.fetch, func(n int, _ []byte) bool {
			if !inPost(n) {
				return false
			}
			if lo.Load() == 0 || int64(n) < lo.Load() {
				lo.Store(int64(n))
			}
			hi.Store(max(hi.Load(), int64(n)))
			return got.Add(1) == 300
		})
		cancel()
		took := time.Since(t0)
		t.Logf("area %v: post complete %v after %s", area, got.Load() == 300, took.Round(10*time.Millisecond))
		if area && (got.Load() != 300 || took > 2*time.Second) || !area && took < 2500*time.Millisecond {
			t.Fatalf("area %v: post lines %d after %s", area, got.Load(), took)
		}
	}
}

// TestScanChurn: under random faults, copies hang, fail, break off, run slowly and are cut
// and replaced all the time, and every article still comes exactly once. A copy that is
// cut must not count articles it did not deliver (one scanner lost whole segments so).
// Ranges are not given up here (no dead range: a range's third copy goes well): an
// article not delivered would be lost silently.
func TestScanChurn(t *testing.T) {
	for seed := 1; seed <= 16; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			var req, budget atomic.Int64
			budget.Store(80)
			// fault: whether this request misbehaves in a given way (a fixed pseudo-random
			// choice per request and salt), and where in its range
			type pick struct {
				on bool
				at int
			}
			var picks sync.Map // "first-last-call" -> map[salt]pick
			fault := func(first, last, call, salt, per1000 int) pick {
				if call >= 3 {
					return pick{} // the third copy of a range goes well: MaxCopies 3 is never all stuck
				}
				key := fmt.Sprint(first, "-", last, "-", call)
				v, ok := picks.Load(key)
				if !ok {
					n := req.Add(1)
					m := map[int]pick{}
					for s := 1; s <= 4; s++ {
						h := uint64(seed)*0x9E3779B97F4A7C15 ^ uint64(n)*0xBF58476D1CE4E5B9 ^ uint64(s)*0x94D049BB133111EB
						h ^= h >> 31
						h *= 0xD6E8FEB86659FD93
						h ^= h >> 29
						m[s] = pick{at: first + int(h>>10)%(last-first+1), on: int(h%1000) < []int{0, 70, 110, 110, 150}[s]}
					}
					// at most one fault per request, and only while the budget lasts
					for s := 1; s <= 4; s++ {
						if m[s].on {
							if budget.Add(-1) < 0 {
								m[s] = pick{}
							}
							for o := s + 1; o <= 4; o++ {
								m[o] = pick{}
							}
							break
						}
					}
					v, _ = picks.LoadOrStore(key, m)
				}
				return v.(map[int]pick)[salt]
			}
			f := &fake{
				missing: func(n int) bool { return n%113 == 0 || (seed%3 == 0 && n >= 7000 && n < 7400) },
				failAt:  func(first, last, call int) bool { return fault(first, last, call, 1, 0).on },
				hangAt: func(first, last, call int) int {
					if p := fault(first, last, call, 2, 0); p.on {
						return p.at
					}
					return -1
				},
				errAfter: func(first, last, call int) int {
					if p := fault(first, last, call, 3, 0); p.on {
						return p.at
					}
					return -1
				},
				slow: func(first, last, call int) time.Duration {
					if fault(first, last, call, 4, 0).on {
						return 200 * time.Microsecond
					}
					return 0
				},
			}
			o := quick(ScanOptions{First: 1, Last: 30_000, Chunk: 500, Workers: 8, Center: 1 + seed*1800,
				DeadAfter: time.Minute, Retries: 20, MaxCopies: 3})
			st := run(t, o, f)
			t.Logf("requests %d, faults %d, copies %d, hedges %d, split %d", f.requests.Load(), 80-max(0, budget.Load()), st.Copies, st.Hedges, st.Split)
		})
	}
}
