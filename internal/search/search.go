package search

import (
	"bytes"
	"context"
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
	"github.com/baunauhau/nzblnk-turbo/internal/par2"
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
	// AfterCenter: the post begins at Center or after it (the local index saw its first
	// name then): the scan reads backwards at a quarter of the pace (Center is an estimate
	// from dates) and the margin before a post without a file count is the least.
	// AfterSlack articles before Center are still read at full pace, outward from Center as
	// the articles after it: the minute the index keeps and the date lookup place the
	// post's first article up to ~2 minutes late (measured 2026-12-30).
	AfterCenter bool
	AfterSlack  int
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
	// ScanXover: scan chunks read as overview lines (ScanOptions.xover, replays only)
	ScanXover int
	// EarlyRanges, EarlyLines: overview ranges (and their lines) read while the subject scan
	// still ran, for files already complete
	EarlyRanges, EarlyLines int
	// Uncounted: the post names no file count ([n/N]); the scan ended once all its files
	// were complete and the articles around them held no other (UncountedFiles)
	Uncounted      bool
	UncountedFiles int
	// Par2: what came of the post's PAR2 index file ("" = none read); Par2Listed: all the
	// files it lists were complete
	Par2       string
	Par2Listed bool
	// what the scan read before the first hit and before the post was complete (lines of
	// the outward scan; probes not counted), when, and where the hits lie: how good the
	// order of the search was, apart from how fast the server answered
	ReadToFirst, ReadToComplete int
	FirstAfter, CompleteAfter   time.Duration
	LastHitAfter                time.Duration // when the scan's last hit came
	HitLow, HitHigh             int
	// Matched: every hit (article -> subject), Known included
	Matched map[int]string
}

// Overview ranges: a new range starts after a gap of more than overviewGap articles or
// when it would span more than overviewSpan (measured on a large provider: 2,000 is fastest).
const (
	overviewGap  = 1000
	overviewSpan = 2000
	// a post without a file count is taken as complete once the articles around its hits,
	// a quarter of what they span on each side (at least uncountedMargin), hold no other
	// file: the files of a post go up one after another, so a quarter of the whole upload
	// without one of them is its end (as much again as the span read three times the
	// post: minutes on a busy group, with every file already there)
	uncountedMargin = 5_000
	uncountedShare  = 4
	// with all the files its PAR2 index file lists complete, a sixteenth of the span on
	// each side (the recovery volumes it does not list are posted with them)
	listedShare = 16
	// backPace: with AfterCenter, a chunk before Center ranks as if this many times as far
	backPace = 4
	// a PAR2 index file is read if it has at most this many segments, each at most this long
	par2MaxSegments = 8
	par2MaxBytes    = 4 << 20
	// copies of each overview range after the scan, at once, for idle connections
	// (ScanOptions.EagerCopies)
	overviewCopies = 3
	// fewer overview ranges than connections are split for the idle ones, down to this
	// many articles a piece: an overview request costs about the same from 250 to 2,000
	// lines, and the small ones have the shorter tail (measured live 29.12.2026: p90
	// 2.9 s at 250 lines, 5.7 s at 2,000, max 5.3 against 12.5 s)
	overviewPiece = 250
	// how often the early overview reads look for settled ranges (when none is queued)
	sidePlanEvery = 50 * time.Millisecond
)

// Search reads the subjects of the range, outward from Center, until the post is complete
// (or the range is read), then the overview lines of the hits, and builds the NZBs.
func Search(ctx context.Context, p *pool.Pool, req Request) (res Result, err error) {
	if req.Stall <= 0 {
		req.Stall = 20 * time.Second
		if req.scan.stall > 0 {
			req.Stall = req.scan.stall
		}
	}
	m := match.NewMatcher(req.Header)
	seen := match.NewCompleteness()
	hits := map[int]string{}
	for n, subj := range req.Known {
		hits[n] = subj
		seen.Add(subj)
	}
	o := req.scan
	if o.xover == "" {
		o.xover = benchXover
	}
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
	if c, slack := req.Center, max(req.AfterSlack, 0); req.AfterCenter && o.Rank == nil && c > 0 {
		// outward from Center at full pace, AfterSlack articles back as well; before that at
		// a quarter of the pace. (Not from Center-AfterSlack on: on a busy group 3 minutes
		// are 600,000 articles, all read before the post right after Center, live 2026-12-30.)
		o.Rank = func(lo, hi int) float64 {
			switch d := (lo+hi)/2 - c; {
			case d >= 0:
				return float64(d)
			case -d <= slack:
				return float64(-d)
			default:
				return float64(slack) + float64(-d-slack)*backPace
			}
		}
	}
	if req.ProbeSpacing > 0 {
		center := req.Center
		if center <= 0 || center > req.Last {
			center = req.Last
		}
		o.Probes, o.ProbeCoarse = ProbeGrid(center, req.First, req.Last, req.ProbeSpacing, 5_000, 40_000)
		if req.ExactCenter {
			o.ProbeCoarse = 0
		} else {
			// a guessed time: after the coarse grid half the connections go on probing (a
			// fifth before 2027-01-02: a narrow post between the coarse probes was found by
			// the finer grid only after the others had read far; monkey-turbo 2cfd29e). With
			// an exact time the others read at the start point: the default fifth
			o.KeepProbing = max(4, req.Workers/2)
		}
		o.Probe = m.Match
	}
	w := req.Watch
	// what the scan has read (under the scan's lock): for the early overview reads and a
	// post without a file count
	var readSpans [][2]int
	if req.Skip[1] > 0 {
		readSpans = addRange(readSpans, req.Skip[0], req.Skip[1])
	}
	for _, r := range req.SkipAlso {
		readSpans = addRange(readSpans, r[0], r[1])
	}
	// The post's details (the overview lines of its articles: message-ids, sizes) are read
	// while the scan goes on. A range of hits (hitRanges) whose surroundings, overviewGap
	// on each side, the scan has read takes no other hit any more: it is the range the read
	// after the scan would ask for. Free connections read such ranges before a new chunk
	// (ScanOptions.Side), at most sideMax at once while new chunks are left, all of them
	// when none is. What no early range held is read after the scan.
	b := nzb.NewBuilder(req.Group, req.Header)
	ov := PoolOverview(p, req.Group, req.Stall)
	var dmu sync.Mutex      // added, queue, sideRunning; taken inside the scan's lock, never the other way round
	added := map[int]bool{} // articles whose overview line the builder has
	var queue [][2]int      // early ranges not started yet
	sideRunning := 0
	sideMax := o.sideMax
	if sideMax <= 0 {
		sideMax = max(1, req.Workers/4)
	}
	unq := map[int]string{} // hits in no early range yet (under the scan's lock)
	var xs xoverState
	nearHit := xs.add
	var planned time.Time // (under the scan's lock)
	settled := func(a, b int) bool {
		lo, hi := max(req.First, a-overviewGap), min(req.Last, b+overviewGap)
		i := sort.Search(len(readSpans), func(i int) bool { return readSpans[i][1] >= hi })
		return i < len(readSpans) && readSpans[i][0] <= lo
	}
	plan := func() { // the settled ranges into the queue (under the scan's lock and dmu)
		for _, r := range hitRanges(unq) {
			if !settled(r[0], r[1]) {
				continue
			}
			queue = append(queue, r)
			for n := range unq {
				if n >= r[0] && n <= r[1] {
					delete(unq, n)
				}
			}
			if w != nil {
				w.LoadQueued(req.Group, r[0], r[1])
			}
		}
	}
	detailSink := func(n int, line []byte) { // an overview line (takes dmu)
		dmu.Lock()
		defer dmu.Unlock()
		if !added[n] && b.Add(string(line)) {
			added[n] = true
		}
	}
	if !o.noSide {
		o.Side = func(idle bool) func(context.Context) {
			dmu.Lock()
			defer dmu.Unlock()
			if !idle && sideRunning >= sideMax {
				return nil
			}
			if len(queue) == 0 && len(unq) > 0 && time.Since(planned) >= sidePlanEvery {
				planned = time.Now()
				plan()
			}
			if len(queue) == 0 {
				return nil
			}
			r := queue[0]
			queue = queue[1:]
			sideRunning++
			return func(ctx context.Context) {
				lines := 0
				err := ov(ctx, r[0], r[1], func(n int, line []byte) { lines++; detailSink(n, line) })
				dmu.Lock()
				sideRunning--
				res.EarlyRanges++
				res.EarlyLines += lines
				dmu.Unlock()
				if err == nil && w != nil {
					w.LoadRead(req.Group, r[0], r[1])
				}
			}
		}
	}
	for n, subj := range req.Known {
		unq[n] = subj
	}
	var shown time.Time // the files last shown
	post := func(force bool) {
		if w != nil && (force || time.Since(shown) > 100*time.Millisecond) {
			shown = time.Now()
			files, total := seen.Files()
			w.ScanPost(req.Group, files, total)
		}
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
	// a post without a file count: its PAR2 index file (read as soon as all its segments
	// are seen) lists its files; once they are complete, a narrower margin is enough
	var (
		pmu        sync.Mutex
		listed     []string // the files the PAR2 index file names (nil = not read)
		listNew    atomic.Bool
		listedOK   bool // all listed files complete
		par2Name   string
		par2Segs   = map[int]int{}
		par2Start  bool
		par2Wait   sync.WaitGroup
		pctx, pend = context.WithCancel(ctx)
		par2Note   string
	)
	defer func() {
		pend()
		par2Wait.Wait()
		res.Par2, res.Par2Listed = par2Note, listedOK
		if listed != nil {
			s, d := seen.ListedSeen(listed)
			res.Par2 += fmt.Sprintf("; %d of them in the subjects, %d complete", s, d)
		}
	}()
	body := PoolBody(p, req.Group, req.Stall, par2MaxBytes)
	readPar2 := func(segs []int) {
		defer par2Wait.Done()
		t := time.Now()
		var data []byte
		for _, n := range segs {
			lines, ok, err := body(pctx, n)
			if err != nil || !ok {
				par2Note = (fmt.Sprintf("PAR2 index file not read (article %d): %v", n, err))
				return
			}
			part, begin, err := par2.YEnc(lines)
			if err != nil || begin > int64(len(data)) {
				par2Note = (fmt.Sprintf("PAR2 index file not read (article %d): %v", n, err))
				return
			}
			data = append(data[:begin], part...)
		}
		files, err := par2.Files(data)
		if err != nil {
			par2Note = (fmt.Sprintf("PAR2 index file %s: %v", par2Name, err))
			return
		}
		names := make([]string, len(files))
		for i, f := range files {
			names[i] = f.Name
		}
		pmu.Lock()
		listed = names
		pmu.Unlock()
		listNew.Store(true)
		par2Note = (fmt.Sprintf("PAR2 index file lists %d files (read in %s)", len(names), time.Since(t).Round(time.Millisecond)))
	}
	// uncountedReady: all files of a post without a file count are complete (and those its
	// PAR2 index file lists, when it was read and its names match the subjects)
	uncountedReady := false
	setReady := func() {
		_, all := seen.Uncounted()
		pmu.Lock()
		l := listed
		pmu.Unlock()
		known, ok := seen.Listed(l)
		if l != nil && !known && seen.ListedByCount(len(l)) { // names obfuscated: as many files
			known, ok = true, true
		}
		listedOK = all && known && ok
		uncountedReady = all && (!known || ok)
	}
	// before: the margin before the post's first hit (the least when the post begins
	// after Center)
	before := func(margin int) int {
		if req.AfterCenter {
			return min(margin, uncountedMargin)
		}
		return margin
	}
	uncountedMarginNow := func() int {
		if listedOK {
			return max((hitMax-hitMin+1)/listedShare, uncountedMargin)
		}
		return max((hitMax-hitMin+1)/uncountedShare, uncountedMargin)
	}
	// uncountedDone: all files of a post without a file count are complete, and the
	// articles around them have been read
	uncountedDone := func() bool {
		if listNew.Swap(false) {
			setReady()
		}
		if !uncountedReady || hitMin == 0 {
			return false
		}
		margin := uncountedMarginNow()
		lo, hi := max(req.First, hitMin-before(margin)), min(req.Last, hitMax+margin)
		for _, r := range readSpans {
			if r[0] <= lo && r[1] >= hi {
				return true
			}
		}
		return false
	}
	if o.IsHit == nil {
		o.IsHit = func(n int) bool { _, ok := hits[n]; return ok }
	}
	// a range the server gave up on near the post's hits is read again: a segment lost
	// there would leave the post incomplete
	o.Needed = func(first, last int) bool {
		if hitMin == 0 {
			return false
		}
		margin := max((hitMax-hitMin+1)/uncountedShare, uncountedMargin)
		return last >= hitMin-margin && first <= hitMax+margin
	}
	// a post without a file count whose files are complete: the scan fills the articles
	// around them first, then the search ends
	if req.StopWhenComplete {
		o.Area = func() (int, int, bool) {
			if hitMin == 0 {
				return 0, 0, false
			}
			margin := 0 // the hits so far: the scan follows the post
			if uncountedReady {
				margin = uncountedMarginNow()
			}
			return max(req.First, hitMin-before(margin)), min(req.Last, hitMax+margin), true
		}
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
	if o.xover != "" {
		o.chunkFetch = xoverChunks(o.xover, PoolHeaders(p, req.Group, req.Stall), ov, m, detailSink, &res.ScanXover, &xs)
		if o.xover == "hit" || o.xover == "near" {
			prev := o.OnProbe
			o.OnProbe = func(a, b, hit int) {
				if hit > 0 {
					nearHit(hit)
				}
				if prev != nil {
					prev(a, b, hit)
				}
			}
		}
	}
	t0 := time.Now()
	read := 0
	var subjects match.SubjectCache // the hits: each file's subject parsed once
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
		if len(hits) == 0 && o.Lane != nil {
			o.Lane.setHit() // this group comes first from now on
		}
		hits[n] = string(subject)
		hitMin, hitMax = minPos(hitMin, n), max(hitMax, n)
		if o.xover != "" {
			nearHit(n)
		}
		seen.Add(hits[n])
		if s := subjects.Parse(hits[n]); s.NoFileCount && !par2Start && isPar2Index(s.Filename) &&
			(par2Name == "" || par2Name == s.Filename) && s.TotalSegments <= par2MaxSegments {
			par2Name, par2Segs[s.Segment] = s.Filename, n
			if len(par2Segs) >= s.TotalSegments {
				segs := make([]int, 0, len(par2Segs))
				for i := 1; i <= s.TotalSegments; i++ {
					segs = append(segs, par2Segs[i])
				}
				par2Start = true
				par2Wait.Add(1)
				go readPar2(segs)
			}
		}
		setReady()
		dmu.Lock()
		have := added[n]
		dmu.Unlock()
		if !have {
			unq[n] = ""
		}
		complete := seen.Complete()
		if res.ReadToFirst == 0 {
			res.ReadToFirst, res.FirstAfter, res.HitLow, res.HitHigh = read, time.Since(t0), n, n
		}
		res.HitLow, res.HitHigh = min(res.HitLow, n), max(res.HitHigh, n)
		res.LastHitAfter = time.Since(t0)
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

	// the details the early ranges did not hold (the scan has ended: no side job runs)
	missing := map[int]string{}
	for n, subj := range hits {
		if !added[n] {
			missing[n] = subj
		}
	}
	t1 := time.Now()
	if len(missing) > 0 {
		ranges := hitRanges(missing)
		if o.split {
			ranges = splitRanges(ranges, req.Workers, overviewPiece)
		}
		res.OverviewRanges = len(ranges)
		if w != nil {
			for _, r := range ranges {
				w.LoadQueued(req.Group, r[0], r[1])
			}
		}
		o = req.scan
		o.Ranges, o.Workers = ranges, req.Workers
		o.EagerCopies = overviewCopies
		if o.eager != 0 {
			o.EagerCopies = max(o.eager, 0)
		}
		if w != nil {
			o.OnChunk = func(a, b int) { w.LoadRead(req.Group, a, b) }
		}
		res.Overviews, err = Scan(ctx, o, ov, func(n int, line []byte) bool {
			detailSink(n, line)
			return false
		})
	}
	res.OverviewTime = time.Since(t1)
	if err != nil {
		return res, err
	}
	res.NZBs = b.NZBs()
	return res, nil
}

func uncountedFiles(c *match.Completeness) int {
	n, _ := c.Uncounted()
	return n
}

// splitRanges halves the widest range until there are n ranges or none is wider than two
// pieces.
func splitRanges(rs [][2]int, n, piece int) [][2]int {
	rs = slices.Clone(rs)
	for len(rs) < n {
		w := -1
		for i, r := range rs {
			if r[1]-r[0]+1 >= 2*piece && (w < 0 || r[1]-r[0] > rs[w][1]-rs[w][0]) {
				w = i
			}
		}
		if w < 0 {
			break
		}
		r := rs[w]
		mid := r[0] + (r[1]-r[0])/2
		rs[w] = [2]int{r[0], mid}
		rs = append(rs, [2]int{mid + 1, r[1]})
	}
	sort.Slice(rs, func(i, j int) bool { return rs[i][0] < rs[j][0] })
	return rs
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

// benchXover: ScanOptions.xover of builds made for live benchmarks
// (-ldflags "-X github.com/baunauhau/nzblnk-turbo/internal/search.benchXover=hit"); empty
// in releases.
var benchXover string

// xoverState: the hits a scan read as overview lines goes by (ScanOptions.xover).
type xoverState struct {
	mu     sync.Mutex
	lo, hi int // the hits seen (0 = none)
}

func (x *xoverState) add(n int) {
	x.mu.Lock()
	x.lo, x.hi = minPos(x.lo, n), max(x.hi, n)
	x.mu.Unlock()
}

// xoverNear: how far from a hit a chunk is still read as overview lines ("near")
const xoverNear = 10_000

// xoverChunks is the fetch of scan chunks that reads a chunk as whole overview lines once
// the mode says so: the subjects go to the scan, the lines of hits to the NZB at once, so
// their ranges need no second read.
func xoverChunks(mode string, hdr, ov FetchFunc, m *match.Matcher, detail func(int, []byte), count *int, xs *xoverState) FetchFunc {
	var cmu sync.Mutex
	return func(ctx context.Context, first, last int, line func(int, []byte)) error {
		xs.mu.Lock()
		lo, hi := xs.lo, xs.hi
		xs.mu.Unlock()
		use := false
		switch mode {
		case "all":
			use = true
		case "hit", "scanhit":
			use = lo > 0
		case "near":
			use = lo > 0 && last >= lo-xoverNear && first <= hi+xoverNear
		}
		if !use {
			return hdr(ctx, first, last, line)
		}
		cmu.Lock()
		*count++
		cmu.Unlock()
		return ov(ctx, first, last, func(n int, l []byte) {
			subj := l
			if i := bytes.IndexByte(subj, '\t'); i >= 0 {
				subj = subj[i+1:]
				if j := bytes.IndexByte(subj, '\t'); j >= 0 {
					subj = subj[:j]
				}
			}
			if m.Match(subj) {
				detail(n, l)
			}
			line(n, subj)
		})
	}
}

// isPar2Index: the PAR2 file of a set that lists its files (not a recovery volume).
func isPar2Index(name string) bool {
	l := strings.ToLower(name)
	return strings.HasSuffix(l, ".par2") && !strings.Contains(l, ".vol")
}
