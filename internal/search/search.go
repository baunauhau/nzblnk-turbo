package search

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/Tensai75/nzbparser"

	"github.com/baunauhau/nzblnk-turbo/internal/match"
	"github.com/baunauhau/nzblnk-turbo/internal/nzb"
	"github.com/baunauhau/nzblnk-turbo/internal/pool"
)

// Request is one search for a header in a range of one group.
type Request struct {
	Group, Header string
	First, Last   int
	Center        int // article at the date of the post (0 = newest first)
	Workers       int // requests at the same time (the pool's connections)
	// StopWhenComplete ends the subject scan once the hits form a complete post.
	StopWhenComplete bool
	// Stall: a request that receives nothing for this long is aborted (default 20 s).
	Stall time.Duration
	// Progress, if set, is called after every hit (under a lock: keep it short).
	Progress func(Progress)
	// ProbeSpacing enables battleship probing with this grid spacing (0 = off).
	ProbeSpacing int
	// ExactCenter: Center is where the post was made (the link gives its exact time), not a
	// guess: most workers scan outward at once, only a few probe the window.
	ExactCenter bool
	// Also (0 = none): a second start, read outward from at the same pace in time as Center
	// (Times: dates by article for that pace; without them the same pace in articles)
	Also  int
	Times []DatePoint
	// Subjects, if set, gets every subject read (for the header index).
	Subjects func(num int, subject []byte)
	// Skip: articles an earlier search of this header has read (zero = none); Known: the
	// hits it found there (article -> subject). Both together let a wider search read only
	// the new part of the range and still build the whole post.
	Skip  [2]int
	Known map[int]string
	// SkipAlso: articles not to read either (the parts of the window the local index has
	// read whole without the post)
	SkipAlso [][2]int
	// Watch, if set, sees the scan (for a live display)
	Watch Watcher
	// tuning for tests
	scan ScanOptions
}

// Progress of a running search.
type Progress struct {
	Hits, Files, TotalFiles int
	Complete                bool
}

// Result of a search.
type Result struct {
	NZBs           []*nzbparser.Nzb
	Hits           int
	Subjects       ScanStats
	Overviews      ScanStats
	SubjectTime    time.Duration
	OverviewTime   time.Duration
	OverviewRanges int
	// what the scan read before the first hit and before the post was complete (lines of
	// the outward scan; probes not counted), when, and where the hits lie: how good the
	// order of the search was, apart from how fast the server answered
	ReadToFirst, ReadToComplete int
	FirstAfter, CompleteAfter   time.Duration
	HitLow, HitHigh             int
	// Matched: every hit (article -> subject), Known included
	Matched map[int]string
}

// Overview ranges: a new range starts after a gap of more than overviewGap articles or
// when it would span more than overviewSpan (measured on a large provider: 2,000 is fastest).
const (
	overviewGap  = 1000
	overviewSpan = 2000
)

// Search reads the subjects of the range, outward from Center, until the post is complete
// (or the range is read), then the overview lines of the hits, and builds the NZBs.
func Search(ctx context.Context, p *pool.Pool, req Request) (res Result, err error) {
	if req.Stall <= 0 {
		req.Stall = 20 * time.Second
	}
	m := match.NewMatcher(req.Header)
	seen := match.NewCompleteness()
	hits := map[int]string{}
	for n, subj := range req.Known {
		hits[n] = subj
		seen.Add(subj)
	}
	o := req.scan
	o.First, o.Last, o.Center, o.Workers, o.Skip, o.SkipAlso = req.First, req.Last, req.Center, req.Workers, req.Skip, req.SkipAlso
	if a, c := req.Also, req.Center; a > 0 && c > 0 && a != c {
		pos := func(n int) float64 { return float64(n) }
		if len(req.Times) >= 2 {
			pts := req.Times
			pos = func(n int) float64 { return dateAt(pts, n) }
		}
		pa, pc := pos(a), pos(c)
		o.Rank = func(lo, hi int) float64 {
			m := pos((lo + hi) / 2)
			return math.Min(math.Abs(m-pc), math.Abs(m-pa))
		}
		o.IsHit = func(n int) bool { _, ok := hits[n]; return ok } // (the sink just put it there)
	}
	if req.ProbeSpacing > 0 {
		center := req.Center
		if center <= 0 || center > req.Last {
			center = req.Last
		}
		o.Probes, o.ProbeCoarse = ProbeGrid(center, req.First, req.Last, req.ProbeSpacing, 5_000, 40_000)
		if req.ExactCenter {
			o.ProbeCoarse = 0
		}
		o.Probe = m.Match
	}
	w := req.Watch
	var shown time.Time // the files last shown
	post := func(force bool) {
		if w != nil && (force || time.Since(shown) > 100*time.Millisecond) {
			shown = time.Now()
			files, total := seen.Files()
			w.ScanPost(req.Group, files, total)
		}
	}
	if w != nil {
		w.ScanStart(req.Group, req.First, req.Last, req.Center, req.Skip)
		for n := range req.Known {
			w.ScanHit(req.Group, n)
		}
		post(true)
		o.OnChunk = func(a, b int) { w.ScanRead(req.Group, a, b) }
		o.OnProbe = func(a, b, hit int) { w.ScanSample(req.Group, a, b, hit) }
		defer func() { post(true); w.ScanDone(req.Group, err) }()
	}
	t0 := time.Now()
	read := 0
	st, err := Scan(ctx, o, PoolHeaders(p, req.Group, req.Stall), func(n int, subject []byte) bool {
		read++
		if req.Subjects != nil {
			req.Subjects(n, subject)
		}
		if !m.Match(subject) {
			return false
		}
		hits[n] = string(subject)
		seen.Add(hits[n])
		complete := seen.Complete()
		if res.ReadToFirst == 0 {
			res.ReadToFirst, res.FirstAfter, res.HitLow, res.HitHigh = read, time.Since(t0), n, n
		}
		res.HitLow, res.HitHigh = min(res.HitLow, n), max(res.HitHigh, n)
		if complete && res.ReadToComplete == 0 {
			res.ReadToComplete, res.CompleteAfter = read, time.Since(t0)
		}
		if w != nil {
			w.ScanHit(req.Group, n)
			post(complete)
		}
		if req.Progress != nil {
			f, tf := seen.Progress()
			req.Progress(Progress{Hits: len(hits), Files: f, TotalFiles: tf, Complete: complete})
		}
		return req.StopWhenComplete && complete
	})
	res.Subjects, res.SubjectTime, res.Hits, res.Matched = st, time.Since(t0), len(hits), hits
	if err != nil || len(hits) == 0 {
		return res, err
	}

	ranges := hitRanges(hits)
	res.OverviewRanges = len(ranges)
	if w != nil {
		w.ScanNote(req.Group, fmt.Sprintf("details of %d hits", len(hits)))
	}
	b := nzb.NewBuilder(req.Group, req.Header)
	o = req.scan
	o.Ranges, o.Workers = ranges, req.Workers
	t1 := time.Now()
	res.Overviews, err = Scan(ctx, o, PoolOverview(p, req.Group, req.Stall), func(n int, line []byte) bool {
		if _, ok := hits[n]; ok {
			b.Add(string(line))
		}
		return false
	})
	res.OverviewTime = time.Since(t1)
	if err != nil {
		return res, err
	}
	res.NZBs = b.NZBs()
	return res, nil
}

// hitRanges groups the hit articles into ranges for the overview requests.
func hitRanges(hits map[int]string) [][2]int {
	nums := make([]int, 0, len(hits))
	for n := range hits {
		nums = append(nums, n)
	}
	sort.Ints(nums)
	var out [][2]int
	lo, prev := nums[0], nums[0]
	for _, n := range nums[1:] {
		if n-prev > overviewGap || n-lo >= overviewSpan {
			out = append(out, [2]int{lo, prev})
			lo = n
		}
		prev = n
	}
	return append(out, [2]int{lo, prev})
}
