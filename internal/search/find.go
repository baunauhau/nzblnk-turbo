package search

// Find: the search over all groups of a link.
//
//  1. Header index: groups where the header was seen before are searched first, in a
//     window around the remembered position; no date lookup at all when the post is there.
//  2. The other groups are searched smallest window first (crossposts are the same
//     articles, so the smallest group finds a complete post soonest). The order comes from
//     the date cache if it covers every group, else from looking up all windows at once.
//  3. A post found incomplete narrows the search in the next groups to its time span.
//  4. With StopWhenComplete, the first complete post ends the search.

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/Tensai75/nzbparser"

	"github.com/baunauhau/nzblnk-turbo/internal/nzb"
	"github.com/baunauhau/nzblnk-turbo/internal/pool"
)

// HeaderIndex is where the search remembers and finds post names.
type HeaderIndex interface {
	// Lookup returns the articles where the header was seen in the group, ascending.
	Lookup(group, header string) []int
	// Collect returns a function recording every subject a scan reads, and one storing
	// them when the scan is over.
	Collect(group string) (add func(num int, subject []byte), flush func() error)
}

// FindRequest is a search for a header in the groups of a link.
type FindRequest struct {
	Header string
	Groups []string
	// From..To is the search window, Center the time the post was most likely made.
	From, To, Center time.Time
	Workers          int
	StopWhenComplete bool
	Probing          bool        // battleship probing in large windows
	Dates            DateCache   // optional
	Index            HeaderIndex // optional
	// IndexWindow: articles searched on each side of a position from the header index
	// (default 3,000,000).
	IndexWindow int
	// Log, if set, gets progress messages.
	Log func(string)
	// tuning for tests
	scan ScanOptions
}

// Plan is the search range of one group.
type Plan struct {
	Group       string
	First, Last int
	Center      int
	Rate        float64 // articles per second in the window (0 = unknown)
	FromIndex   bool
	err         error
	lazy        bool // not planned yet
}

// Size is the number of articles in the plan.
func (p *Plan) Size() int { return max(0, p.Last-p.First+1) }

// GroupResult is the search in one group.
type GroupResult struct {
	Plan   Plan
	Result Result
	Err    error
}

// FindResult is the whole search.
type FindResult struct {
	Groups   []GroupResult
	NZBs     []*nzbparser.Nzb // every post found, in the order found
	Complete bool             // one of them is complete
}

const (
	narrowMargin       = time.Hour // around the file dates of a post found incomplete
	probeMinRange      = 250_000
	probeSecondsOfPost = 300 // grid spacing: ~5 minutes of the group's volume
	probeMinSpacing    = 20_000
	dateTolerance      = 5 * time.Minute
)

// Find searches the groups of req.
func Find(ctx context.Context, p *pool.Pool, req FindRequest) (FindResult, error) {
	var out FindResult
	logf := func(format string, a ...any) {
		if req.Log != nil {
			req.Log(fmt.Sprintf(format, a...))
		}
	}
	if req.IndexWindow <= 0 {
		req.IndexWindow = 3_000_000
	}
	info := map[string][2]int{} // group -> first, last
	infoFor := func(g string) ([2]int, error) {
		if r, ok := info[g]; ok {
			return r, nil
		}
		r, err := groupRange(ctx, p, g)
		if err == nil {
			info[g] = r
		}
		return r, err
	}

	var plans []*Plan
	idx := indexPlans(req, infoFor, logf)
	switch {
	case len(idx) > 0:
		for _, g := range req.Groups {
			plans = append(plans, &Plan{Group: g, lazy: true})
		}
	case len(req.Groups) > 1:
		if plans = orderFromCache(req, logf); plans == nil {
			plans = planAll(ctx, p, req, infoFor, logf)
		}
	default:
		for _, g := range req.Groups {
			plans = append(plans, &Plan{Group: g, lazy: true})
		}
	}
	plans = append(idx, plans...)

	var postSpan []time.Time
	searched := map[string]bool{}
	for i, plan := range plans {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if !plan.FromIndex && searched[plan.Group] {
			continue
		}
		if plan.lazy {
			*plan = planGroup(ctx, p, req, plan.Group, req.From, req.To, req.Center, infoFor)
		}
		if plan.err == nil && postSpan != nil && !plan.FromIndex {
			from, to := postSpan[0].Add(-narrowMargin), postSpan[1].Add(narrowMargin)
			if n := planGroup(ctx, p, req, plan.Group, from, to, postSpan[0], infoFor); n.err == nil {
				logf("Post found incomplete earlier: searching %s only from %s to %s (%d articles)",
					plan.Group, from.Format(time.DateTime), to.Format(time.DateTime), n.Size())
				*plan = n
			}
		}
		gr := GroupResult{Plan: *plan}
		if plan.err != nil {
			gr.Err = plan.err
			logf("%s: %v", plan.Group, plan.err)
			out.Groups = append(out.Groups, gr)
			searched[plan.Group] = true
			continue
		}
		logf("Searching %s: articles %d to %d (%d), starting at %d", plan.Group, plan.First, plan.Last, plan.Size(), plan.Center)
		sreq := Request{Group: plan.Group, Header: req.Header, First: plan.First, Last: plan.Last,
			Center: plan.Center, Workers: req.Workers, StopWhenComplete: req.StopWhenComplete, scan: req.scan}
		if req.Probing && req.Workers >= 8 && plan.Size() >= probeMinRange && plan.Rate > 0 {
			sreq.ProbeSpacing = max(int(plan.Rate*probeSecondsOfPost), probeMinSpacing)
		}
		var flush func() error
		if req.Index != nil {
			sreq.Subjects, flush = req.Index.Collect(plan.Group)
		}
		gr.Result, gr.Err = Search(ctx, p, sreq)
		if flush != nil {
			if err := flush(); err != nil {
				logf("Header index: %v", err)
			}
		}
		out.Groups = append(out.Groups, gr)
		if plan.FromIndex && (gr.Err != nil || len(gr.Result.NZBs) == 0) {
			logf("Header index: the post is not at the remembered position in %s - searching normally", plan.Group)
			continue
		}
		searched[plan.Group] = true
		if gr.Err != nil {
			logf("%s: %v", plan.Group, gr.Err)
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			continue
		}
		if len(gr.Result.NZBs) == 0 {
			logf("No result in %s", plan.Group)
			continue
		}
		complete := false
		for _, n := range gr.Result.NZBs {
			out.NZBs = append(out.NZBs, n)
			complete = complete || nzb.Complete(n)
		}
		out.Complete = out.Complete || complete
		if complete && req.StopWhenComplete && i < len(plans)-1 {
			logf("Complete post found in %s: skipping the remaining groups", plan.Group)
			return out, nil
		}
		if !complete && postSpan == nil {
			postSpan = dateSpan(gr.Result.NZBs)
		}
	}
	return out, nil
}

// groupRange returns the first and last article of a group.
func groupRange(ctx context.Context, p *pool.Pool, group string) ([2]int, error) {
	c, err := p.Get(ctx, "")
	if err != nil {
		return [2]int{}, err
	}
	g, err := c.Group(group)
	if c.Usable() {
		p.Put(c)
	} else {
		p.Discard(c)
	}
	if err != nil {
		return [2]int{}, err
	}
	if g.First > g.Last {
		return [2]int{}, fmt.Errorf("group %s has no articles", group)
	}
	return [2]int{g.First, g.Last}, nil
}

// planGroup looks up the window from..to (and center) in a group.
func planGroup(ctx context.Context, p *pool.Pool, req FindRequest, group string, from, to, center time.Time, infoFor func(string) ([2]int, error)) Plan {
	pl := Plan{Group: group}
	r, err := infoFor(group)
	if err != nil {
		pl.err = err
		return pl
	}
	o := DateOptions{Group: group, First: r[0], Last: r[1], Workers: req.Workers, Tolerance: dateTolerance, Cache: req.Dates}
	res, err := Dates(ctx, p, o, []time.Time{from, to, center})
	if err != nil {
		pl.err = fmt.Errorf("finding the search window: %w", err)
		return pl
	}
	pl.First, pl.Last, pl.Center = res[0].Low.Article, res[1].High.Article, res[2].Low.Article
	lo, hi := res[0].Low.Date, res[1].High.Date
	if hi.IsZero() { // the window reaches the newest article
		hi = time.Now()
	}
	if d := hi.Sub(lo).Seconds(); d > 0 && !lo.IsZero() {
		pl.Rate = float64(pl.Size()) / d
	}
	return pl
}

// planAll looks up the windows of all groups at once and orders them smallest first.
func planAll(ctx context.Context, p *pool.Pool, req FindRequest, infoFor func(string) ([2]int, error), logf func(string, ...any)) []*Plan {
	ranges := make([][2]int, len(req.Groups))
	errs := make([]error, len(req.Groups))
	for i, g := range req.Groups { // group ranges first: infoFor is not safe for concurrent use
		ranges[i], errs[i] = infoFor(g)
	}
	plans := make([]*Plan, len(req.Groups))
	var wg sync.WaitGroup
	for i, g := range req.Groups {
		if errs[i] != nil {
			plans[i] = &Plan{Group: g, err: errs[i]}
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := ranges[i]
			pl := planGroup(ctx, p, req, g, req.From, req.To, req.Center, func(string) ([2]int, error) { return r, nil })
			plans[i] = &pl
		}()
	}
	wg.Wait()
	sort.SliceStable(plans, func(i, j int) bool {
		if (plans[i].err == nil) != (plans[j].err == nil) {
			return plans[i].err == nil
		}
		return plans[i].Size() < plans[j].Size()
	})
	for _, pl := range plans {
		if pl.err == nil {
			logf("Search order: %s (%d articles)", pl.Group, pl.Size())
		}
	}
	return plans
}

// orderFromCache orders the groups by the window size the date cache estimates, without
// asking the server (nil if the cache cannot estimate every group). Each group is then
// planned exactly right before it is searched.
func orderFromCache(req FindRequest, logf func(string, ...any)) []*Plan {
	if req.Dates == nil {
		return nil
	}
	type est struct {
		group string
		size  int
	}
	var ests []est
	for _, g := range req.Groups {
		pts := req.Dates.Points(g)
		a, okA := estimateArticle(pts, req.From)
		b, okB := estimateArticle(pts, req.To)
		if !okA || !okB || b < a {
			return nil
		}
		ests = append(ests, est{g, b - a + 1})
	}
	sort.SliceStable(ests, func(i, j int) bool { return ests[i].size < ests[j].size })
	var plans []*Plan
	for _, e := range ests {
		plans = append(plans, &Plan{Group: e.group, lazy: true})
		logf("Search order from the date cache: %s (~%d articles)", e.group, e.size)
	}
	return plans
}

// indexPlans returns a plan for every group whose header index knows the header: a window
// of IndexWindow articles on each side of the remembered position, no date lookup.
func indexPlans(req FindRequest, infoFor func(string) ([2]int, error), logf func(string, ...any)) []*Plan {
	if req.Index == nil {
		return nil
	}
	var plans []*Plan
	for _, g := range req.Groups {
		arts := req.Index.Lookup(g, req.Header)
		if len(arts) == 0 {
			continue
		}
		// several posts of that name: the one nearest the date, else the newest
		art := arts[len(arts)-1]
		if req.Dates != nil {
			if est, ok := estimateArticle(req.Dates.Points(g), req.Center); ok {
				for _, a := range arts {
					if abs(a-est) < abs(art-est) {
						art = a
					}
				}
			}
		}
		r, err := infoFor(g)
		if err != nil {
			continue
		}
		pl := &Plan{Group: g, Center: art, FromIndex: true,
			First: max(r[0], art-req.IndexWindow), Last: min(r[1], art+req.IndexWindow)}
		if pl.First > pl.Last {
			continue // expired
		}
		logf("Header index: seen in %s at article %d - searching there first", g, art)
		plans = append(plans, pl)
	}
	return plans
}

// estimateArticle interpolates the article at time t between the cached points around it
// (false if t is not between two cached points).
func estimateArticle(points []DatePoint, t time.Time) (int, bool) {
	sort.Slice(points, func(i, j int) bool { return points[i].Article < points[j].Article })
	for i := 1; i < len(points); i++ {
		lo, hi := points[i-1], points[i]
		if lo.Date.Before(t) && !hi.Date.Before(t) {
			f := float64(t.Sub(lo.Date)) / float64(hi.Date.Sub(lo.Date))
			return lo.Article + int(f*float64(hi.Article-lo.Article)), true
		}
	}
	return 0, false
}

// dateSpan returns the earliest and latest file date of the largest NZB (nil if unknown).
func dateSpan(nzbs []*nzbparser.Nzb) []time.Time {
	var best *nzbparser.Nzb
	for _, n := range nzbs {
		if best == nil || n.Segments > best.Segments {
			best = n
		}
	}
	if best == nil {
		return nil
	}
	var lo, hi int
	for _, f := range best.Files {
		if f.Date <= 0 {
			continue
		}
		if lo == 0 || f.Date < lo {
			lo = f.Date
		}
		hi = max(hi, f.Date)
	}
	if lo == 0 {
		return nil
	}
	return []time.Time{time.Unix(int64(lo), 0), time.Unix(int64(hi), 0)}
}

func abs(x int) int { return max(x, -x) }
