package app

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/targets"
)

// downloaderGate keeps a direct search and the downloader (SABnzbd, NZBGet) from fighting
// over the connections of one provider's plan.
type downloaderGate struct {
	D     targets.Downloader
	Pause bool // pause its downloads while a search reads (pause_downloader)
	Log   *slog.Logger
	// Hold: the downloader resumes by itself after this (if this program ends before it
	// resumes it); Renew: while the search runs, that time is moved this often.
	Hold, Renew time.Duration
}

func newDownloaderGate(d targets.Downloader, pause bool, log *slog.Logger) *downloaderGate {
	return &downloaderGate{D: d, Pause: pause, Log: log, Hold: 5 * time.Minute, Renew: 2 * time.Minute}
}

func (g *downloaderGate) state(ctx context.Context, host string) (targets.DownloaderState, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	st, err := g.D.State(ctx, host)
	if err != nil {
		g.Log.Warn("downloader: state not read", "downloader", g.D.Name(), "err", err)
	} else {
		g.Log.Debug("downloader: state", "downloader", g.D.Name(), "host", host, "downloading", st.Downloading,
			"paused", st.Paused, "timed", st.Timed, "conns", st.Conns, "open", st.Open)
	}
	return st, err
}

// Busy: the connections the downloader uses at host's provider while it downloads, which
// a search that does not pause it leaves free (0 when it pauses it, or nothing loads).
func (g *downloaderGate) Busy(ctx context.Context, host string) int {
	if g == nil || g.Pause {
		return 0
	}
	st, err := g.state(ctx, host)
	if err != nil || !st.Downloading {
		return 0
	}
	return st.Conns
}

// Others: the connections the downloader holds at host's provider now (for the index's
// reads, which never pause it): all of its connections while it downloads, else the ones
// it keeps open.
func (g *downloaderGate) Others(ctx context.Context, host string) int {
	st, err := g.state(ctx, host)
	switch {
	case err != nil:
		return 0
	case st.Downloading:
		return st.Conns
	default:
		return max(0, st.Open)
	}
}

// Enter is called when a direct search starts reading host. If the downloader downloads
// from the same provider it is paused (when Pause), and its connections are closed; freed
// is called then (the pool retries refused connections soon). leave resumes it, but only
// a pause of ours: one by hand, or of another program, stays.
func (g *downloaderGate) Enter(ctx context.Context, host string, freed func(), note func(string)) (leave func()) {
	none := func() {}
	if g == nil {
		return none
	}
	st, err := g.state(ctx, host)
	if err != nil || (st.Conns == 0 && st.Open <= 0) {
		return none // another provider, or not known
	}
	disconnect := func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := g.D.Disconnect(c); err != nil {
			g.Log.Warn("downloader: disconnect", "downloader", g.D.Name(), "err", err)
		}
		if freed != nil {
			freed()
		}
	}
	if !st.Downloading || !g.Pause {
		// idle or paused: connections it keeps open still count on the server
		if st.Open > 0 && !st.Downloading {
			g.Log.Info("downloader: closing its idle connections", "downloader", g.D.Name(), "open", st.Open)
			disconnect()
		}
		return none
	}
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	err = g.D.Pause(c, g.Hold)
	cancel()
	if err != nil {
		g.Log.Warn("downloader: not paused", "downloader", g.D.Name(), "err", err)
		return none
	}
	g.Log.Info("downloader: paused for the search", "downloader", g.D.Name(), "its connections", st.Conns,
		"resumes by itself after", g.Hold)
	if note != nil {
		note(g.D.Name() + ": downloads paused while the direct search reads (resumed afterwards)")
	}
	disconnect()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { // keep the resume time ahead while the search runs
		defer wg.Done()
		t := time.NewTicker(g.Renew)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				// paused or resumed by hand meanwhile (the resume time is gone): left alone
				if now, err := g.state(context.Background(), host); err == nil && (!now.Paused || !now.Timed) {
					g.Log.Info("downloader: changed by hand during the search, left alone", "downloader", g.D.Name())
					return
				}
				c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				if err := g.D.Pause(c, g.Hold); err != nil {
					g.Log.Warn("downloader: pause not renewed", "downloader", g.D.Name(), "err", err)
				}
				cancel()
			case <-stop:
				return
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(stop)
			wg.Wait()
			// a cancelled search resumes it too: a context of its own
			c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			now, err := g.state(c, host)
			switch {
			case err != nil:
				g.Log.Warn("downloader: left paused, it resumes by itself", "downloader", g.D.Name(), "after", g.Hold)
			case !now.Paused:
				g.Log.Info("downloader: was resumed already", "downloader", g.D.Name())
			case !now.Timed:
				g.Log.Info("downloader: paused by hand meanwhile, left paused", "downloader", g.D.Name())
			default:
				if err := g.D.Resume(c); err != nil {
					g.Log.Warn("downloader: not resumed, it resumes by itself", "downloader", g.D.Name(), "err", err)
				} else {
					g.Log.Info("downloader: resumed", "downloader", g.D.Name())
				}
			}
		})
	}
}

// cachedOthers answers Others from a value read again every so often, in the background.
func cachedOthers(ctx context.Context, g *downloaderGate, host string, every time.Duration) func() int {
	var n atomic.Int32
	n.Store(int32(g.Others(ctx, host)))
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				n.Store(int32(g.Others(ctx, host)))
			case <-ctx.Done():
				return
			}
		}
	}()
	return func() int { return int(n.Load()) }
}
