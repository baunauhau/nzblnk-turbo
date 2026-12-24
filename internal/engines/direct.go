package engines

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/Tensai75/nzbparser"

	"github.com/baunauhau/nzblnk-turbo/internal/nzb"
	"github.com/baunauhau/nzblnk-turbo/internal/pool"
	"github.com/baunauhau/nzblnk-turbo/internal/search"
)

// Direct searches the Usenet headers on the server itself.
type Direct struct {
	Pool    *pool.Pool
	Workers int
	// Hours before and Forward hours after the date of the link; NoDate hours back from now
	// for a link without a date
	Hours, Forward, NoDate int
	Dates                  search.DateCache   // optional
	Index                  search.HeaderIndex // optional
	Now                    func() time.Time   // for tests
	DateMinSpan            int                // for tests: see search.FindRequest

	// what the last search read, so a wider one (Query.Widen) reads only the rest
	lastKey  string
	lastRead map[string]search.Read
}

// ErrNoGroups: the direct search needs the groups of the link.
var ErrNoGroups = errors.New("the link names no groups")

func (d *Direct) Name() string { return "Direct search" }

// TimeWindow: the direct search reads a time window around the date of the post.
func (d *Direct) TimeWindow() bool { return true }

// Search returns the first complete post, else the largest one found.
func (d *Direct) Search(ctx context.Context, q Query) (*nzbparser.Nzb, error) {
	if len(q.Groups) == 0 {
		return nil, ErrNoGroups
	}
	now := time.Now()
	if d.Now != nil {
		now = d.Now()
	}
	w := max(q.Widen, 1)
	from, to, center := Window(q, d.Hours*w, d.Forward*w, d.NoDate*w, now)
	freq := search.FindRequest{Header: q.Header, Groups: q.Groups,
		From: from, To: to, Center: center, Workers: d.Workers, StopWhenComplete: true, Probing: true,
		Dates: d.Dates, Index: d.Index, Log: q.Progress, Detail: q.Detail, DateMinSpan: d.DateMinSpan}
	key := q.Header + "\x00" + strings.Join(q.Groups, ",") + "\x00" + q.Date.String()
	if w > 1 && key == d.lastKey {
		freq.Done = d.lastRead
	}
	res, err := search.Find(ctx, d.Pool, freq)
	d.lastKey, d.lastRead = key, res.Read()
	var best *nzbparser.Nzb
	for _, n := range res.NZBs {
		if nzb.Complete(n) {
			return n, nil
		}
		if best == nil || n.Segments > best.Segments {
			best = n
		}
	}
	if best != nil {
		return best, nil // incomplete, but the caller decides
	}
	if err != nil {
		return nil, err
	}
	return nil, ErrNotFound
}
