package search

import (
	"context"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/pool"
)

// PoolHeaders is a FetchFunc reading Subject headers through the pool: one connection per
// request, aborted when it receives nothing for stall (then discarded).
func PoolHeaders(p *pool.Pool, group string, stall time.Duration) FetchFunc {
	return PoolHeader(p, group, "Subject", stall)
}

// PoolHeader is PoolHeaders for any header field.
func PoolHeader(p *pool.Pool, group, name string, stall time.Duration) FetchFunc {
	return func(ctx context.Context, first, last int, line func(int, []byte)) error {
		c, err := p.Get(ctx, group)
		if err != nil {
			return err
		}
		stop := pool.Watch(c, stall)
		err = c.Header(ctx, name, first, last, func(n int, v []byte) error { line(n, v); return nil })
		stop()
		if err != nil {
			p.Discard(c)
			return err
		}
		p.Put(c)
		return nil
	}
}

// PoolOverview is PoolHeaders for XOVER: line gets whole overview lines.
func PoolOverview(p *pool.Pool, group string, stall time.Duration) FetchFunc {
	return func(ctx context.Context, first, last int, line func(int, []byte)) error {
		c, err := p.Get(ctx, group)
		if err != nil {
			return err
		}
		stop := pool.Watch(c, stall)
		err = c.Overview(ctx, first, last, func(n int, v []byte) error { line(n, v); return nil })
		stop()
		if err != nil {
			p.Discard(c)
			return err
		}
		p.Put(c)
		return nil
	}
}

// PoolBody reads the body of article n of group on a pool connection (at most max bytes).
func PoolBody(p *pool.Pool, group string, stall time.Duration, max int) func(ctx context.Context, n int) ([][]byte, bool, error) {
	return func(ctx context.Context, n int) ([][]byte, bool, error) {
		c, err := p.Get(ctx, group)
		if err != nil {
			return nil, false, err
		}
		stop := pool.Watch(c, stall)
		lines, ok, err := c.Body(ctx, n, max)
		stop()
		if err != nil {
			p.Discard(c)
			return nil, false, err
		}
		p.Put(c)
		return lines, ok, nil
	}
}
