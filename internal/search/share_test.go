package search

import (
	"context"
	"testing"
	"time"
)

// grab takes as many connections as the lane gets.
func grab(l *ShareLane, pending bool, sample int) int {
	n := 0
	for l.acquire(pending, sample) {
		n++
		if sample > 0 {
			sample--
		}
	}
	return n
}

func TestConnShare(t *testing.T) {
	old := time.Now().Add(-time.Minute)
	t.Run("the first scan comes first", func(t *testing.T) {
		s := NewConnShare(40)
		a, b := s.Lane(), s.Lane()
		if n := grab(b, true, 50); n != 0 {
			t.Errorf("the second got %d connections, want none", n)
		}
		if n := grab(a, true, 50); n != 40 {
			t.Errorf("the first got %d connections, want all", n)
		}
	})
	t.Run("what the first has no work for goes on", func(t *testing.T) {
		s := NewConnShare(40)
		a, b := s.Lane(), s.Lane()
		grab(b, true, 0)
		if n := grab(a, false, 0); n != 20 {
			t.Errorf("copies at the end of the first: %d, want half", n)
		}
		if n := grab(b, true, 0); n != 15 {
			t.Errorf("the second got %d, want the rest but an eighth", n)
		}
	})
	t.Run("samples next to a long scan", func(t *testing.T) {
		s := NewConnShare(40)
		a, b := s.Lane(), s.Lane()
		a.started = old
		grab(a, true, 0)
		grab(b, true, 50) // asks: all taken
		a.busy -= 30
		if n := grab(a, true, 0); n != 10 {
			t.Errorf("the first took %d more, want 10: half is for the samples", n)
		}
		if n := grab(b, true, 50); n != 15 {
			t.Errorf("the second got %d for its samples, want 15", n)
		}
		b.busy = 0
		if n := grab(b, true, 0); n != 0 {
			t.Errorf("the second got %d after its samples, want none", n)
		}
	})
	t.Run("the post's group comes first", func(t *testing.T) {
		s := NewConnShare(40)
		a, b := s.Lane(), s.Lane()
		a.started = old
		b.setHit()
		if n := grab(a, true, 50); n != 0 {
			t.Errorf("the group without the post got %d, want none", n)
		}
		if n := grab(b, true, 0); n != 40 {
			t.Errorf("the post's group got %d, want all", n)
		}
	})
	t.Run("when to start another", func(t *testing.T) {
		s := NewConnShare(40)
		a := s.Lane()
		grab(a, true, 5)
		if s.Spare() {
			t.Error("another scan right at the start")
		}
		s.lastStart = old
		if s.Spare() {
			t.Error("another scan although the first has work and is young")
		}
		a.started = old
		if !s.Spare() {
			t.Error("no other scan next to a long one")
		}
		a.setHit()
		if s.Spare() {
			t.Error("another scan although the post was found")
		}
		grab(a, false, 0)
		if s.Spare() {
			t.Error("another scan although the post's group is still being read")
		}
		a.End()
		if a.busy = 0; !s.Spare() || a.Hit() {
			t.Error("an ended scan still counts")
		}
	})
}

// TestScansShareConnections: a group with a range the server does not answer must not hold
// up the one that has the post; every connection is given back at the end.
func TestScansShareConnections(t *testing.T) {
	share := NewConnShare(8)
	la, lb := share.Lane(), share.Lane()
	hung := func(ctx context.Context, first, last int, line func(int, []byte)) error {
		if first <= 10_001 && last >= 10_001 {
			<-ctx.Done() // one range the server never answers
			return ctx.Err()
		}
		for n := first; n <= last; n++ {
			line(n, []byte("y"))
		}
		return nil
	}
	good := func(ctx context.Context, first, last int, line func(int, []byte)) error {
		for n := first; n <= last; n++ {
			line(n, []byte("x"))
		}
		return nil
	}
	actx, stopA := context.WithCancel(context.Background())
	defer stopA()
	doneA := make(chan struct{})
	go func() {
		defer close(doneA)
		Scan(actx, ScanOptions{First: 1, Last: 40_000, Chunk: 1000, Workers: 8, Lane: la}, hung, func(int, []byte) bool { return false })
		la.End()
	}()
	time.Sleep(50 * time.Millisecond) // (the first group starts first and takes every connection)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	t0 := time.Now()
	st, err := Scan(ctx, ScanOptions{First: 1, Last: 40_000, Center: 20_000, Chunk: 1000, Workers: 8, Lane: lb}, good,
		func(n int, _ []byte) bool { return n == 20_500 })
	lb.End()
	if err != nil || !st.Stopped {
		t.Fatalf("the post's group: %v, %+v", err, st)
	}
	if d := time.Since(t0); d > 3*time.Second {
		t.Errorf("found after %s, want right away", d)
	}
	stopA()
	select {
	case <-doneA:
	case <-time.After(3 * time.Second):
		t.Fatal("the hung scan goes on")
	}
	share.mu.Lock()
	busy := la.busy + lb.busy
	share.mu.Unlock()
	if busy != 0 {
		t.Fatalf("%d connections never given back", busy)
	}
}

// TestScansShareProbeHit: a probe that hits the post puts its group first. Before, a probe
// hit ended the group's samples without marking it, and it waited for the group before it
// to read its whole window (2027-01-02, live: two groups lost their post to the watchdog).
func TestScansShareProbeHit(t *testing.T) {
	defer func(d time.Duration) { shareSampleAfter = d }(shareSampleAfter)
	shareSampleAfter = 20 * time.Millisecond
	share := NewConnShare(8)
	la, lb := share.Lane(), share.Lane()
	slow := func(ctx context.Context, first, last int, line func(int, []byte)) error {
		select { // a big group without the post
		case <-time.After(20 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
		for n := first; n <= last; n++ {
			line(n, []byte("x"))
		}
		return nil
	}
	post := func(ctx context.Context, first, last int, line func(int, []byte)) error {
		for n := first; n <= last; n++ {
			v := "x"
			if n >= 300_000 && n < 300_200 {
				v = "post"
			}
			line(n, []byte(v))
		}
		return nil
	}
	actx, stopA := context.WithCancel(context.Background())
	defer stopA()
	doneA := make(chan struct{})
	go func() {
		defer close(doneA)
		Scan(actx, ScanOptions{First: 1, Last: 5_000_000, Chunk: 1000, Workers: 8, Lane: la}, slow, func(int, []byte) bool { return false })
		la.End()
	}()
	time.Sleep(50 * time.Millisecond)
	probes, coarse := ProbeGrid(100_000, 1, 1_000_000, 50_000, 5_000, 1000)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	t0 := time.Now()
	st, err := Scan(ctx, ScanOptions{First: 1, Last: 1_000_000, Center: 100_000, Chunk: 1000, Workers: 8, Lane: lb,
		Probes: probes, ProbeCoarse: coarse, Probe: func(v []byte) bool { return string(v) == "post" }, Watchdog: 2 * time.Second},
		post, func(n int, v []byte) bool { return n == 300_150 })
	lb.End()
	if err != nil || !st.Stopped || st.ProbeHit == 0 {
		t.Fatalf("the post's group: %v, probe hit %d, stopped %v", err, st.ProbeHit, st.Stopped)
	}
	if d := time.Since(t0); d > 2*time.Second {
		t.Errorf("found after %s, want soon after the probe hit (%s)", d, st.ProbeHitAfter)
	}
	stopA()
	<-doneA
}
