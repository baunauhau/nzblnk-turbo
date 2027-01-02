package engines

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Tensai75/nzbparser"

	"github.com/baunauhau/nzblnk-turbo/internal/nzb"
	"github.com/baunauhau/nzblnk-turbo/internal/pool"
	"github.com/baunauhau/nzblnk-turbo/internal/search"
)

// Direct searches the Usenet headers on the server itself.
type Direct struct {
	// Label tells servers apart in messages: "" for the main one, else its name
	Label   string
	Pool    *pool.Pool
	Workers int
	// Hours before and Forward hours after the date of the link; NoDate hours back from now
	// for a link without a date
	Hours, Forward, NoDate int
	Dates                  search.DateCache   // optional
	Index                  search.HeaderIndex // optional
	Now                    func() time.Time   // for tests
	DateMinSpan            int                // for tests: see search.FindRequest
	// EnoughMissing: search.FindRequest.EnoughMissing (0 = search on for a complete post)
	EnoughMissing float64
	// ParallelGroups: search.FindRequest.ParallelGroups
	ParallelGroups bool
	// Turn (optional) waits for the direct searches of other programs on the same server;
	// release ends this one's turn
	Turn func(ctx context.Context, progress func(string)) (release func(), err error)

	// what the last search read, so a wider one (Query.Widen) reads only the rest
	lastKey  string
	lastRead map[string]search.Read
}

// ErrNoGroups: the direct search needs the groups of the link.
var ErrNoGroups = errors.New("the link names no groups")

func (d *Direct) Name() string {
	if d.Label != "" {
		return "Direct search (" + d.Label + ")"
	}
	return "Direct search"
}

// TimeWindow: the direct search reads a time window around the date of the post.
func (d *Direct) TimeWindow() bool { return true }

// Search returns the first complete post, else the largest one found.
func (d *Direct) Search(ctx context.Context, q Query) (*nzbparser.Nzb, error) {
	if len(q.Groups) == 0 {
		return nil, ErrNoGroups
	}
	if d.Turn != nil {
		release, err := d.Turn(ctx, q.Progress)
		if err != nil {
			return nil, err
		}
		defer release()
	}
	now := time.Now()
	if d.Now != nil {
		now = d.Now()
	}
	w := max(q.Widen, 1)
	from, to, center := Window(q, d.Hours*w, d.Forward*w, d.NoDate*w, now)
	if !q.PostFrom.IsZero() && w <= 1 {
		q.note(narrowed(q, from, to, d.Hours, d.Forward, d.NoDate, now))
	}
	freq := search.FindRequest{Header: q.Header, Groups: q.Groups,
		From: from, To: to, Center: center, Workers: d.Workers, StopWhenComplete: true, EnoughMissing: d.EnoughMissing, ParallelGroups: d.ParallelGroups, Probing: true, ExactCenter: q.Exact && q.PostFrom.IsZero() || q.seenExact(), AfterCenter: q.seenExact(),
		Dates: d.Dates, Index: d.Index, Log: q.Progress, Warn: q.Warn, Note: q.Note, Detail: q.Detail, DateMinSpan: d.DateMinSpan}
	if !q.Exact && q.PostFrom.IsZero() && !q.Date.IsZero() {
		freq.Also = q.Date.Add(DayAlso) // a day only: the morning too
	}
	if q.Watch != nil {
		freq.Watch = q.Watch
		q.Watch.Connections(func() (int, int) {
			s := d.Pool.Stats()
			return s.Open - s.Idle, s.Limit
		})
	}
	key := q.Header + "\x00" + strings.Join(q.Groups, ",") + "\x00" + q.Date.String()
	if w > 1 && key == d.lastKey {
		freq.Done = d.lastRead
	}
	res, err := search.Find(ctx, d.Pool, freq)
	d.lastKey, d.lastRead = key, res.Read()
	if q.Seen && w <= 1 && err == nil && len(res.NZBs) == 0 && ctx.Err() == nil {
		// not where the local index saw it: the link's window, without what was read
		wide := q
		wide.PostFrom, wide.PostTo, wide.Seen = time.Time{}, time.Time{}, false
		freq.From, freq.To, freq.Center = Window(wide, d.Hours, d.Forward, d.NoDate, now)
		freq.Done = res.Read()
		if q.Progress != nil {
			q.Progress(fmt.Sprintf("Not where the local index saw it: reading %s to %s",
				freq.From.Format("2006-01-02 15:04"), freq.To.Format("2006-01-02 15:04")))
		}
		res, err = search.Find(ctx, d.Pool, freq)
		d.lastRead = res.Read()
	}
	if q.Span != nil && len(res.NZBs) > 0 {
		for _, g := range res.Groups {
			if r := g.Result; r.HitHigh > 0 && r.HitHigh >= r.HitLow {
				q.Span(g.Plan.Group, r.HitHigh-r.HitLow+1, g.Plan.Rate)
			}
		}
	}
	if err == nil && len(res.NZBs) == 0 {
		if nk := notKept(res); nk != nil {
			return nil, nk
		}
	}
	var best *nzbparser.Nzb
	for _, n := range res.NZBs {
		if nzb.Complete(n) {
			d.found(q.Header, n)
			return n, nil
		}
		if best == nil || n.Segments > best.Segments {
			best = n
		}
	}
	if best != nil {
		d.found(q.Header, best)
		return best, nil // incomplete, but the caller decides
	}
	if err != nil {
		return nil, err
	}
	return nil, ErrNotFound
}

// notKept: the groups whose window reached back to their first article (nil: none).
func notKept(res search.FindResult) *NotKept {
	var nk NotKept
	whole := true
	for _, g := range res.Groups {
		if g.Err != nil {
			continue
		}
		whole = whole && g.Plan.Whole
		if g.Plan.AtStart {
			nk.Groups, nk.Oldest = append(nk.Groups, g.Plan.Group), append(nk.Oldest, g.Plan.Oldest)
		}
	}
	if len(nk.Groups) == 0 {
		return nil
	}
	nk.Whole = whole
	return &nk
}

// found tells the header index where the post is, if it keeps that (tiles: the exact time).
func (d *Direct) found(header string, n *nzbparser.Nzb) {
	if f, ok := d.Index.(interface {
		Found(header string, n *nzbparser.Nzb)
	}); ok {
		f.Found(header, n)
	}
}

// narrowed says how much a date from the local index or from files found narrowed the
// time window, against the window the link alone would have had.
func narrowed(q Query, from, to time.Time, hours, fwd, noDate int, now time.Time) string {
	wide := q
	wide.PostFrom, wide.PostTo, wide.Seen = time.Time{}, time.Time{}, false
	if q.DateFound {
		wide.Date, wide.Exact = time.Time{}, false
	}
	wf, wt, _ := Window(wide, hours, fwd, noDate, now)
	by := "Local index hit"
	if !q.Seen {
		by = "Files found before"
	}
	was := "around the link's date"
	if q.DateFound {
		was = "back from now (the link has no date)"
	}
	return fmt.Sprintf("%s: time window reduced to %s (%s to %s) instead of %s %s", by, span(to.Sub(from)),
		from.Local().Format("02.01. 15:04"), to.Local().Format("02.01. 15:04 MST"), span(wt.Sub(wf)), was)
}

// span: a duration in hours (minutes below one)
func span(d time.Duration) string {
	if d < time.Hour {
		return fmt.Sprintf("%d min", int(d.Minutes()))
	}
	return fmt.Sprintf("%.0f h", d.Hours())
}
