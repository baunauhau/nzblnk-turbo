package app

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/targets"
)

// fakeDownloader keeps a state; Pause and Resume change it as the real programs do.
type fakeDownloader struct {
	mu    sync.Mutex
	st    targets.DownloaderState
	calls []string
	// byHand: the user paused by hand; a renewal that raced with it does not make it timed
	// (in the real programs a window of milliseconds, once in two minutes)
	byHand bool
}

func (f *fakeDownloader) Name() string { return "Fake" }
func (f *fakeDownloader) State(ctx context.Context, host string) (targets.DownloaderState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if host != "news.example.com" {
		return targets.DownloaderState{}, nil
	}
	return f.st, nil
}
func (f *fakeDownloader) do(call string, change func(*targets.DownloaderState)) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
	if change != nil {
		change(&f.st)
	}
	return nil
}
func (f *fakeDownloader) Pause(ctx context.Context, d time.Duration) error {
	return f.do("pause", func(s *targets.DownloaderState) {
		s.Paused, s.Timed, s.Downloading = true, !f.byHand, false
	})
}
func (f *fakeDownloader) Disconnect(ctx context.Context) error {
	return f.do("disconnect", func(s *targets.DownloaderState) { s.Open = 0 })
}
func (f *fakeDownloader) Resume(ctx context.Context) error {
	return f.do("resume", func(s *targets.DownloaderState) { s.Paused, s.Timed, s.Downloading = false, false, true })
}
func (f *fakeDownloader) set(change func(*targets.DownloaderState)) {
	f.mu.Lock()
	change(&f.st)
	f.mu.Unlock()
}
func (f *fakeDownloader) got() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, ",")
}

func TestDownloaderGate(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.DiscardHandler)
	loading := targets.DownloaderState{Downloading: true, Conns: 45, Open: 45}
	for _, c := range []struct {
		name    string
		st      targets.DownloaderState
		pause   bool
		host    string
		during  func(*fakeDownloader)
		want    string
		freed   bool
		noted   bool
		busyGot int
	}{
		{name: "paused and resumed", st: loading, pause: true, host: "news.example.com",
			want: "pause,disconnect,resume", freed: true, noted: true},
		{name: "paused by hand meanwhile", st: loading, pause: true, host: "news.example.com",
			during: func(f *fakeDownloader) { f.set(func(s *targets.DownloaderState) { s.Timed = false }) },
			want:   "pause,disconnect", freed: true, noted: true},
		{name: "resumed by hand meanwhile", st: loading, pause: true, host: "news.example.com",
			during: func(f *fakeDownloader) { f.Resume(ctx) },
			want:   "pause,disconnect,resume", freed: true, noted: true},
		{name: "another provider", st: loading, pause: true, host: "news.other.net"},
		{name: "idle, connections open", st: targets.DownloaderState{Open: 10, Conns: 45}, pause: true,
			host: "news.example.com", want: "disconnect", freed: true},
		{name: "idle, nothing open", st: targets.DownloaderState{Conns: 45}, pause: true, host: "news.example.com"},
		{name: "paused by hand before", st: targets.DownloaderState{Paused: true, Conns: 45, Open: 3}, pause: true,
			host: "news.example.com", want: "disconnect", freed: true},
		{name: "not to pause: shares", st: loading, host: "news.example.com", busyGot: 45},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeDownloader{st: c.st}
			g := newDownloaderGate(f, c.pause, log)
			freed, noted := false, false
			if n := g.Busy(ctx, c.host); n != c.busyGot {
				t.Fatalf("busy %d", n)
			}
			leave := g.Enter(ctx, c.host, func() { freed = true }, func(string) { noted = true })
			if c.during != nil {
				c.during(f)
			}
			leave()
			leave() // once only
			if f.got() != c.want || freed != c.freed || noted != c.noted {
				t.Fatalf("calls %q freed %v noted %v", f.got(), freed, noted)
			}
		})
	}
	var none *downloaderGate
	none.Enter(ctx, "news.example.com", nil, nil)()
	if none.Busy(ctx, "news.example.com") != 0 {
		t.Fatal("nil gate busy")
	}
}

// TestDownloaderGateRenew: a long search keeps moving the resume time, until the pause
// is changed by hand.
func TestDownloaderGateRenew(t *testing.T) {
	f := &fakeDownloader{st: targets.DownloaderState{Downloading: true, Conns: 45}}
	g := newDownloaderGate(f, true, slog.New(slog.DiscardHandler))
	g.Renew = 30 * time.Millisecond
	leave := g.Enter(context.Background(), "news.example.com", nil, nil)
	time.Sleep(150 * time.Millisecond)
	if n := strings.Count(f.got(), "pause"); n < 3 {
		t.Fatalf("renewed %d times: %s", n-1, f.got())
	}
	f.set(func(s *targets.DownloaderState) { s.Timed = false; f.byHand = true }) // paused by hand now
	time.Sleep(60 * time.Millisecond)
	n := strings.Count(f.got(), "pause")
	time.Sleep(100 * time.Millisecond)
	leave()
	if m := strings.Count(f.got(), "pause"); m != n || strings.Contains(f.got(), "resume") {
		t.Fatalf("pause by hand overridden: %s", f.got())
	}
}
