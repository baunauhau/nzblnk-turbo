package search

// Dates: date -> article number for several dates at once, with few round trips.
//
// A probe reads the Date header of 20 articles (XHDR Date) and takes their median: posters
// set the dates, so they scatter (clock skew, long uploads). Probes of one round run in
// parallel on separate connections, with hedging (a probe that has not answered after
// 1.5 s is sent again on another connection).
//
//   round 1: both ends of the group, plus
//            - with cached points around a date: those points (checked again) and probes
//              interpolated between them
//            - otherwise galloping from the newest article (1k, 4k, 16k, ... back), which
//              brackets every date without knowing the posting rate; for a date older
//              than a year also the remaining connections spread evenly over the
//              group, so it starts in a bracket of a few percent of the group instead
//              of most of it
//   round 2+: probes inside each bracket (all connections shared among the brackets),
//            clustered around the interpolated position and a few spread evenly, so a
//            burst or gap of posts still narrows the bracket
//
// Every round waits for its slowest probe (old articles: 1-5 s), so few rounds matter
// more than few probes.
//
// A date is found once its bracket spans at most MinSpan articles or Tolerance of time.

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/nzb"
	"github.com/baunauhau/nzblnk-turbo/internal/pool"
)

// DatePoint is the median date of the articles around an article number. Article numbers
// never change on a server, so a point stays valid until the article expires.
type DatePoint struct {
	Article int
	Date    time.Time
}

// DateCache keeps date points per group between searches. Dates only uses them to place
// its first probes and checks every point it relies on, so a stale entry costs time,
// never a wrong result.
type DateCache interface {
	Points(group string) []DatePoint // any order
	Add(group string, points []DatePoint)
}

// Bracket is the result for one date: Low is the last probe before it, High the first at
// or after it (a zero Date means an end of the group without a probe date).
type Bracket struct {
	Target    time.Time
	Low, High DatePoint
	FromCache bool // the first round started from cached points
}

// DateOptions configures Dates.
type DateOptions struct {
	Group       string
	First, Last int           // the group's article range
	Workers     int           // probes at the same time
	Tolerance   time.Duration // default 5 min
	MinSpan     int           // default 5,000 articles (one scan chunk)
	Cache       DateCache     // optional
	Stall       time.Duration // default 20 s
	// Rounds, if set, is called after every round with the probes so far.
	Rounds func(round, probes int)
	// tuning for tests
	hedgeAfter time.Duration
	Now        func() time.Time // nil = time.Now
}

func (o DateOptions) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

// oldDate: from this age on a date gets the evenly spread probes of round 1.
const oldDate = 365 * 24 * time.Hour

func hasOld(targets []time.Time, now time.Time) bool {
	for _, t := range targets {
		if now.Sub(t) > oldDate {
			return true
		}
	}
	return false
}

const (
	probeWindow = 20 // articles per probe
	maxRounds   = 12
)

// ErrNoDates: no probe returned a date.
var ErrNoDates = errors.New("search: no article dates found")

// Dates finds the article brackets for all targets.
func Dates(ctx context.Context, p *pool.Pool, o DateOptions, targets []time.Time) ([]Bracket, error) {
	if len(targets) == 0 || o.First > o.Last {
		return nil, nil
	}
	if o.Tolerance <= 0 {
		o.Tolerance = 5 * time.Minute
	}
	if o.MinSpan <= 0 {
		o.MinSpan = 5000
	}
	o.MinSpan = max(o.MinSpan, probeWindow)
	if o.Stall <= 0 {
		o.Stall = 20 * time.Second
	}
	if o.hedgeAfter <= 0 {
		o.hedgeAfter = 1500 * time.Millisecond
	}
	o.Workers = max(1, o.Workers)
	first, last := o.First, o.Last
	known := map[int]time.Time{}
	probes := 0
	fetch := PoolHeader(p, o.Group, "Date", o.Stall)

	probe := func(nums []int) error {
		ws := probeWindows(nums, first, last, known)
		if len(ws) == 0 {
			return nil
		}
		probes += len(ws)
		dates := make([][]time.Time, len(ws))
		ranges := make([][2]int, len(ws))
		for i, w := range ws {
			ranges[i] = [2]int{w.a, w.b}
		}
		_, err := Scan(ctx, ScanOptions{Ranges: ranges, Workers: o.Workers, HedgeAfter: o.hedgeAfter,
			IdleHedge: o.hedgeAfter, MaxCopies: 3}, fetch, func(n int, v []byte) bool {
			i := sort.Search(len(ws), func(i int) bool { return ws[i].b >= n })
			if i < len(ws) && n >= ws[i].a {
				if d, err := nzb.ParseDate(string(v)); err == nil {
					dates[i] = append(dates[i], d)
				}
			}
			return false
		})
		for i, w := range ws {
			if ds := dates[i]; len(ds) > 0 {
				sort.Slice(ds, func(a, b int) bool { return ds[a].Before(ds[b]) })
				known[w.n] = ds[len(ds)/2]
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}

	// round 1
	nums := []int{first, max(first, last-probeWindow)}
	fromCache := make([]bool, len(targets))
	gallop := o.Cache == nil
	if o.Cache != nil {
		lo, hi := cachedNeighbours(o.Cache.Points(o.Group), first, last, targets)
		type pair struct{ lo, hi DatePoint }
		byRange := map[pair][]time.Time{}
		for i, t := range targets {
			if lo[i].Article == 0 || hi[i].Article == 0 {
				gallop = true
				continue
			}
			fromCache[i] = true
			k := pair{lo[i], hi[i]}
			byRange[k] = append(byRange[k], t)
		}
		if len(byRange) > 0 {
			k := max(3, o.Workers/len(byRange))
			for r, ts := range byRange {
				nums = append(nums, r.lo.Article, r.hi.Article)
				nums = append(nums, bracketProbes(r.lo.Article, r.hi.Article, r.lo.Date, r.hi.Date, ts, k, o.MinSpan)...)
			}
		}
	}
	if gallop {
		for d := 1000; d < last-first; d *= 4 {
			nums = append(nums, last-d)
		}
		// only for an old date: the probes land in the oldest parts of the group, which
		// the server answers slowest, and a recent date is bracketed by galloping alone
		if spread := o.Workers - len(nums); spread > 0 && hasOld(targets, o.now()) {
			step := float64(last-first) / float64(spread+1)
			for j := 1; j <= spread; j++ {
				nums = append(nums, first+int(step*float64(j)))
			}
		}
	}
	if err := probe(nums); err != nil && (len(known) == 0 || ctx.Err() != nil) {
		return nil, err
	}
	if len(known) == 0 {
		return nil, ErrNoDates
	}
	if o.Rounds != nil {
		o.Rounds(1, probes)
	}
	if o.Cache != nil {
		defer func() {
			pts := make([]DatePoint, 0, len(known))
			for n, d := range known {
				pts = append(pts, DatePoint{n, d})
			}
			o.Cache.Add(o.Group, pts)
		}()
	}

	bracket := func(t time.Time) (int, int) {
		keys := make([]int, 0, len(known))
		for n := range known {
			keys = append(keys, n)
		}
		sort.Ints(keys)
		lo, hi := first, last
		for _, n := range keys { // the first probe at or after t bounds it above
			if !known[n].Before(t) {
				hi = n
				break
			}
			lo = n
		}
		return lo, hi
	}
	done := make([]bool, len(targets))
	for round := 2; round <= maxRounds; round++ {
		type open struct {
			lo, hi  int
			targets []time.Time
		}
		var brackets []*open
		byRange := map[[2]int]*open{}
		for i, t := range targets {
			if done[i] {
				continue
			}
			lo, hi := bracket(t)
			dlo, okLo := known[lo]
			dhi, okHi := known[hi]
			if hi-lo <= o.MinSpan || (okLo && okHi && dhi.Sub(dlo) <= o.Tolerance) ||
				(lo == first && okLo && !dlo.Before(t)) || (hi == last && okHi && dhi.Before(t)) {
				done[i] = true
				continue
			}
			b := byRange[[2]int{lo, hi}]
			if b == nil {
				b = &open{lo: lo, hi: hi}
				byRange[[2]int{lo, hi}] = b
				brackets = append(brackets, b)
			}
			b.targets = append(b.targets, t)
		}
		if len(brackets) == 0 {
			break
		}
		k := max(3, o.Workers/len(brackets))
		var next []int
		for _, b := range brackets {
			next = append(next, bracketProbes(b.lo, b.hi, known[b.lo], known[b.hi], b.targets, k, o.MinSpan)...)
		}
		before := len(known)
		if err := probe(next); err != nil && ctx.Err() != nil {
			return nil, err
		}
		if o.Rounds != nil {
			o.Rounds(round, probes)
		}
		if len(known) == before {
			break // nothing new (gaps or failing probes): keep the brackets we have
		}
	}

	out := make([]Bracket, len(targets))
	for i, t := range targets {
		lo, hi := bracket(t)
		out[i] = Bracket{Target: t, Low: DatePoint{lo, known[lo]}, High: DatePoint{hi, known[hi]}, FromCache: fromCache[i]}
	}
	return out, nil
}

type window struct{ n, a, b int } // probe n reads a..b

// probeWindows returns the windows of the probes not yet known, sorted and not
// overlapping (a probe whose window overlaps an earlier one adds nothing).
func probeWindows(nums []int, first, last int, known map[int]time.Time) []window {
	sort.Ints(nums)
	var out []window
	for _, n := range nums {
		if _, ok := known[n]; ok || n < first || n > last {
			continue
		}
		a := max(first, n-probeWindow/2)
		b := min(a+probeWindow-1, last)
		if len(out) > 0 && a <= out[len(out)-1].b {
			continue
		}
		out = append(out, window{n, a, b})
	}
	return out
}

// bracketProbes places k probes inside lo..hi. Where both ends have a date, the position of
// each target is estimated by linear interpolation (posting rates change slowly) and most
// probes are clustered around the estimates; the rest are spread evenly, so a bad estimate
// (a gap, a burst of posts) still narrows the bracket at least (u+1)-fold.
func bracketProbes(lo, hi int, dlo, dhi time.Time, targets []time.Time, k, minSpan int) []int {
	span := hi - lo
	seen := map[int]bool{}
	var out []int
	add := func(n int) {
		if n > lo && n < hi && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	interpolate := !dlo.IsZero() && !dhi.IsZero() && dhi.After(dlo)
	u := k
	if interpolate {
		u = max(2, k/3)
	}
	step := float64(span) / float64(u+1)
	for j := 1; j <= u; j++ {
		add(lo + int(step*float64(j)))
	}
	if !interpolate {
		return out
	}
	per := max(1, (k-u)/len(targets))
	// cluster width: an eighth of the bracket, but probes at least minSpan/2 apart
	gap := max(float64(minSpan)/2, float64(span)/8/float64(per))
	for _, t := range targets {
		f := min(1, max(0, float64(t.Sub(dlo))/float64(dhi.Sub(dlo))))
		g := float64(lo) + f*float64(span)
		for j := range per {
			off := 0.0
			if per > 1 {
				off = (float64(j) - float64(per-1)/2) * gap
			}
			add(int(g + off))
		}
	}
	return out
}

// cachedNeighbours returns, per target, the cached points just before and at/after it
// (zero if there is none on that side).
func cachedNeighbours(points []DatePoint, first, last int, targets []time.Time) (lo, hi []DatePoint) {
	var pts []DatePoint
	for _, p := range points {
		if p.Article > first && p.Article < last && !p.Date.IsZero() {
			pts = append(pts, p)
		}
	}
	sort.Slice(pts, func(i, j int) bool { return pts[i].Article < pts[j].Article })
	lo, hi = make([]DatePoint, len(targets)), make([]DatePoint, len(targets))
	for i, t := range targets {
		for _, p := range pts { // the same rule as bracket: the first point at/after t
			if !p.Date.Before(t) {
				hi[i] = p
				break
			}
			lo[i] = p
		}
	}
	return lo, hi
}
