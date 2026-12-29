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
	// Uncounted: the post names no file count ([n/N]); the scan ended once all its files
	// were complete and the articles around them held no other (UncountedFiles)
	Uncounted      bool
	UncountedFiles int
}

// Overview ranges: a new range starts after a gap of more than overviewGap articles or
// when it would span more than overviewSpan (measured on a large provider: 2,000 is fastest).
const (
	overviewGap  = 1000
	overviewSpan = 2000
	// a post without a file count is taken as complete once the articles around its hits,
	// as many again as they span on each side (at least this many), hold no other file
	uncountedMargin = 5_000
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
	// what the scan has read (OnChunk and the sink run under the scan's lock), for a post
	// without a file count
	var readSpans [][2]int
	if req.Skip[1] > 0 {
		readSpans = addRange(readSpans, req.Skip[0], req.Skip[1])
	}
	for _, r := range req.SkipAlso {
		readSpans = addRange(readSpans, r[0], r[1])
	}
	hitMin, hitMax := 0, 0
	for n := range req.Known {
		hitMin, hitMax = minPos(hitMin, n), max(hitMax, n)
	}
	o.OnChunk = func(a, b int) {
		readSpans = addRange(readSpans, a, b)
		if w != nil {
			w.ScanRead(req.Group, a, b)
		}
	}
	// uncountedDone: all files of a post without a file count are complete, and the
	// articles around them have been read
	_, uncountedReady := seen.Uncounted()
	uncountedDone := func() bool {
		if !uncountedReady || hitMin == 0 {
			return false
		}
		margin := max(hitMax-hitMin+1, uncountedMargin)
		lo, hi := max(req.First, hitMin-margin), min(req.Last, hitMax+margin)
		for _, r := range readSpans {
			if r[0] <= lo && r[1] >= hi {
				return true
			}
		}
		return false
	}
	if w != nil {
		w.ScanStart(req.Group, req.First, req.Last, req.Center, req.Skip)
		for n := range req.Known {
			w.ScanHit(req.Group, n)
		}
		post(true)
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
			if req.StopWhenComplete && uncountedDone() {
				res.Uncounted, res.UncountedFiles = true, uncountedFiles(seen)
				return true
			}
			return false
		}
		hits[n] = string(subject)
		hitMin, hitMax = minPos(hitMin, n), max(hitMax, n)
		seen.Add(hits[n])
		_, uncountedReady = seen.Uncounted()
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

func uncountedFiles(c *match.Completeness) int {
	n, _ := c.Uncounted()
	return n
}

// minPos: the smaller of a and b, where a = 0 means none yet.
func minPos(a, b int) int {
	if a == 0 {
		return b
	}
	return min(a, b)
}

// addRange adds a..b to the sorted ranges, merging those that touch.
func addRange(rs [][2]int, a, b int) [][2]int {
	i := sort.Search(len(rs), func(i int) bool { return rs[i][1]+1 >= a })
	if i < len(rs) && rs[i][0] <= b+1 {
		rs[i] = [2]int{min(rs[i][0], a), max(rs[i][1], b)}
		j := i + 1
		for j < len(rs) && rs[j][0] <= rs[i][1]+1 {
			rs[i][1] = max(rs[i][1], rs[j][1])
			j++
		}
		return append(rs[:i+1], rs[j:]...)
	}
	rs = append(rs, [2]int{})
	copy(rs[i+1:], rs[i:])
	rs[i] = [2]int{a, b}
	return rs
}
