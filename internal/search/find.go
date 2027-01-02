package search

// Find: the search over all groups of a link.
//
//  0. The date windows of all groups are looked up at once, in the background.
//  1. Header index: groups where the header was seen before come first. The remembered
//     position is checked by reading the articles around it; if the post is not there, the
//     group is searched normally. If it is, the group's time window is searched starting
//     there, or, when the position lies outside it, IndexWindow articles on each side.
//  2. The other groups are searched smallest window first (crossposts are the same
//     articles, so the smallest group finds a complete post soonest). The order comes from
//     the date cache if it covers every group, so the search starts without waiting for
//     the lookups of the larger groups.
//  3. A post found incomplete narrows the search in the next groups to its time span.
//  4. With StopWhenComplete, the first complete post ends the search.

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Tensai75/nzbparser"

	"github.com/baunauhau/nzblnk-turbo/internal/match"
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

// CoverIndex is a HeaderIndex that knows the times it has read whole: there it would know
// the header.
type CoverIndex interface {
	// Covered: the spans of from..to read whole in the group, nil if the index knows the
	// header in the group at all.
	Covered(group, header string, from, to time.Time) [][2]time.Time
}

// FindRequest is a search for a header in the groups of a link.
type FindRequest struct {
	Header string
	Groups []string
	// From..To is the search window, Center the time the post was most likely made.
	From, To, Center time.Time
	// Also (zero = none): a second start, read outward from at the same pace in time as
	// Center (a link with a day only: the morning as well as noon)
	Also             time.Time
	Workers          int
	StopWhenComplete bool
	// EnoughMissing: with StopWhenComplete, a post PAR2 can repair (nzb.Repairable with
	// this limit in percent) ends the search too (0 = only a complete one)
	EnoughMissing float64
	Probing       bool // battleship probing in large windows
	ExactCenter   bool // Center is the exact time of the post (not a guess)
	// ExactTolerance: with ExactCenter, the date lookup narrows Center to this (0 = 30 s,
	// as monkey-turbo; before 2027-01-02 it was the window ends' 15 min)
	ExactTolerance time.Duration
	AfterCenter    bool        // the post begins at Center or after it (Request.AfterCenter)
	Dates          DateCache   // optional
	Index          HeaderIndex // optional
	// IndexWindow: articles searched on each side of a position from the header index
	// (default 3,000,000).
	IndexWindow int
	// DateMinSpan: the precision of the window edges in articles (default 50,000; small
	// test groups need less)
	DateMinSpan int
	// Log, if set, gets progress messages.
	Log func(string)
	// Warn, if set, gets warnings for the user.
	Warn func(string)
	// Note, if set, gets what was saved (shown highlighted); else Log gets it
	Note func(string)
	// Detail, if set, gets details for a debug log (scan statistics)
	Detail func(string)
	// Done: what an earlier, narrower search of this header has read, per group; those
	// articles are not read again (see Request.Skip). FindResult.Read gives it.
	Done map[string]Read
	// Watch, if set, sees the date lookups and the scans (for a live display)
	Watch Watcher
	// ParallelGroups: the groups without an index hit are searched at the same time and
	// share the connections (ConnShare): connections the running group has no work for go
	// to the next, after shareSampleAfter up to half of them read its samples, and the
	// group where the post shows up comes first. Off: one group after another.
	ParallelGroups bool
	// tuning for tests
	scan ScanOptions
	// set by Find for the date lookups: bounds of each window as it narrows, and a lower
	// number of probes once a search runs
	dateWindow func(group string, min, max int)
	dateCap    *atomic.Int32
	dateLate   *sync.WaitGroup // Find waits for late date probes (see DateOptions.Late)
}

// Plan is the search range of one group.
type Plan struct {
	Group       string
	First, Last int
	Center      int
	Rate        float64     // articles per second in the window (0 = unknown)
	Also        int         // the article at FindRequest.Also (0 = none)
	times       []DatePoint // the dates the lookup saw, by article (for the pace of two starts)
	FromIndex   bool
	// AtStart: the window reaches back to the group's first article (the server keeps
	// nothing older there); Oldest is about the date of those articles (zero: unknown).
	// Whole: the window is the whole group.
	AtStart, Whole bool
	Oldest         time.Time
	// DateTime: how long the date lookup took (0: the window came from the cache or the
	// local index without one)
	DateTime time.Duration
	err      error
	lazy     bool // not planned yet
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
	// Repairable: none is complete, but one is all but complete and its PAR2 volumes
	// repair it (FindRequest.EnoughMissing): the search ended there
	Repairable bool
}

// Read is what a search read in one group: all of First..Last, and the hits there.
type Read struct {
	First, Last int
	Hits        map[int]string
}

// Read returns, per group, the range a search read completely (not stopped early, nothing
// given up), for FindRequest.Done of a wider search.
func (r FindResult) Read() map[string]Read {
	out := map[string]Read{}
	for _, g := range r.Groups {
		s := g.Result.Subjects
		if g.Err != nil || s.Stopped || s.ChunksFailed > 0 || s.FailedArticles > 0 {
			continue
		}
		out[g.Plan.Group] = Read{First: g.Plan.First, Last: g.Plan.Last, Hits: g.Result.Matched}
	}
	return out
}

const (
	narrowMargin       = time.Hour // around the file dates of a post found incomplete
	probeMinRange      = 250_000
	afterSlackSeconds  = 180    // Request.AfterSlack: 3 minutes of the group's volume
	probeSecondsOfPost = 150    // grid spacing: ~2.5 minutes of the group's volume (simulated
	probeMinSpacing    = 10_000 // 2026-12 on real cases: fewer slow outliers than 5 minutes)
	// the window edges need no more precision: another lookup round (1-5 s on old
	// articles) costs more than reading up to 50,000 articles more (about 0.3 s)
	dateTolerance = 15 * time.Minute
	// exactTolerance: the start of the scan for an exact link time (FindRequest.ExactTolerance)
	exactTolerance = 30 * time.Second
	dateMinSpan    = 50_000
	// indexCheck: articles read on each side of a remembered position to confirm it
	indexCheck      = 25_000
	indexCheckChunk = 5_000
)

// Find searches the groups of req.
func Find(ctx context.Context, p *pool.Pool, req FindRequest) (FindResult, error) {
	var out FindResult
	logf := func(format string, a ...any) {
		if req.Log != nil {
			req.Log(fmt.Sprintf(format, a...))
		}
	}
	detail := func(format string, a ...any) {
		if req.Detail != nil {
			req.Detail(fmt.Sprintf(format, a...))
		}
	}
	if req.DateMinSpan <= 0 {
		req.DateMinSpan = dateMinSpan
	}
	if req.IndexWindow <= 0 {
		req.IndexWindow = 3_000_000
	}
	n := len(req.Groups)
	ranges, rangeErrs := make([][2]int, n), make([]error, n)
	for i, g := range req.Groups {
		ranges[i], rangeErrs[i] = groupRange(ctx, p, g)
	}
	infoFor := func(g string) ([2]int, error) {
		for i := range req.Groups {
			if req.Groups[i] == g {
				return ranges[i], rangeErrs[i]
			}
		}
		return [2]int{}, fmt.Errorf("unknown group %s", g)
	}
	remembered := indexPositions(req)

	// the date windows of all groups are looked up at once, in the background; with an
	// index hit to check first they get fewer connections
	bctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	// While a search may already run (an index position to check, or an order from the
	// cache), all lookups together get a quarter of the connections; else all of them.
	dreq := req
	all := make([]int, n)
	for i := range all {
		all[i] = i
	}
	if _, cached := cacheSizes(req, ranges, all); len(remembered) > 0 || cached {
		dreq.Workers = max(2, req.Workers/4/n)
	}
	// what the lookups know so far: the smallest each window can still be
	var bmu sync.Mutex
	lower := map[string]int{}
	changed := make(chan struct{}, 1)
	signal := func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	}
	dreq.dateWindow = func(g string, mn, _ int) {
		bmu.Lock()
		lower[g] = mn
		bmu.Unlock()
		signal()
	}
	dcap := &atomic.Int32{}
	dreq.dateCap = dcap
	dreq.dateLate = &wg // the lookups run inside wg, so Add never races with Wait
	plans := make([]*Plan, n)
	ready := make([]chan struct{}, n)
	for i, g := range req.Groups {
		ready[i] = make(chan struct{})
		if rangeErrs[i] != nil {
			plans[i] = &Plan{Group: g, err: rangeErrs[i]}
			close(ready[i])
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer signal()
			defer close(ready[i])
			r := ranges[i]
			pl := planGroup(bctx, p, dreq, g, req.From, req.To, req.Center, func(string) ([2]int, error) { return r, nil })
			plans[i] = &pl
		}()
	}
	planOf := func(i int) (*Plan, error) {
		select {
		case <-ready[i]:
			return plans[i], nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	var postSpan []time.Time
	searched := make([]bool, n)
	// run searches one plan; done reports that the whole search is over
	// rmu: the results, when groups run at the same time
	var rmu sync.Mutex
	run := func(rctx context.Context, plan Plan, last bool, lane *ShareLane) (gr GroupResult, done bool) {
		gr = GroupResult{Plan: plan}
		// lookups still running yield to the search while it runs: together a quarter of
		// the connections, at least 4 each
		pending := 0
		for j := range ready {
			select {
			case <-ready[j]:
			default:
				pending++
			}
		}
		dcap.Store(int32(max(4, req.Workers/4/max(1, pending))))
		defer dcap.Store(0)
		// the console gets the size, the debug log the article numbers
		logf("Searching %s: %s articles", plan.Group, count(plan.Size()))
		detail("Searching %s: articles %d to %d (%d), starting at %d", plan.Group, plan.First, plan.Last, plan.Size(), plan.Center)
		sreq := Request{Group: plan.Group, Header: req.Header, First: plan.First, Last: plan.Last,
			Center: plan.Center, Workers: req.Workers, StopWhenComplete: req.StopWhenComplete, scan: req.scan, Watch: req.Watch,
			ExactCenter: req.ExactCenter && !plan.FromIndex, AfterCenter: req.AfterCenter && !plan.FromIndex, Also: plan.Also, Times: plan.times}
		if sreq.AfterCenter && plan.Rate > 0 {
			sreq.AfterSlack = int(plan.Rate * afterSlackSeconds)
		}
		if plan.Also > 0 {
			detail("%s: also starting at %d", plan.Group, plan.Also)
		}
		sreq.scan.Trace = req.Detail != nil // every request in the debug log
		sreq.scan.Lane = lane
		if req.Detail != nil {
			group := plan.Group
			sreq.scan.Watchdog = scanWatchdog
			sreq.scan.OnStall = func(report string) { req.Detail(fmt.Sprintf("%s: %s", group, report)) }
		}
		if d, ok := req.Done[plan.Group]; ok {
			sreq.Skip, sreq.Known = [2]int{d.First, d.Last}, d.Hits
			logf("%s: %s articles were read before: only the rest", plan.Group, count(d.Last-d.First+1))
			detail("%s: articles %d to %d were read before", plan.Group, d.First, d.Last)
		}
		if !plan.FromIndex {
			sreq.SkipAlso = coveredArticles(req, plan)
			if n := spanArticles(sreq.SkipAlso); n > 0 {
				logf("%s: the local index read %s of the articles without the post: those last", plan.Group, count(n))
				detail("%s: known without the post: %v", plan.Group, sreq.SkipAlso)
			}
		}
		if req.Probing && req.Workers >= 8 && plan.Size() >= probeMinRange && plan.Rate > 0 {
			sreq.ProbeSpacing = max(int(plan.Rate*probeSecondsOfPost), probeMinSpacing)
		}
		var flush func() error
		if req.Index != nil {
			sreq.Subjects, flush = req.Index.Collect(plan.Group)
		}
		t0 := time.Now()
		gr.Result, gr.Err = Search(rctx, p, sreq)
		if len(sreq.SkipAlso) > 0 && gr.Err == nil && rctx.Err() == nil && !anyComplete(gr.Result.NZBs) {
			// not (whole) in the rest: the index may miss it (a name it does not keep, a
			// post across midnight): read the parts it knew as well
			logf("%s: not in the rest: reading the %s articles the local index knew", plan.Group, count(spanArticles(sreq.SkipAlso)))
			again := sreq
			again.SkipAlso = unskipped(plan.First, plan.Last, append([][2]int{sreq.Skip}, sreq.SkipAlso...))
			again.Known = gr.Result.Matched
			gr.Result, gr.Err = Search(rctx, p, again)
		}
		if rctx.Err() != nil && ctx.Err() == nil {
			return gr, false // stopped: another group has the whole post, or a narrower window comes
		}
		rmu.Lock()
		defer rmu.Unlock()
		if req.Detail != nil {
			r, s := gr.Result, gr.Result.Subjects
			req.Detail(fmt.Sprintf("%s: %s, err %v; subjects %d in %s (chunks %d, done %d, failed %d, split %d, "+
				"failed articles %d, revived %d, requests %d, hedged %d, probes %d, probe hit %d after %s, stopped %v, "+
				"waited out %d, last error %q); "+
				"hits %d, early %d lines in %d ranges, overviews %d lines in %d ranges, %s, failed chunks %d, chunks as overview %d; "+
				"start %d, hits %d..%d, read to first hit %d (%s), to complete %d (%s)",
				plan.Group, time.Since(t0).Round(time.Millisecond), gr.Err, s.Lines, r.SubjectTime.Round(time.Millisecond),
				s.Chunks, s.ChunksDone, s.ChunksFailed, s.Split, s.FailedArticles, s.Revived, s.Copies, s.Hedges, s.Probes,
				s.ProbeHit, s.ProbeHitAfter.Round(time.Millisecond), s.Stopped, s.Waited, s.LastErr,
				r.Hits, r.EarlyLines, r.EarlyRanges, r.Overviews.Lines, r.OverviewRanges, r.OverviewTime.Round(time.Millisecond), r.Overviews.ChunksFailed, r.ScanXover,
				plan.Center, r.HitLow, r.HitHigh, r.ReadToFirst, r.FirstAfter.Round(time.Millisecond), r.ReadToComplete, r.CompleteAfter.Round(time.Millisecond)))
		}
		if req.Detail != nil {
			req.Detail(phases(plan, gr.Result, time.Since(t0)))
			s := gr.Result.Subjects
			req.Detail(fmt.Sprintf("%s: request times: chunks %s; probes %s", plan.Group, quantiles(s.ChunkTimes), quantiles(s.ProbeTimes)))
			if len(gr.Result.Matched) > 0 {
				req.Detail(fmt.Sprintf("%s: hit positions %s", plan.Group, packPositions(gr.Result.Matched)))
			}
			if len(s.Trace) > 0 {
				req.Detail(fmt.Sprintf("%s: request trace v1 from %d: %s", plan.Group, plan.First, packTrace(s.Trace, plan.First)))
			}
		}
		if flush != nil {
			if err := flush(); err != nil {
				logf("Header index: %v", err)
			}
		}
		out.Groups = append(out.Groups, gr)
		if gr.Err != nil {
			if ctx.Err() == nil { // cancelled: said once, at the end
				logf("%s: %v", plan.Group, gr.Err)
			}
			return gr, false
		}
		if len(gr.Result.NZBs) == 0 {
			logf("No result in %s", plan.Group)
			return gr, false
		}
		if r := gr.Result; r.ReadToFirst > 0 {
			msg := fmt.Sprintf("%s: post found after %s; %s of the window's %s headers read", plan.Group,
				r.FirstAfter.Round(100*time.Millisecond), count(r.Subjects.Lines), count(plan.Size()))
			if pct := 100 * float64(r.Subjects.Lines) / float64(max(plan.Size(), 1)); pct < 50 {
				msg += fmt.Sprintf(" (%.0f %%)", math.Max(pct, 1))
			}
			if req.Note != nil {
				req.Note(msg)
			} else {
				logf("%s", msg)
			}
		}
		complete := false
		for _, nz := range gr.Result.NZBs {
			out.NZBs = append(out.NZBs, nz)
			complete = complete || nzb.Complete(nz)
		}
		out.Complete = out.Complete || complete
		if r := gr.Result; r.Par2 != "" && req.Detail != nil {
			req.Detail(fmt.Sprintf("%s: %s", plan.Group, r.Par2))
		}
		switch r := gr.Result; {
		case r.Uncounted && r.Par2Listed:
			logf("%s: the post names no file count: its %d files are complete, all its PAR2 file lists", plan.Group, r.UncountedFiles)
		case r.Uncounted && req.Warn != nil:
			req.Warn(fmt.Sprintf("%s: the post names no file count: its %d files are complete and the articles around them hold no other, but more files may exist",
				plan.Group, r.UncountedFiles))
		}
		if complete && req.StopWhenComplete {
			if !last {
				logf("Complete post found in %s: skipping the remaining groups", plan.Group)
			}
			return gr, true
		}
		if !complete && req.StopWhenComplete && req.EnoughMissing > 0 && (!gr.Result.Uncounted || gr.Result.Par2Listed) {
			for _, nz := range gr.Result.NZBs {
				if ok, miss, rec := nzb.Repairable(nz, req.EnoughMissing); ok {
					msg := fmt.Sprintf("%s: only %d of %d segments missing and PAR2 volumes of %d segments repair them: not searching the remaining groups for them",
						plan.Group, miss, nz.TotalSegments, rec)
					if last {
						msg = fmt.Sprintf("%s: only %d of %d segments missing and PAR2 volumes of %d segments repair them", plan.Group, miss, nz.TotalSegments, rec)
					}
					if req.Note != nil {
						req.Note(msg)
					} else {
						logf("%s", msg)
					}
					out.Repairable = true
					return gr, true
				}
			}
		}
		if !complete && postSpan == nil {
			postSpan = dateSpan(gr.Result.NZBs)
		}
		return gr, false
	}

	// 1. groups where the header index remembers the post: confirm it there first, the
	// smallest time window first (as in 2.; the cache estimates it, unknown ones go last)
	var byIndex []int
	for i, g := range req.Groups {
		if _, ok := remembered[g]; ok && rangeErrs[i] == nil {
			byIndex = append(byIndex, i)
		}
	}
	idxSize := func(i int) int {
		if w, ok := cacheWindow(req, req.Groups[i], ranges[i]); ok {
			return w[1] - w[0] + 1
		}
		return math.MaxInt
	}
	sort.SliceStable(byIndex, func(a, b int) bool { return idxSize(byIndex[a]) < idxSize(byIndex[b]) })
	for _, i := range byIndex {
		g, art := req.Groups[i], remembered[req.Groups[i]]
		r := ranges[i]
		if art < r[0]-indexCheck || art > r[1]+indexCheck {
			continue // expired
		}
		found, err := indexConfirmed(ctx, p, req, g, art, r)
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if !found {
			if err != nil {
				logf("Header index: checking %s: %v", g, err)
			}
			logf("Header index: the post is not at the remembered position in %s - searching normally", g)
			continue
		}
		// the time window: estimated from the date cache at once (with a margin), else
		// the lookup is waited for
		var win [2]int
		if est, ok := cacheWindow(req, g, r); ok {
			win = est
		} else {
			pl, err := planOf(i)
			if err != nil {
				return out, err
			}
			if pl.err == nil {
				win = [2]int{pl.First, pl.Last}
			}
		}
		// no probing: the position is confirmed, the scan starts there
		plan := Plan{Group: g, Center: art, FromIndex: true}
		inside := win[1] > 0 && art >= win[0] && art <= win[1]
		if inside {
			plan.First, plan.Last = win[0], win[1]
			logf("Header index: post confirmed in %s at article %d, inside the time window", g, art)
		} else {
			plan.First, plan.Last = max(r[0], art-req.IndexWindow), min(r[1], art+req.IndexWindow)
			logf("Header index: post confirmed in %s at article %d, outside the time window", g, art)
		}
		gr, done := run(ctx, plan, n == 1, nil)
		if done {
			return out, nil
		}
		// the time window itself was searched, or a post was found: no second search there
		if inside || len(gr.Result.NZBs) > 0 {
			searched[i] = true
		}
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
	}

	// 2. the other groups, smallest window first: the sizes come from the date cache when it
	// covers every group (searching starts at once), else from the lookups
	var order []int
	for i := range req.Groups {
		if !searched[i] {
			order = append(order, i)
		}
	}
	cacheOrder := false
	if est, ok := cacheSizes(req, ranges, order); ok {
		cacheOrder = true
		sort.SliceStable(order, func(a, b int) bool { return est[order[a]] < est[order[b]] })
		if len(order) > 1 {
			for _, i := range order {
				logf("Search order from the date cache: %s (~%d articles)", req.Groups[i], est[i])
			}
		}
	}
	isReady := func(i int) bool {
		select {
		case <-ready[i]:
			return true
		default:
			return false
		}
	}
	// pick returns the group of rest with the smallest window as soon as that is certain:
	// its lookup is done and every lookup still running already knows its window is
	// larger. The search starts there while the others go on.
	pickOnce := func(rest []int) (int, bool) {
		{
			best := -1
			for _, j := range rest {
				if !isReady(j) {
					continue
				}
				if plans[j].err != nil {
					return j, true
				}
				if best < 0 || plans[j].Size() < plans[best].Size() {
					best = j
				}
			}
			if best >= 0 {
				size, pending, ok := plans[best].Size(), 0, true
				bmu.Lock()
				for _, j := range rest {
					if j != best && !isReady(j) {
						pending++
						if mn, has := lower[req.Groups[j]]; !has || mn <= size {
							ok = false
						}
					}
				}
				bmu.Unlock()
				if ok {
					switch {
					case pending > 0:
						logf("Search order: %s next (%d articles); %d more still being looked up, all larger",
							req.Groups[best], size, pending)
					case len(rest) > 1:
						logf("Search order: %s next (%d articles)", req.Groups[best], size)
					}
					return best, true
				}
			}
		}
		return -1, false
	}
	pick := func(rest []int) (int, error) {
		for {
			if i, ok := pickOnce(rest); ok {
				return i, nil
			}
			select {
			case <-changed:
			case <-ctx.Done():
				return -1, ctx.Err()
			}
		}
	}
	// once a post was found incomplete, the windows of its time span are looked up for all
	// remaining groups at once, in the background, while the next group is searched
	narrowed := make([]chan Plan, n)
	narrow := func(rest []int) {
		rmu.Lock()
		span := postSpan
		rmu.Unlock()
		if span == nil {
			return
		}
		nreq := req
		nreq.Workers = max(2, req.Workers/4/max(1, len(rest)))
		nreq.dateLate = &wg
		nreq.Also = time.Time{} // around the files found: one start
		from, to, center := span[0].Add(-narrowMargin), span[1].Add(narrowMargin), span[0]
		for _, i := range rest {
			if narrowed[i] != nil || rangeErrs[i] != nil {
				continue
			}
			ch := make(chan Plan, 1)
			narrowed[i] = ch
			wg.Add(1)
			go func() {
				defer wg.Done()
				ch <- planGroup(bctx, p, nreq, req.Groups[i], from, to, center, infoFor)
			}()
		}
	}
	// next takes the next group off order and makes its plan (narrowed to the post's time
	// once one was found incomplete); ok false: none to search (a failed lookup is noted).
	// wait false: only a group whose turn is certain now, else none.
	lastIndex := -1 // the group of the plan next gave out last
	next := func(wait bool) (plan Plan, last, ok bool, err error) {
		if len(order) == 0 {
			return plan, false, false, nil
		}
		i := order[0]
		if !cacheOrder {
			if wait {
				if i, err = pick(order); err != nil {
					return plan, false, false, err
				}
			} else if i, ok = pickOnce(order); !ok {
				return plan, false, false, nil
			}
		} else if !wait && !isReady(i) {
			return plan, false, false, nil // (the cache's order: its lookup is not done yet)
		}
		for k, j := range order {
			if j == i {
				order = append(order[:k:k], order[k+1:]...)
				break
			}
		}
		pp, err := planOf(i)
		if err != nil {
			return plan, false, false, err
		}
		plan = *pp
		if plan.err != nil {
			logf("%s: %v", plan.Group, plan.err)
			rmu.Lock()
			out.Groups = append(out.Groups, GroupResult{Plan: plan, Err: plan.err})
			rmu.Unlock()
			return plan, false, false, nil
		}
		narrow(append([]int{i}, order...))
		if narrowed[i] != nil {
			var nw Plan
			select {
			case nw = <-narrowed[i]:
			case <-ctx.Done():
				return plan, false, false, ctx.Err()
			}
			if nw.err == nil {
				rmu.Lock()
				span := postSpan
				rmu.Unlock()
				from, to := span[0].Add(-narrowMargin), span[1].Add(narrowMargin)
				logf("Post found incomplete earlier: searching %s only from %s to %s (%d articles)",
					plan.Group, from.Format(time.DateTime), to.Format(time.DateTime), nw.Size())
				plan = nw
			}
		}
		lastIndex = i
		return plan, len(order) == 0, true, nil
	}
	if (req.ParallelGroups || parallelGroups) && len(order) > 1 {
		sh := shared{
			left: func() int { return len(order) },
			next: func(wait bool) (Plan, int, bool, bool, error) {
				plan, last, ok, err := next(wait)
				return plan, lastIndex, last, ok, err
			},
			run:     run,
			requeue: func(i int) { order = append(order, i) },
			spanKnown: func() bool {
				rmu.Lock()
				defer rmu.Unlock()
				return postSpan != nil
			},
		}
		return findShared(ctx, req.Workers, &out, &rmu, sh)
	}
	for len(order) > 0 {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		plan, last, ok, err := next(true)
		if err != nil {
			return out, err
		}
		if !ok {
			continue
		}
		if _, done := run(ctx, plan, last, nil); done {
			return out, nil
		}
		if ctx.Err() != nil {
			return out, ctx.Err()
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
	o := DateOptions{Group: group, First: r[0], Last: r[1], Workers: req.Workers, Tolerance: dateTolerance,
		MinSpan: req.DateMinSpan, Cache: req.Dates, Cap: req.dateCap, Late: req.dateLate, Watch: req.Watch}
	if req.dateWindow != nil {
		o.Window = func(mn, mx int) { req.dateWindow(group, mn, mx) }
	}
	if req.ExactCenter && center.Equal(req.Center) {
		o.Exact, o.ExactTolerance = center, req.ExactTolerance
		if o.ExactTolerance <= 0 {
			o.ExactTolerance = exactTolerance
		}
	}
	var st DateStats
	o.Stats = &st
	t0 := time.Now()
	// the second start (Also) has a lookup of its own: placed between the points of the
	// other lookups instead, it lay up to 230,000 articles off (measured live 2026-12-27)
	targets := []time.Time{from, to, center}
	also := !req.Also.IsZero() && req.Also.After(from) && req.Also.Before(to)
	if also {
		targets = append(targets, req.Also)
	}
	res, err := Dates(ctx, p, o, targets)
	pl.DateTime = time.Since(t0)
	if req.Detail != nil {
		req.Detail(fmt.Sprintf("dates %s: %s, %d probes (%d checks, %d map), err %v", group,
			time.Since(t0).Round(time.Millisecond), st.Probes, st.Checks, st.Map, err))
		if len(st.Points) > 0 {
			req.Detail(fmt.Sprintf("dates %s: points %s", group, packPoints(st.Points)))
		}
	}
	if err != nil {
		pl.err = fmt.Errorf("finding the search window: %w", err)
		return pl
	}
	pl.First, pl.Last, pl.Center = res[0].Low.Article, res[1].High.Article, interpolate(res[2])
	if also && len(res) > 3 {
		if a := interpolate(res[3]); a > pl.First && a < pl.Last && a != pl.Center {
			pl.Also = a
			pts := slices.Clone(st.Points)
			for _, b := range res {
				pts = append(pts, b.Low, b.High)
			}
			pl.times = risingDates(pts)
		}
	}
	// at the start: the window begins at the group's first article (not said when older
	// articles lie further down, even after a long gap of numbers: they are kept)
	if pl.First <= r[0] {
		pl.AtStart, pl.Whole = true, pl.Last >= r[1]
		pl.Oldest = res[0].Low.Date
		if pl.Oldest.IsZero() {
			pl.Oldest = res[0].High.Date
		}
	}
	if req.Detail != nil && pl.AtStart {
		req.Detail(fmt.Sprintf("%s: the window reaches the oldest article kept (group %d-%d, window from %d, oldest %s, whole %v)",
			group, r[0], r[1], pl.First, pl.Oldest.Format(time.DateTime), pl.Whole))
	}
	lo, hi := res[0].Low.Date, res[1].High.Date
	if hi.IsZero() { // the window reaches the newest article
		hi = time.Now()
	}
	if d := hi.Sub(lo).Seconds(); d > 0 && !lo.IsZero() {
		pl.Rate = float64(pl.Size()) / d
	}
	return pl
}

// risingDates: the points with a date, by article, keeping only those whose dates rise
// (posters' clocks jitter).
func risingDates(pts []DatePoint) []DatePoint {
	sort.Slice(pts, func(i, j int) bool { return pts[i].Article < pts[j].Article })
	var out []DatePoint
	for _, p := range pts {
		if p.Date.IsZero() || (len(out) > 0 && (p.Article == out[len(out)-1].Article || p.Date.Before(out[len(out)-1].Date))) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// coverMargin: kept away from the edges of the spans the local index read whole (a day's
// first articles are dated by the server's points, which may be off by some minutes)
const (
	coverMargin   = 30 * time.Minute
	coverPointGap = 4 * time.Hour // the points around an edge at most this far apart
	coverMinSpan  = 20_000
)

// coveredArticles: the articles of the plan in spans the local index has read whole without
// the header (empty if it cannot place them closely).
func coveredArticles(req FindRequest, plan Plan) (out [][2]int) {
	ci, ok := req.Index.(CoverIndex)
	if !ok || req.Dates == nil {
		return nil
	}
	spans := ci.Covered(plan.Group, req.Header, req.From, req.To)
	if len(spans) == 0 {
		return nil
	}
	pts := risingDates(append(slices.Clone(req.Dates.Points(plan.Group)), plan.times...))
	for _, s := range spans {
		t0, t1 := s[0].Add(coverMargin), s[1].Add(-coverMargin)
		if !t1.After(t0) || pointGap(pts, t0) > coverPointGap || pointGap(pts, t1) > coverPointGap {
			continue
		}
		a, b := max(articleAtTime(pts, t0), plan.First), min(articleAtTime(pts, t1), plan.Last)
		if a > 0 && b-a >= coverMinSpan {
			out = append(out, [2]int{a, b})
		}
	}
	return out
}

// pointGap: how far apart the points around t are (a day if t is outside them).
func pointGap(pts []DatePoint, t time.Time) time.Duration {
	i := sort.Search(len(pts), func(i int) bool { return !pts[i].Date.Before(t) })
	if i == 0 || i == len(pts) {
		return 24 * time.Hour
	}
	return pts[i].Date.Sub(pts[i-1].Date)
}

func spanArticles(rs [][2]int) int {
	n := 0
	for _, r := range rs {
		n += r[1] - r[0] + 1
	}
	return n
}

func anyComplete(nzs []*nzbparser.Nzb) bool {
	for _, nz := range nzs {
		if nzb.Complete(nz) {
			return true
		}
	}
	return false
}

// articleAtTime: the article at time t between the points (rising, by article), interpolated;
// 0 outside them.
func articleAtTime(pts []DatePoint, t time.Time) int {
	i := sort.Search(len(pts), func(i int) bool { return !pts[i].Date.Before(t) })
	if i == len(pts) || (i == 0 && pts[0].Date.After(t)) {
		return 0
	}
	if i == 0 || pts[i].Date.Equal(t) {
		return pts[i].Article
	}
	a, b := pts[i-1], pts[i]
	f := float64(t.Sub(a.Date)) / float64(b.Date.Sub(a.Date))
	return a.Article + int(f*float64(b.Article-a.Article))
}

// dateAt: the time of article n between the points (rising, by article), in Unix seconds.
func dateAt(pts []DatePoint, n int) float64 {
	i := sort.Search(len(pts), func(i int) bool { return pts[i].Article >= n })
	switch {
	case i == 0:
		return float64(pts[0].Date.Unix())
	case i == len(pts):
		return float64(pts[len(pts)-1].Date.Unix())
	}
	a, b := pts[i-1], pts[i]
	f := float64(n-a.Article) / float64(b.Article-a.Article)
	return float64(a.Date.Unix()) + f*float64(b.Date.Unix()-a.Date.Unix())
}

// quantiles: n, p10, p50, p90, p99 and max of request times, for the debug log.
func quantiles(ds []time.Duration) string {
	if len(ds) == 0 {
		return "none"
	}
	x := append([]time.Duration(nil), ds...)
	sort.Slice(x, func(i, j int) bool { return x[i] < x[j] })
	q := func(f float64) time.Duration { return x[min(len(x)-1, int(f*float64(len(x))))].Round(time.Millisecond) }
	return fmt.Sprintf("n %d p10 %s p50 %s p90 %s p99 %s max %s", len(x), q(0.1), q(0.5), q(0.9), q(0.99), x[len(x)-1].Round(time.Millisecond))
}

// packPositions: the article numbers of the hits, sorted, as varint gaps, zlib, base64 (the
// simulator replays a case with them).
func packPositions(hits map[int]string) string {
	ns := make([]int, 0, len(hits))
	for n := range hits {
		ns = append(ns, n)
	}
	sort.Ints(ns)
	var raw []byte
	prev := 0
	for _, n := range ns {
		raw = binary.AppendUvarint(raw, uint64(n-prev))
		prev = n
	}
	var b bytes.Buffer
	z := zlib.NewWriter(&b)
	z.Write(raw)
	z.Close()
	return base64.StdEncoding.EncodeToString(b.Bytes())
}

// packTrace: the requests of a scan by the time they were sent, for the simulator. Per
// request: Kind and Result (a byte each), then varints: ms since the previous request was
// sent, ms to the first line + 1 (0 = none), ms to the end, From - first, To - From, lines;
// zlib, base64.
func packTrace(tr []TraceReq, first int) string {
	tr = slices.Clone(tr)
	sort.SliceStable(tr, func(i, j int) bool { return tr[i].Sent < tr[j].Sent })
	ms := func(d time.Duration) uint64 { return uint64(max(0, d.Milliseconds())) }
	var raw []byte
	var prev time.Duration
	for _, r := range tr {
		raw = append(raw, r.Kind, r.Result)
		raw = binary.AppendUvarint(raw, ms(r.Sent)-min(ms(prev), ms(r.Sent)))
		f := uint64(0)
		if r.First > 0 {
			f = ms(r.First) + 1
		}
		raw = binary.AppendUvarint(raw, f)
		raw = binary.AppendUvarint(raw, ms(r.Done))
		raw = binary.AppendUvarint(raw, uint64(max(0, r.From-first)))
		raw = binary.AppendUvarint(raw, uint64(max(0, r.To-r.From)))
		raw = binary.AppendUvarint(raw, uint64(r.Lines))
		prev = r.Sent
	}
	var b bytes.Buffer
	z := zlib.NewWriter(&b)
	z.Write(raw)
	z.Close()
	return base64.StdEncoding.EncodeToString(b.Bytes())
}

// packPoints: date points by article as varint gaps of the article and zigzag varint
// steps of the Unix time, zlib, base64 (for the same benchmark as packPositions).
func packPoints(pts []DatePoint) string {
	var raw []byte
	prevA, prevT := 0, int64(0)
	for _, p := range pts {
		raw = binary.AppendUvarint(raw, uint64(p.Article-prevA))
		raw = binary.AppendVarint(raw, p.Date.Unix()-prevT)
		prevA, prevT = p.Article, p.Date.Unix()
	}
	var b bytes.Buffer
	z := zlib.NewWriter(&b)
	z.Write(raw)
	z.Close()
	return base64.StdEncoding.EncodeToString(b.Bytes())
}

// interpolate places the date of b between its two probes by their dates (the lookup stops
// up to dateTolerance away from it: starting at Low would start up to that much early).
func interpolate(b Bracket) int {
	lo, hi := b.Low, b.High
	if lo.Date.IsZero() || hi.Date.IsZero() || !hi.Date.After(lo.Date) || hi.Article <= lo.Article ||
		b.Target.Before(lo.Date) || b.Target.After(hi.Date) {
		return lo.Article
	}
	f := float64(b.Target.Sub(lo.Date)) / float64(hi.Date.Sub(lo.Date))
	return lo.Article + int(f*float64(hi.Article-lo.Article))
}

// cacheSizes estimates the window size of the groups idx from the date cache, without asking
// the server (false if the cache cannot estimate every one of them).
func cacheSizes(req FindRequest, ranges [][2]int, idx []int) (map[int]int, bool) {
	out := map[int]int{}
	for _, i := range idx {
		w, ok := cacheWindow(req, req.Groups[i], ranges[i])
		if !ok {
			return nil, false
		}
		out[i] = w[1] - w[0] + 1
	}
	return out, true
}

// cacheWindow estimates the time window of a group from the date cache, widened by a tenth
// on each side and clipped to the group (false if the cache cannot estimate it). A window
// reaching past the newest cached point ends at the newest article.
func cacheWindow(req FindRequest, group string, r [2]int) ([2]int, bool) {
	if req.Dates == nil {
		return [2]int{}, false
	}
	pts := req.Dates.Points(group)
	a, okA := estimateArticle(pts, req.From)
	b, okB := estimateArticle(pts, req.To)
	// the window reaches past the newest cached point, which is recent: up to the newest article
	if nw := newest(pts); okA && !okB && req.To.After(nw) && time.Since(nw) < req.To.Sub(req.From) {
		b, okB = r[1], true
	}
	if !okA || !okB || b < a {
		return [2]int{}, false
	}
	m := (b - a) / 10
	return [2]int{max(r[0], a-m), min(r[1], b+m)}, true
}

// indexPositions returns, for every group whose header index knows the header, the
// remembered article; of several posts with that name the one nearest the date, else the
// newest.
func indexPositions(req FindRequest) map[string]int {
	if req.Index == nil {
		return nil
	}
	out := map[string]int{}
	for _, g := range req.Groups {
		arts := req.Index.Lookup(g, req.Header)
		if len(arts) == 0 {
			continue
		}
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
		out[g] = art
	}
	return out
}

// indexConfirmed reads the subjects within indexCheck articles of a remembered position,
// nearest first, and reports whether the header is there.
func indexConfirmed(ctx context.Context, p *pool.Pool, req FindRequest, group string, art int, r [2]int) (bool, error) {
	lo, hi := max(r[0], art-indexCheck), min(r[1], art+indexCheck)
	var ranges [][2]int
	for a := lo; a <= hi; a += indexCheckChunk {
		ranges = append(ranges, [2]int{a, min(hi, a+indexCheckChunk-1)})
	}
	sort.SliceStable(ranges, func(i, j int) bool {
		return abs((ranges[i][0]+ranges[i][1])/2-art) < abs((ranges[j][0]+ranges[j][1])/2-art)
	})
	m := match.NewMatcher(req.Header)
	o := req.scan
	o.Ranges, o.Workers = ranges, max(1, min(req.Workers, len(ranges)))
	found := false
	_, err := Scan(ctx, o, PoolHeaders(p, group, 20*time.Second), func(_ int, subject []byte) bool {
		found = found || m.Match(subject)
		return found
	})
	return found, err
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

// newest returns the latest date among the points.
func newest(points []DatePoint) time.Time {
	var t time.Time
	for _, p := range points {
		if p.Date.After(t) {
			t = p.Date
		}
	}
	return t
}

func abs(x int) int { return max(x, -x) }

// count writes an article count short: 950, 12.3 k, 2.17 M, 1.4 G.
func count(n int) string {
	f := float64(n)
	switch {
	case n < 1000:
		return fmt.Sprint(n)
	case n < 1_000_000:
		return fmt.Sprintf("%.1f k", f/1e3)
	case n < 1_000_000_000:
		return fmt.Sprintf("%.2f M", f/1e6)
	default:
		return fmt.Sprintf("%.2f G", f/1e9)
	}
}

// scanWatchdog: in the debug log, a scan where nothing was sent, ended or read for this
// long reports its state and ends (longer than a request's stall timeout, 20 s)
const scanWatchdog = 45 * time.Second

// phases is the debug line with the time of each phase of a group's search: the date
// lookup, the first hit (probing and scanning), the last hit (or the post complete), the
// end of the scan, and the overview lines of the post's articles.
func phases(plan Plan, r Result, total time.Duration) string {
	d := func(t time.Duration) string { return t.Round(10 * time.Millisecond).String() }
	var b strings.Builder
	fmt.Fprintf(&b, "phases %s: dates ", plan.Group)
	if plan.DateTime > 0 {
		b.WriteString(d(plan.DateTime))
	} else {
		b.WriteString("none (cache or local index)")
	}
	if r.ReadToFirst > 0 {
		fmt.Fprintf(&b, "; first hit %s", d(r.FirstAfter))
		if s := r.Subjects; s.ProbeHit > 0 {
			fmt.Fprintf(&b, " (a probe hit after %s)", d(s.ProbeHitAfter))
		}
		fmt.Fprintf(&b, "; last hit %s", d(r.LastHitAfter))
		if r.CompleteAfter > 0 {
			fmt.Fprintf(&b, ", complete at %s", d(r.CompleteAfter))
		}
	} else {
		b.WriteString("; no hit")
	}
	fmt.Fprintf(&b, "; scan ended %s", d(r.SubjectTime))
	if r.ReadToFirst > 0 {
		fmt.Fprintf(&b, " (%s after the last hit)", d(r.SubjectTime-r.LastHitAfter))
	}
	fmt.Fprintf(&b, "; overviews of the post %s; group %s", d(r.OverviewTime), d(total))
	return b.String()
}

// restartSize: a scan of more articles than this that found nothing yet is started again in
// the narrower window once another group shows when the post was made (the fork's 87fa7ed;
// a variable for tests)
var restartSize = 1_000_000

// shared: what findShared needs of Find
type shared struct {
	left func() int
	// next: the next group's plan and index (ok false: none now)
	next func(wait bool) (plan Plan, i int, last, ok bool, err error)
	run  func(context.Context, Plan, bool, *ShareLane) (GroupResult, bool)
	// requeue puts a group back to be searched again (in the narrower window)
	requeue func(i int)
	// spanKnown: a group found the post incomplete, so its time is known
	spanKnown func() bool
}

// findShared searches the groups sh.next gives at the same time, sharing workers
// connections (ConnShare): the next group starts when the running ones leave connections
// spare; a group that finds the whole post (run says done) stops the others. Once the
// post's time is known (found incomplete), a large scan that found nothing yet stops and is
// searched again in the narrower window: it can only be there.
func findShared(ctx context.Context, workers int, out *FindResult, rmu *sync.Mutex, sh shared) (FindResult, error) {
	share := NewConnShare(workers)
	type scan struct {
		i         int
		size      int
		lane      *ShareLane
		cancel    context.CancelFunc
		restarted bool
	}
	type ended struct {
		sc   *scan
		done bool
	}
	endc := make(chan ended)
	running := map[*scan]bool{}
	stopAll := func() {
		for sc := range running {
			sc.cancel()
		}
		for range running {
			<-endc
		}
		clear(running)
	}
	spanSeen := false
	start := func(plan Plan, i int, last bool) {
		lane := share.Lane()
		share.SetMore(sh.left() > 0)
		rctx, cancel := context.WithCancel(ctx)
		sc := &scan{i: i, size: plan.Size(), lane: lane, cancel: cancel}
		running[sc] = true
		go func() {
			_, done := sh.run(rctx, plan, last, lane)
			lane.End()
			endc <- ended{sc, done}
		}()
	}
	snapshot := func() FindResult {
		rmu.Lock()
		defer rmu.Unlock()
		return *out
	}
	for {
		if ctx.Err() != nil {
			stopAll()
			return snapshot(), ctx.Err()
		}
		if len(running) == 0 || sh.left() > 0 && share.Spare() {
			if sh.left() == 0 {
				return snapshot(), nil
			}
			plan, i, last, ok, err := sh.next(len(running) == 0)
			if err != nil {
				stopAll()
				return snapshot(), err
			}
			if ok {
				start(plan, i, last && len(running) == 0)
				continue
			}
			if len(running) == 0 {
				continue // (a failed lookup: the next one)
			}
		}
		select {
		case e := <-endc:
			delete(running, e.sc)
			e.sc.cancel()
			if e.done {
				stopAll()
				return snapshot(), nil
			}
			if e.sc.restarted {
				sh.requeue(e.sc.i)
				continue
			}
			if !spanSeen && sh.spanKnown() {
				spanSeen = true
				for sc := range running {
					if sc.size > restartSize && !sc.lane.Hit() {
						sc.restarted = true
						sc.cancel()
					}
				}
			}
		case <-time.After(4 * shareGate):
		case <-ctx.Done():
		}
	}
}
