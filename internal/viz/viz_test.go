package viz

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/match"
	"github.com/baunauhau/nzblnk-turbo/internal/search"
)

func TestAddSpan(t *testing.T) {
	var l []Span
	for _, s := range []Span{{10, 20}, {40, 50}, {22, 25}, {60, 70}, {26, 39}, {5, 5}} {
		l = addSpan(l, s, 1)
	}
	want := []Span{{5, 5}, {10, 20}, {22, 50}, {60, 70}}
	if len(l) != len(want) {
		t.Fatalf("%v", l)
	}
	for i := range want {
		if l[i] != want[i] {
			t.Fatalf("%v", l)
		}
	}
	if l = addSpan(l, Span{6, 59}, 1); len(l) != 1 || l[0] != (Span{5, 70}) {
		t.Fatalf("%v", l)
	}
}

// TestLiveRender: a made-up search through the watcher; no line is wider than the board,
// the near probes and the bounds are shown, the post stays after a group without it.
func TestLiveRender(t *testing.T) {
	var screen syncBuf
	l := NewLive(nil, &screen, false, "test")
	defer l.Close()
	l.Sources([]string{"NZBIndex", "Direct search"})
	l.SourceStart("NZBIndex")
	l.SourceDone("NZBIndex", "13/14 files", true)
	l.SourceStart("Direct search")
	w := l.Watcher()
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	at := func(n int) time.Time { return base.Add(time.Duration(n) * time.Second) }
	targets := []time.Time{at(400_000), at(500_000), at(450_000)}
	w.DatesStart("alt.binaries.test", 1, 1_000_000, targets, nil)
	for _, n := range []int{1, 1_000_000, 250_000, 390_000, 520_000, 700_000} {
		w.DateProbe("alt.binaries.test", n)
		w.DateAnswer("alt.binaries.test", n, at(n))
	}
	w.DateProbe("alt.binaries.test", 450_000)
	out := strings.Join(l.Board.Render(80, Style{}), "\n")
	for _, want := range []string{"1 dating", "7 date probes", "(-0d 16h 40m)", "(+0d 19h 26m)", "*", "±"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q:\n%s", want, out)
		}
	}
	w.DateAnswer("alt.binaries.test", 450_000, at(450_000))
	w.DatesDone("alt.binaries.test", []search.Bracket{{Low: search.DatePoint{Article: 390_000}}, {High: search.DatePoint{Article: 520_000}}}, nil)
	w.ScanStart("alt.binaries.test", 390_000, 520_000, 450_000, [2]int{})
	w.ScanSample("alt.binaries.test", 400_000, 400_099, 0)
	w.ScanSample("alt.binaries.test", 470_000, 470_099, 470_050)
	w.ScanRead("alt.binaries.test", 440_000, 480_000)
	w.ScanHit("alt.binaries.test", 470_060)
	w.ScanPost("alt.binaries.test", []match.FileProgress{{Number: 1, Segments: 4, Total: 4}, {Number: 2, Segments: 1, Total: 4}}, 3)
	w.ScanStart("alt.binaries.test2", 1, 100, 50, [2]int{})
	w.ScanPost("alt.binaries.test2", nil, 0)
	lines := l.Board.Render(80, Style{Color: true})
	out = strings.Join(l.Board.Render(80, Style{}), "\n")
	for _, l := range lines {
		if visible(l) > 80 {
			t.Errorf("%d columns: %q", visible(l), l)
		}
	}
	for _, want := range []string{"a.b.test ", "3 scanning", "40 k of 130 k articles", "♦", "█", "√ NZBIndex", "a.b.test2", "2 probing"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q:\n%s", want, out)
		}
	}
	// the scan of the first group, its sample hit and its read part
	w.ScanStart("alt.binaries.test", 390_000, 520_000, 450_000, [2]int{})
	w.ScanSample("alt.binaries.test", 470_000, 470_099, 470_050)
	w.ScanRead("alt.binaries.test", 440_000, 480_000)
	out = strings.Join(l.Board.Render(80, Style{}), "\n")
	w.ScanPost("alt.binaries.test", []match.FileProgress{{Number: 1, Segments: 4, Total: 4}, {Number: 2, Segments: 1, Total: 4}}, 3)
	w.ScanDone("alt.binaries.test2", nil)
	w.ScanDone("alt.binaries.test", nil)
	w.LoadQueued("alt.binaries.test", 470_000, 470_100)
	w.LoadRead("alt.binaries.test", 470_000, 470_100)
	out = strings.Join(l.Board.Render(80, Style{}), "\n")
	for _, want := range []string{"√ NZB ready", "1/3 files", "· not in this group", "4 reading 0"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q:\n%s", want, out)
		}
	}
	if c := l.Board.RenderCompact(80, Style{}); len(c) >= len(strings.Split(out, "\n")) {
		t.Errorf("compact %d lines, full %d", len(c), len(strings.Split(out, "\n")))
	}
}

type syncBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
