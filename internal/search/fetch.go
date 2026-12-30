package search

import (
	"context"
	"sync"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/pool"
)

// A request cancelled while its answer is still coming in (data within drainQuiet) is read
// to its end in the background, its lines dropped, and its connection given back: a cut
// connection's place stays taken for the pool's AbortGrace (3 s), and a request waiting for
// a place waits that long (measured 2026-12-30: searches ended 3.2 s late, held by chunks
// that got no connection after the date lookup's last probes were cut). A request silent
// for drainQuiet, or not done within drainMax, is cut as before; so is every request of a
// pool where a cut costs nothing (pool.KeepOnCancel: a crawler's lane, whose connections
// must stay within their share).
const (
	drainQuiet = 500 * time.Millisecond
	drainMax   = time.Second
)

// poolDo runs do on a connection of p (in group). do gets a context of its own and emit,
// which runs a callback of the caller's unless the caller has returned (then false).
func poolDo(ctx context.Context, p *pool.Pool, group string, stall time.Duration,
	do func(ctx context.Context, c *nntp.Conn, emit func(func())) error) error {
	c, err := p.Get(ctx, group)
	if err != nil {
		return err
	}
	var mu sync.Mutex
	dropped := false
	emit := func(f func()) {
		mu.Lock()
		if !dropped {
			f()
		}
		mu.Unlock()
	}
	dctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := pool.Watch(c, stall)
	t0 := time.Now()
	done := make(chan error, 1)
	go func() { done <- do(dctx, c, emit) }()
	finish := func(err error) {
		stop()
		cancel()
		if err != nil {
			p.Discard(c)
		} else {
			p.Put(c)
		}
	}
	select {
	case err := <-done:
		finish(err)
		return err
	case <-ctx.Done():
	}
	mu.Lock()
	dropped = true
	mu.Unlock()
	last := c.LastData()
	if last.Before(t0) {
		last = t0
	}
	if time.Since(last) > drainQuiet || !p.KeepOnCancel() {
		cancel()
		finish(<-done)
		return ctx.Err()
	}
	t := time.AfterFunc(drainMax, cancel)
	go func() {
		err := <-done
		t.Stop()
		finish(err)
	}()
	return ctx.Err()
}

// PoolHeaders is a FetchFunc reading Subject headers through the pool: one connection per
// request, aborted when it receives nothing for stall (then discarded).
func PoolHeaders(p *pool.Pool, group string, stall time.Duration) FetchFunc {
	return PoolHeader(p, group, "Subject", stall)
}

// PoolHeader is PoolHeaders for any header field.
func PoolHeader(p *pool.Pool, group, name string, stall time.Duration) FetchFunc {
	return func(ctx context.Context, first, last int, line func(int, []byte)) error {
		return poolDo(ctx, p, group, stall, func(ctx context.Context, c *nntp.Conn, emit func(func())) error {
			return c.Header(ctx, name, first, last, func(n int, v []byte) error {
				emit(func() { line(n, v) })
				return nil
			})
		})
	}
}

// PoolOverview is PoolHeaders for XOVER: line gets whole overview lines.
func PoolOverview(p *pool.Pool, group string, stall time.Duration) FetchFunc {
	return func(ctx context.Context, first, last int, line func(int, []byte)) error {
		return poolDo(ctx, p, group, stall, func(ctx context.Context, c *nntp.Conn, emit func(func())) error {
			return c.Overview(ctx, first, last, func(n int, v []byte) error {
				emit(func() { line(n, v) })
				return nil
			})
		})
	}
}

// PoolBody reads the body of article n of group on a pool connection (at most max bytes).
func PoolBody(p *pool.Pool, group string, stall time.Duration, max int) func(ctx context.Context, n int) ([][]byte, bool, error) {
	return func(ctx context.Context, n int) ([][]byte, bool, error) {
		var lines [][]byte
		var ok bool
		err := poolDo(ctx, p, group, stall, func(ctx context.Context, c *nntp.Conn, emit func(func())) error {
			l, k, err := c.Body(ctx, n, max)
			emit(func() { lines, ok = l, k })
			return err
		})
		if err != nil {
			return nil, false, err
		}
		return lines, ok, nil
	}
}
