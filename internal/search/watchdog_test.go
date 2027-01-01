package search

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// A scan whose requests get nothing and never end reports its state and ends.
func TestScanWatchdogEndsAStuckScan(t *testing.T) {
	var mu sync.Mutex
	var report string
	stuck := func(ctx context.Context, first, last int, line func(int, []byte)) error {
		<-ctx.Done() // no stall timeout of its own: the scan must notice
		return ctx.Err()
	}
	opts := ScanOptions{First: 1, Last: 10000, Chunk: 1000, Workers: 4, DeadAfter: -1, Outage: -1,
		Watchdog: 300 * time.Millisecond, OnStall: func(r string) { mu.Lock(); report = r; mu.Unlock() }}
	done := make(chan error, 1)
	go func() {
		_, err := Scan(context.Background(), opts, stuck, func(int, []byte) bool { return false })
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrScanStalled) {
			t.Fatalf("err %v, want ErrScanStalled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the scan did not end")
	}
	mu.Lock()
	defer mu.Unlock()
	for _, want := range []string{"scan stalled", "4 requests or jobs out", "goroutines:", "open: ["} {
		if !strings.Contains(report, want) {
			t.Errorf("report lacks %q:\n%.600s", want, report)
		}
	}
}

// A scan that keeps getting data is left alone, however long it takes.
func TestScanWatchdogLeavesASlowScan(t *testing.T) {
	slow := func(ctx context.Context, first, last int, line func(int, []byte)) error {
		for n := first; n <= last; n++ {
			if n%50 == 0 {
				select {
				case <-time.After(10 * time.Millisecond):
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			line(n, []byte("x"))
		}
		return nil
	}
	fired := false
	opts := ScanOptions{First: 1, Last: 4000, Chunk: 1000, Workers: 2,
		Watchdog: 100 * time.Millisecond, OnStall: func(string) { fired = true }}
	st, err := Scan(context.Background(), opts, slow, func(int, []byte) bool { return false })
	if err != nil || fired || st.Lines != 4000 {
		t.Fatalf("err %v, fired %v, lines %d", err, fired, st.Lines)
	}
}
