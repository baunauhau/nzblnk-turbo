package pool

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/testkit"
)

func groups() []testkit.Group {
	return []testkit.Group{{Name: "alt.binaries.a", First: 1, Last: 50000}, {Name: "alt.binaries.b", First: 1, Last: 50000}}
}

func newPool(t *testing.T, serverMax, poolMax int, f testkit.Faults, tune func(*Config)) (*Pool, *testkit.Server) {
	s := testkit.Start(t, testkit.Options{User: "u", Pass: "p", MaxConns: serverMax, Groups: groups(), Faults: f})
	cfg := Config{NNTP: nntp.Config{Addr: s.Addr(), User: "u", Pass: "p", Compress: true}, MaxConns: poolMax}
	if tune != nil {
		tune(&cfg)
	}
	p := New(cfg)
	t.Cleanup(p.Close)
	return p, s
}

func get(t *testing.T, p *Pool, group string) *nntp.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := p.Get(ctx, group)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestReuseAndGroups(t *testing.T) {
	p, s := newPool(t, 0, 4, testkit.Faults{}, nil)
	a := get(t, p, "alt.binaries.a")
	b := get(t, p, "alt.binaries.b")
	p.Put(a)
	p.Put(b)
	// the idle connection already in the group is preferred: no GROUP needed
	c := get(t, p, "alt.binaries.a")
	if c != a || s.Count("GROUP") != 2 {
		t.Fatalf("reuse: same=%v, GROUP %d times", c == a, s.Count("GROUP"))
	}
	if err := c.Headers(context.Background(), 1, 100, func(int, []byte) error { return nil }); err != nil {
		t.Fatal(err)
	}
	p.Put(c)
	d := get(t, p, "alt.binaries.b")
	p.Put(d)
	if st := p.Stats(); st.Dials != 2 || st.Open != 2 || st.Idle != 2 {
		t.Fatalf("stats %+v", st)
	}
}

func TestLimitWaits(t *testing.T) {
	p, _ := newPool(t, 0, 2, testkit.Faults{}, nil)
	a := get(t, p, "alt.binaries.a")
	get(t, p, "alt.binaries.a")
	got := make(chan *nntp.Conn)
	go func() { c, _ := p.Get(context.Background(), "alt.binaries.a"); got <- c }()
	select {
	case <-got:
		t.Fatal("third connection over the limit")
	case <-time.After(150 * time.Millisecond):
	}
	p.Put(a)
	select {
	case c := <-got:
		if c != a {
			t.Fatal("not the returned connection")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiting Get not woken by Put")
	}
	// a cancelled wait returns the context error
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := p.Get(ctx, "alt.binaries.a"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancelled wait: %v", err)
	}
}

// TestRefused: another program uses part of the plan's connections; the pool lowers its
// limit to what the server accepts and keeps working, then raises it again.
func TestRefused(t *testing.T) {
	p, _ := newPool(t, 2, 4, testkit.Faults{}, func(c *Config) { c.RefusedWait = 1500 * time.Millisecond })
	var wg sync.WaitGroup
	var mu sync.Mutex
	maxInUse, inUse := 0, 0
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := get(t, p, "alt.binaries.a")
			mu.Lock()
			inUse++
			maxInUse = max(maxInUse, inUse)
			mu.Unlock()
			c.Headers(context.Background(), 1, 2000, func(int, []byte) error { return nil })
			time.Sleep(50 * time.Millisecond)
			mu.Lock()
			inUse--
			mu.Unlock()
			p.Put(c)
		}()
	}
	wg.Wait()
	st := p.Stats()
	if st.Refused == 0 || maxInUse > 2 || st.Limit > 2 || st.Lowest != 2 {
		t.Fatalf("refusal not handled: %+v, max in use %d", st, maxInUse)
	}
	time.Sleep(1600 * time.Millisecond)
	get(t, p, "alt.binaries.a") // raises the limit again
	if st := p.Stats(); st.Limit != 4 {
		t.Fatalf("limit not raised again: %+v", st)
	}
}

// TestRefusedSilently: as TestRefused, the server closing the connection unanswered.
func TestRefusedSilently(t *testing.T) {
	s := testkit.Start(t, testkit.Options{User: "u", Pass: "p", MaxConns: 2, RefuseSilently: true, Groups: groups()})
	p := New(Config{NNTP: nntp.Config{Addr: s.Addr(), User: "u", Pass: "p", Compress: true}, MaxConns: 4, RefusedWait: 1500 * time.Millisecond})
	t.Cleanup(p.Close)
	var wg sync.WaitGroup
	var mu sync.Mutex
	maxInUse, inUse := 0, 0
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := get(t, p, "alt.binaries.a")
			mu.Lock()
			inUse++
			maxInUse = max(maxInUse, inUse)
			mu.Unlock()
			c.Headers(context.Background(), 1, 2000, func(int, []byte) error { return nil })
			time.Sleep(50 * time.Millisecond)
			mu.Lock()
			inUse--
			mu.Unlock()
			p.Put(c)
		}()
	}
	wg.Wait()
	st := p.Stats()
	if st.Refused == 0 || maxInUse > 2 || st.Limit > 2 || st.Lowest != 2 {
		t.Fatalf("refusal not handled: %+v, max in use %d", st, maxInUse)
	}
	time.Sleep(1600 * time.Millisecond)
	get(t, p, "alt.binaries.a") // raises the limit again
	if st := p.Stats(); st.Limit != 4 {
		t.Fatalf("limit not raised again: %+v", st)
	}
}

func TestDiscardAndPing(t *testing.T) {
	p, s := newPool(t, 0, 2, testkit.Faults{}, func(c *Config) { c.CheckAfter = 50 * time.Millisecond })
	a := get(t, p, "alt.binaries.a")
	a.Abort()
	p.Put(a) // unusable: discarded
	if st := p.Stats(); st.Open != 0 || st.Discarded != 1 {
		t.Fatalf("after discard %+v", st)
	}
	b := get(t, p, "alt.binaries.a")
	p.Put(b)
	time.Sleep(80 * time.Millisecond)
	before := s.Count("DATE")
	get(t, p, "alt.binaries.a")
	if s.Count("DATE") != before+1 || p.Stats().Pings != 1 {
		t.Fatal("long idle connection not checked")
	}
}

// TestAbortGrace: the place of a cut connection stays taken for AbortGrace, as the server
// still counts it for a moment; no new connection is dialled before.
func TestAbortGrace(t *testing.T) {
	p, s := newPool(t, 0, 1, testkit.Faults{}, func(c *Config) { c.AbortGrace = 150 * time.Millisecond })
	p.Discard(get(t, p, "alt.binaries.a"))
	dials := s.Count("AUTHINFO USER") + s.Count("GROUP")
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	if _, err := p.Get(ctx, "alt.binaries.a"); err == nil {
		t.Fatal("place given free before the grace time")
	}
	if n := s.Count("AUTHINFO USER") + s.Count("GROUP"); n != dials {
		t.Fatalf("dialled during the grace time")
	}
	start := time.Now()
	get(t, p, "alt.binaries.a")
	if d := time.Since(start); d > time.Second {
		t.Fatalf("place given free only after %v", d)
	}
}

// A connection the server ended (closed it) frees its place at once: the server no longer
// counts it, unlike one we cut.
func TestEndedFreesAtOnce(t *testing.T) {
	var hang atomic.Bool
	p, _ := newPool(t, 0, 1, testkit.Faults{Hangup: func(cmd string) bool { return cmd == "DATE" && hang.Load() }}, func(c *Config) { c.AbortGrace = time.Minute })
	c := get(t, p, "alt.binaries.a")
	hang.Store(true)
	if _, err := c.Date(); err == nil {
		t.Fatal("no error after the server hung up")
	}
	hang.Store(false)
	if !c.Ended() {
		t.Fatal("not seen as ended by the server")
	}
	p.Discard(c)
	start := time.Now()
	get(t, p, "alt.binaries.a")
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("place given free only after %v", d)
	}
}

// TestSettling: the server still counts cut connections for longer than AbortGrace. A
// refusal then is Settling, not Refused; the pool tries again soon, not after RefusedWait.
func TestSettling(t *testing.T) {
	s := testkit.Start(t, testkit.Options{User: "u", Pass: "p", MaxConns: 2, Groups: groups(), CutLinger: 400 * time.Millisecond})
	p := New(Config{NNTP: nntp.Config{Addr: s.Addr(), User: "u", Pass: "p"}, MaxConns: 2,
		AbortGrace: 50 * time.Millisecond, RefusedWait: time.Minute})
	t.Cleanup(p.Close)
	a, b := get(t, p, "alt.binaries.a"), get(t, p, "alt.binaries.a")
	p.Discard(a)
	p.Discard(b)
	time.Sleep(100 * time.Millisecond) // grace over, the server still counts both
	start := time.Now()
	get(t, p, "alt.binaries.a")
	st := p.Stats()
	if st.Settling == 0 || st.Refused != 0 || st.Lowest != 0 {
		t.Fatalf("refusal after own cuts not counted as settling: %+v", st)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("waited %v: as long as for a real refusal", d)
	}
}

func TestIdleClose(t *testing.T) {
	p, s := newPool(t, 0, 2, testkit.Faults{}, func(c *Config) { c.IdleClose = 50 * time.Millisecond })
	p.Put(get(t, p, "alt.binaries.a"))
	deadline := time.Now().Add(2 * time.Second)
	for p.Stats().Open != 0 || s.Active() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("idle connection not closed: %+v, server %d", p.Stats(), s.Active())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestWatch: a request that stalls is aborted after the silence, not before.
func TestWatch(t *testing.T) {
	stall := testkit.Faults{Stall: func(cmd string, first, last int) (int, bool) { return 100, first == 1000 }, Delay: 0}
	p, _ := newPool(t, 0, 2, stall, nil)
	c := get(t, p, "alt.binaries.a")
	// a healthy request is not aborted (a silence long enough for a busy machine under -race)
	stop := Watch(c, 3*time.Second)
	if err := c.Headers(context.Background(), 1, 999, func(int, []byte) error { return nil }); err != nil {
		t.Fatal(err)
	}
	stop()
	time.Sleep(400 * time.Millisecond)
	if !c.Usable() {
		t.Fatal("watch aborted an idle connection after stop")
	}
	stop = Watch(c, 200*time.Millisecond)
	t0 := time.Now()
	err := c.Headers(context.Background(), 1000, 1999, func(int, []byte) error { return nil })
	stop()
	if !errors.Is(err, nntp.ErrAborted) || time.Since(t0) < 200*time.Millisecond || time.Since(t0) > time.Second {
		t.Fatalf("stall: %v after %s", err, time.Since(t0))
	}
	p.Put(c)
	if st := p.Stats(); st.Discarded != 1 || st.Open != 0 {
		t.Fatalf("aborted connection kept: %+v", st)
	}
}

func TestClose(t *testing.T) {
	p, s := newPool(t, 0, 2, testkit.Faults{}, nil)
	a := get(t, p, "alt.binaries.a")
	p.Put(get(t, p, "alt.binaries.a"))
	p.Close()
	if _, err := p.Get(context.Background(), "alt.binaries.a"); !errors.Is(err, ErrClosed) {
		t.Fatalf("get after close: %v", err)
	}
	p.Put(a)
	deadline := time.Now().Add(2 * time.Second)
	for s.Active() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("%d connections still open", s.Active())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// a connection aborted after it was given back (a late cancel) is not handed out again
func TestAbortedAfterPut(t *testing.T) {
	p, _ := newPool(t, 4, 4, testkit.Faults{}, nil)
	c := get(t, p, "alt.binaries.a")
	p.Put(c)
	c.Abort()
	c2 := get(t, p, "alt.binaries.a")
	if c2 == c || !c2.Usable() {
		t.Fatal("aborted connection handed out")
	}
	if p.Stats().Discarded == 0 {
		t.Fatal("not discarded")
	}
}

// after stop returns, the watch no longer aborts
func TestWatchStopIsFinal(t *testing.T) {
	p, _ := newPool(t, 4, 4, testkit.Faults{}, nil)
	c := get(t, p, "alt.binaries.a")
	for range 200 {
		stop := Watch(c, time.Nanosecond)
		stop()
		ok := c.Usable()
		time.Sleep(10 * time.Microsecond)
		if ok != c.Usable() {
			t.Fatal("aborted after stop returned")
		}
		if !ok {
			return // aborted before stop: allowed
		}
	}
}

// TestFreeing: another program holds all connections and gives them free (a paused
// downloader); after Freeing its refusals are retried soon, and the pool gets all of
// them, not one for RefusedWait.
func TestFreeing(t *testing.T) {
	s := testkit.Start(t, testkit.Options{User: "u", Pass: "p", MaxConns: 2, Groups: groups()})
	cfg := Config{NNTP: nntp.Config{Addr: s.Addr(), User: "u", Pass: "p"}, MaxConns: 2, AbortGrace: 50 * time.Millisecond,
		RefusedWait: time.Minute}
	other := New(cfg)
	a, b := get(t, other, "alt.binaries.a"), get(t, other, "alt.binaries.a")
	p := New(cfg)
	t.Cleanup(p.Close)
	p.Freeing()
	time.AfterFunc(300*time.Millisecond, func() {
		other.Put(a)
		other.Put(b)
		other.Close()
	})
	start := time.Now()
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := get(t, p, "alt.binaries.a")
			time.Sleep(100 * time.Millisecond)
			p.Put(c)
		}()
	}
	wg.Wait()
	if d := time.Since(start); d > 4*time.Second {
		t.Fatalf("both connections only after %v", d)
	}
	if st := p.Stats(); st.Refused != 0 || st.Settling == 0 {
		t.Fatalf("refusals while freeing: %+v", st)
	}
}

// TestSetMax: lowering closes idle connections above the new limit at once and keeps new
// ones from being dialled; raising lets them be dialled again.
func TestSetMax(t *testing.T) {
	p, s := newPool(t, 0, 4, testkit.Faults{}, nil)
	var cs []*nntp.Conn
	for range 4 {
		cs = append(cs, get(t, p, "alt.binaries.a"))
	}
	p.Put(cs[0])
	p.Put(cs[1])
	p.SetMax(1)
	if st := p.Stats(); st.Open != 2 || st.Idle != 0 || st.Limit != 1 {
		t.Fatalf("after lowering %+v", st)
	}
	p.Put(cs[2]) // above the limit: closed
	if st := p.Stats(); st.Open != 1 || st.Idle != 0 {
		t.Fatalf("after a put above the limit %+v", st)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := p.Get(ctx, "alt.binaries.a"); err == nil {
		t.Fatal("a connection above the lowered limit")
	}
	p.SetMax(3)
	a, b := get(t, p, "alt.binaries.a"), get(t, p, "alt.binaries.a")
	if st := p.Stats(); st.Open != 3 || st.Limit != 3 {
		t.Fatalf("after raising %+v", st)
	}
	p.Put(a)
	p.Put(b)
	p.Put(cs[3])
	time.Sleep(50 * time.Millisecond)
	if n := s.Active(); n != 3 {
		t.Fatalf("server has %d connections", n)
	}
}

// TestDropIdle: idle connections are closed with QUIT at once (the server does not count
// them on, unlike cut ones); a later Get dials again.
func TestDropIdle(t *testing.T) {
	s := testkit.Start(t, testkit.Options{User: "u", Pass: "p", Groups: groups(), CutLinger: time.Minute})
	p := New(Config{NNTP: nntp.Config{Addr: s.Addr(), User: "u", Pass: "p", Compress: true}, MaxConns: 3, IdleClose: time.Hour})
	t.Cleanup(p.Close)
	a, b := get(t, p, "alt.binaries.a"), get(t, p, "alt.binaries.a")
	p.Put(a)
	p.Put(b)
	p.DropIdle()
	deadline := time.Now().Add(5 * time.Second)
	for s.Active() != 0 || p.Stats().Open != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("server %d, pool %+v", s.Active(), p.Stats())
		}
		time.Sleep(10 * time.Millisecond)
	}
	p.Put(get(t, p, "alt.binaries.a"))
	if st := p.Stats(); st.Dials != 3 || st.Open != 1 {
		t.Fatalf("%+v", st)
	}
}

// TestMaxAge: a connection older than its age is closed with QUIT when it comes back and
// a new one is dialled in its place; a younger one is kept. The server's limit is never
// exceeded (the old place is given free only after it left).
func TestMaxAge(t *testing.T) {
	p, s := newPool(t, 2, 2, testkit.Faults{}, func(c *Config) { c.MaxAge = 2 * time.Second })
	a := get(t, p, "alt.binaries.a")
	p.Put(a)
	if b := get(t, p, "alt.binaries.a"); b != a {
		t.Fatal("a young connection was not reused")
	} else {
		p.Put(b)
	}
	time.Sleep(2600 * time.Millisecond) // older than 5/4 of MaxAge
	c := get(t, p, "alt.binaries.a")
	p.Put(c) // old: closed now
	d := get(t, p, "alt.binaries.a")
	if d == a {
		t.Fatal("an old connection was handed out again")
	}
	e := get(t, p, "alt.binaries.a") // both places in use: the old one's was given free
	p.Put(d)
	p.Put(e)
	st := p.Stats()
	if st.Renewed != 1 || st.Dials != 3 || st.Refused != 0 || s.Count("QUIT") != 1 {
		t.Fatalf("stats %+v, QUIT %d", st, s.Count("QUIT"))
	}
}

// TestGetCancelledInGroup: a Get whose GROUP gets no answer returns when its ctx ends.
func TestGetCancelledInGroup(t *testing.T) {
	s := testkit.Start(t, testkit.Options{Groups: []testkit.Group{{Name: "a.b.x", First: 1, Last: 10}},
		Faults: testkit.Faults{Silent: func(cmd string) bool { return strings.HasPrefix(cmd, "GROUP") }}})
	p := New(Config{NNTP: nntp.Config{Addr: s.Addr(), CommandTimeout: 20 * time.Second}, MaxConns: 2})
	defer p.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	t0 := time.Now()
	if _, err := p.Get(ctx, "a.b.x"); err == nil || time.Since(t0) > 2*time.Second {
		t.Fatalf("err %v after %s", err, time.Since(t0))
	}
}
