package search

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
)

// FetchFunc reads the lines of articles first..last in ascending order and calls line for
// each. It returns nil when the whole range has been read and every line was passed to
// line: one that drops lines (e.g. after ctx is cancelled) must return an error, since
// the scan counts a nil range as read to its end. It must stop soon after ctx is
// cancelled, and call line no more once it has returned.
type FetchFunc func(ctx context.Context, first, last int, line func(num int, value []byte)) error

// unskipped: the parts of a..b outside the skipped ranges, ascending.
func unskipped(a, b int, skips [][2]int) [][2]int {
	out := [][2]int{{a, b}}
	for _, s := range skips {
		var next [][2]int
		for _, r := range out {
			if s[1] < r[0] || s[0] > r[1] {
				next = append(next, r)
				continue
			}
			if s[0] > r[0] {
				next = append(next, [2]int{r[0], s[0] - 1})
			}
			if s[1] < r[1] {
				next = append(next, [2]int{s[1] + 1, r[1]})
			}
		}
		out = next
	}
	return out
}

// ScanOptions control Scan. Zero values take the defaults.
type ScanOptions struct {
	First, Last int
	// Ranges, if set, are read instead of First..Last in chunks: one request each, in the
	// given order (e.g. the article ranges holding the hits).
	Ranges [][2]int
	// Skip: articles already read by an earlier scan (First..Last mode; zero = none):
	// chunks inside it are not read, chunks reaching into it are cut back, and no probe
	// goes there.
	Skip [2]int
	// SkipAlso: more articles not to read, like Skip (the parts of the window the local
	// index has read whole without the post)
	SkipAlso [][2]int
	// Center: chunks are read in order of their distance to it (the article at the date of
	// the post). 0 = newest first.
	Center int
	// Rank, if set, orders the chunks instead (lowest first): e.g. several starting points
	// at once, or by how likely the post lies there. A probe hit orders them by their
	// distance to it, as without Rank.
	Rank func(first, last int) float64
	// IsHit (optional, with Rank): the line the sink was just given belongs to the post.
	// The first one orders the chunks left by their distance to it, as a probe hit does:
	// with two starts, the front at the other start would otherwise keep half the
	// connections until the post is complete.
	IsHit func(num int) bool
	// Needed (optional, with IsHit): whether the articles first-last matter to the post
	// found so far (near its hits). A range given up there is read again (up to
	// reviveRounds times), at once or when a hit comes near it: a range lost inside a post
	// would otherwise leave it incomplete, and the scan would read the whole window.
	Needed func(first, last int) bool
	// Area (optional, with IsHit): after a hit, the articles the search still needs, if it
	// knows them (ok): the chunks left are ordered by their distance to them, so the scan
	// fills them first and follows the post rather than the start (the rest only if the
	// search goes on). Asked again as hits come, the chunks re-ordered at most every
	// areaEvery unless the area grew by a chunk. A chunk running inside the area gets its
	// copies as at the end of the scan (IdleHedge, twice the usual time).
	Area func() (lo, hi int, ok bool)
	// Chunk: articles per request (default 2,500: most of a request's time is the server's
	// answer time, the same for 100 and 5,000 lines on a large provider, but the chunk with
	// the post comes back sooner; measured and simulated 2026-12).
	Chunk int
	// Workers: requests at the same time, usually the pool's connections (default 1).
	Workers int
	// HedgeAfter: a chunk that has received nothing for this long gets another copy, which
	// starts after the last line received; the n-th copy waits n times as long (default 4 s).
	HedgeAfter time.Duration
	// IdleHedge: when no new chunk is left, a waiting worker takes over a silent chunk after
	// this time (default 1 s): at the end of a scan, all wait for the slowest chunk. A chunk
	// still getting lines, but slowly, gets a copy then as well, once it has taken twice the
	// usual time of a chunk (HedgeAfter until that is known).
	IdleHedge time.Duration
	// MaxCopies of one chunk at the same time (default 3).
	MaxCopies int
	// EagerCopies: when no new chunk is left, a free worker at once sends another copy of
	// the chunk with the fewest, up to this many (0 or 1 = off; at most MaxCopies). For
	// short reads on a server whose slow answers are chance, not the data's: of three
	// copies of a 2,000-line overview range the first was done within 1.4 s, one alone
	// took up to 14 s (measured live 29.12.2026).
	EagerCopies int
	// DeadAfter: a chunk that got no line for this long although a second copy was sent is
	// given up at once (its rest read again in pieces, which are given up the same way)
	// instead of waiting for every copy's stall timeout: a range the server never answers
	// cost a minute. At least 3 times the p90 of the chunk times so far, for a slow server.
	// Default 8 s; < 0 = off.
	DeadAfter time.Duration
	// Retries: a chunk whose copies failed this often without reading anything is given up
	// (default 3; first split in pieces that get as many tries each); the scan goes on
	// without it.
	Retries int
	// Outage: while no request at all has got data for a moment, the server or the line is
	// down: failures are not counted against their ranges, and the scan sends nothing new
	// for a pause that grows from 0.5 to 8 s. After Outage without any data the scan ends
	// with ErrServerDown (default 60 s; < 0 = never). Answers that no retry can change (login
	// refused, no such group, command unknown) end it at once.
	Outage time.Duration
	// Watchdog (for the debug log): when for this long no request was sent, none ended and
	// none got data, the scan is stuck: OnStall gets its state and the stacks of all
	// goroutines, and the scan ends with ErrScanStalled (0 = off). It must be longer than a
	// request's stall timeout, which ends a request that gets nothing.
	Watchdog time.Duration
	OnStall  func(report string)

	// Battleship probing: before scanning outward, workers read ProbeWindow lines at each
	// of Probes (a coarse grid first, then finer ones). Large posts span many articles, so
	// a probe lands in one long before the outward scan gets there. The first probe line
	// for which Probe returns true re-orders the chunks not started yet by their distance
	// to it and ends probing. All workers probe the first ProbeCoarse positions; after that
	// KeepProbing of them go on with the rest and the others scan. Probe lines are not
	// passed to the sink (the scan reads them again).
	Probes      []int
	ProbeCoarse int
	// Lane (nil = every connection is this scan's): its place among the scans of other
	// groups that run at the same time (ConnShare)
	Lane        *ShareLane
	ProbeWindow int // default 100
	// ProbeWindowAt, if set, gives the lines read at a probe position (0 = ProbeWindow):
	// e.g. a little more far from the date, where probes stand further apart
	ProbeWindowAt func(p int) int
	KeepProbing   int // default max(4, Workers/5)
	Probe         func(value []byte) bool

	// for a live display (called under the scan's lock: keep them short): articles read
	// (every 500 of a request, and each chunk once read completely), a probe read (hit:
	// the first article it matched, 0 = none)
	OnChunk func(first, last int)
	OnProbe func(first, last, hit int)
	// Trace: keep every request in ScanStats.Trace (for the debug log and the simulator)
	Trace bool
	// Side (optional) hands a free worker other work, before a new chunk (after copies of
	// silent chunks and retries): a job, or nil. It is called under the scan's lock (as
	// OnChunk and the sink); idle: no new chunk is left to hand out. The job runs outside
	// the lock, with the scan's ctx: a stop (the sink, a fatal error) cuts it, so what is
	// left of it waits for no one; Scan returns only after the jobs it started.
	Side func(idle bool) func(ctx context.Context)

	// for the replay benchmark (replay_test.go): the search without early overview reads,
	// at most sideMax side jobs at once while chunks are left (0 = a quarter of the
	// workers), without copies of slow chunks at the end, and with the overview ranges
	// after the scan split for idle connections (lost to EagerCopies in the replays of
	// 29.12.2026: kept for comparison only)
	noSide, noSlowCopies, split bool
	sideMax                     int
	eager                       int           // EagerCopies of the overview read after the scan (-1 = none)
	stall                       time.Duration // Request.Stall when not set (time-scaled replays)
	// xover: when a scan chunk is read as whole overview lines (Search; "" = never,
	// "scanhit" after the first hit of the scan, "hit" after the first hit of a probe or
	// the scan, "near" only near hits, "all" always); chunkFetch: the fetch of chunks
	// (Scan; nil = the fetch given)
	xover      string
	chunkFetch FetchFunc
}

// TraceReq is one request of a scan (ScanOptions.Trace).
type TraceReq struct {
	// Kind: 'p' a probe, 'c' the first copy of a chunk, 'h' a later one (hedge or retry),
	// 'r' a piece of a chunk split after failing
	Kind     byte
	From, To int
	// Sent: since the scan started; First: from Sent to the first line (0 = none); Done:
	// from Sent to the end
	Sent, First, Done time.Duration
	Lines             int // lines it got
	// Result: 'o' read to its end, 'x' a probe that hit, 's' cut short as not needed (another
	// copy or the scan was done), 'd' given up as dead, 'f' failed (the range), 'n' failed
	// (the server or the connection), 'F' failed for good (the scan ends)
	Result byte
}

func (o *ScanOptions) defaults() {
	if o.Chunk <= 0 {
		o.Chunk = 2500
	}
	if o.DeadAfter == 0 {
		o.DeadAfter = 8 * time.Second
	}
	if o.Workers <= 0 {
		o.Workers = 1
	}
	if o.HedgeAfter <= 0 {
		o.HedgeAfter = 4 * time.Second
	}
	if o.IdleHedge <= 0 {
		o.IdleHedge = time.Second
	}
	if o.MaxCopies <= 0 {
		o.MaxCopies = 3
	}
	if o.Retries <= 0 {
		o.Retries = 3
	}
	if o.Outage == 0 {
		o.Outage = time.Minute
	}
	if o.ProbeWindow <= 0 {
		o.ProbeWindow = 100
	}
	if o.KeepProbing <= 0 {
		o.KeepProbing = max(4, o.Workers/5)
	}
	o.KeepProbing = min(o.KeepProbing, o.Workers)
	if o.Probe == nil || o.Ranges != nil {
		o.Probes = nil
	}
}

// ScanStats count what a scan did.
type ScanStats struct {
	Chunks, ChunksDone, ChunksFailed int
	Copies, Hedges                   int // requests sent; extra copies among them
	Lines                            int // lines delivered (each article once)
	FailedArticles                   int
	Stopped                          bool // the sink ended the scan early
	// Focus: the hit the chunks left were ordered around (a probe's or, with Rank, the
	// scan's first; 0 = none)
	Focus int
	Split int // chunks split into pieces after failing
	// Revived: ranges given up, read again as the post was found near them (Needed)
	Revived int
	Dead    int // chunks (or pieces) silent past DeadAfter
	// Waited: failed requests not counted, as the server answered nothing at the time
	Waited int
	// LastErr: the last failure of a request, for the debug log
	LastErr       string
	Probes        int // probe requests sent
	Side          int // side jobs run (ScanOptions.Side)
	ProbeHit      int // article of the first probe hit (0 = none)
	ProbeHitAfter time.Duration
	// how long each request took: complete chunk reads (a whole copy) and probes; for the
	// debug log and a model of the server
	ChunkTimes, ProbeTimes []time.Duration
	Trace                  []TraceReq // with ScanOptions.Trace
}

// traceResult: the Result letter of a failed request.
func traceResult(err error) byte {
	switch classify(err) {
	case failFinal:
		return 'F'
	case failServer:
		return 'n'
	}
	return 'f'
}

// ErrScanFailed: more than half of the chunks were given up.
var ErrScanFailed = errors.New("search: most of the range could not be read")

// ErrScanStalled: nothing happened for ScanOptions.Watchdog (a bug: see OnStall's report).
var ErrScanStalled = errors.New("search: the scan stalled")

// ErrServerDown: no request got any data for ScanOptions.Outage.
var ErrServerDown = errors.New("search: the server answered nothing")

// failKind is why a request failed.
type failKind int

const (
	failRange  failKind = iota // this range, or our own abort: counted against the range
	failServer                 // the connection or the server: an outage if nothing else gets data
	failFinal                  // no retry can change it: the scan ends
)

func classify(err error) failKind {
	var pe *nntp.ProtocolError
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return failRange
	case errors.Is(err, nntp.ErrAuth), errors.Is(err, nntp.ErrNoGroup):
		return failFinal
	case errors.As(err, &pe):
		switch {
		case pe.Code == 480 || pe.Code == 500 || pe.Code == 501: // login needed, command unknown
			return failFinal
		case pe.Code >= 400 && pe.Code < 410, pe.Code >= 502: // service down, temporary
			return failServer
		}
		return failRange
	}
	return failServer // network, broken or stalled connection
}

type chunk struct {
	first, last int
	seen        []uint64 // delivered articles, one bit each
	copies      []*copyRun
	sentAt      time.Time // when the last copy was sent
	lastData    time.Time
	sent        int  // copies sent
	dead        bool // silent past DeadAfter: its copies were aborted
	fails       int
	done        bool
	queued      bool // in the retry queue
	piece       bool // part of a chunk that kept failing (not split again)
}

// rescueParts: a chunk that keeps failing is split into this many pieces (at least
// rescueMin articles each), read again before new chunks. The server answers different
// bounds differently (another compressed stream, another backend request).
const (
	rescueParts = 4
	rescueMin   = 100
	// reviveRounds: how often a range given up is read again when the post needs it
	reviveRounds = 3
)

// areaEvery: how often at most the chunks left are ordered again by the post's area
const areaEvery = 250 * time.Millisecond

// split returns the unread rest from..last of c as pieces that keep its delivered bits.
func (c *chunk) split(from int) []*chunk {
	size := max(rescueMin, (c.last-from+rescueParts)/rescueParts)
	var out []*chunk
	for a := from; a <= c.last; a += size {
		b := min(a+size-1, c.last)
		p := &chunk{first: a, last: b, seen: make([]uint64, (b-a+64)/64), piece: true}
		for n := a; n <= b; n++ {
			if c.bit(n) {
				p.set(n)
			}
		}
		out = append(out, p)
	}
	return out
}

type copyRun struct {
	from, readTo int // the copy has read from..readTo (readTo = from-1: nothing yet)
	shownTo      int // OnChunk has been told up to here
	cancel       context.CancelFunc
}

func (c *chunk) bit(n int) bool {
	i := n - c.first
	return c.seen[i/64]&(1<<(i%64)) != 0
}

func (c *chunk) set(n int) {
	i := n - c.first
	c.seen[i/64] |= 1 << (i % 64)
}

// covered is the end of the part read without a gap from first, by all copies together;
// finished holds the ranges of copies that have ended.
func (c *chunk) covered(finished [][2]int) int {
	spans := finished
	for _, r := range c.copies {
		spans = append(spans, [2]int{r.from, r.readTo})
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i][0] < spans[j][0] })
	end := c.first - 1
	for _, s := range spans {
		if s[0] <= end+1 && s[1] > end {
			end = s[1]
		}
	}
	return end
}

// Scan reads First..Last in chunks with Workers requests at a time and calls sink for
// every article exactly once (from several goroutines, never at the same time). When sink
// returns true, the scan stops at once.
func Scan(ctx context.Context, opts ScanOptions, fetch FetchFunc, sink func(num int, value []byte) (stop bool)) (ScanStats, error) {
	opts.defaults()
	var st ScanStats
	var chunks []*chunk
	if opts.Ranges != nil {
		for _, r := range opts.Ranges {
			if r[0] <= r[1] {
				chunks = append(chunks, &chunk{first: r[0], last: r[1], seen: make([]uint64, (r[1]-r[0]+64)/64)})
			}
		}
	}
	var byPos []*chunk // chunk mode: index (n-First)/Chunk, skipped chunks included
	skips := opts.SkipAlso
	if opts.Skip[1] > 0 {
		skips = append([][2]int{opts.Skip}, skips...)
	}
	skipped := func(n int) bool {
		for _, r := range skips {
			if n >= r[0] && n <= r[1] {
				return true
			}
		}
		return false
	}
	if opts.Ranges == nil {
		for a := opts.First; a <= opts.Last; a += opts.Chunk {
			b := min(a+opts.Chunk-1, opts.Last)
			parts := unskipped(a, b, skips)
			if len(parts) == 0 {
				byPos = append(byPos, &chunk{first: a, last: b, done: true})
				continue
			}
			for i, r := range parts {
				c := &chunk{first: r[0], last: r[1], seen: make([]uint64, (r[1]-r[0]+64)/64)}
				if i == 0 {
					byPos = append(byPos, c) // byPos only steers probes
				}
				chunks = append(chunks, c)
			}
		}
	}
	if len(chunks) == 0 {
		return st, nil
	}
	chunkAt := func(n int) *chunk {
		if opts.Ranges != nil || n < opts.First || n > opts.Last {
			return nil
		}
		return byPos[(n-opts.First)/opts.Chunk]
	}
	if opts.Ranges != nil {
		// keep the given order
	} else if opts.Rank != nil {
		rank := make(map[*chunk]float64, len(chunks))
		for _, c := range chunks {
			rank[c] = opts.Rank(c.first, c.last)
		}
		sort.SliceStable(chunks, func(i, j int) bool { return rank[chunks[i]] < rank[chunks[j]] })
	} else if opts.Center == 0 {
		sort.Slice(chunks, func(i, j int) bool { return chunks[i].first > chunks[j].first })
	} else {
		dist := func(c *chunk) int {
			d := (c.first+c.last)/2 - opts.Center
			return max(d, -d)
		}
		sort.SliceStable(chunks, func(i, j int) bool { return dist(chunks[i]) < dist(chunks[j]) })
	}
	st.Chunks = len(chunks)

	ctx, cancelAll := context.WithCancel(ctx)
	defer cancelAll()
	var (
		mu       sync.Mutex
		changed  = make(chan struct{})
		next     int
		retry    []*chunk
		finished = map[*chunk][][2]int{}
		doneN    int
		lost     []*chunk  // ranges given up, not needed (yet), with what they delivered
		areaAt   time.Time // when the chunks were last ordered by the area
		areaLo   int
		areaHi   int
		revived  = map[int]int{} // revivals by a range's first article
		revive   func()          // (below)
		stopped  bool
		fatal    error

		probeNext int
		probeDone bool
		focused   bool           // the chunks left are ordered by their distance to a hit
		probing   = opts.Workers // workers still probing
		start     = time.Now()
		deadAfter = opts.DeadAfter // grows with the p90 of the chunk times

		typical    time.Duration // the median time of a whole chunk (0 = not known yet)
		lastOK     = time.Now()  // the last time any request got data
		good       int           // an article the server delivered (0 = none yet)
		checking   bool          // a request for it is out
		aliveAt    time.Time     // when it came: failures soon after are their ranges'
		pauseUntil time.Time     // an outage: nothing new is sent before this
		pause      time.Duration
		probeAgain []int // probes lost to an outage, sent again first

		busy     int     // requests and side jobs out (the watchdog)
		lastMove = start // the last time one was sent, ended or got data
	)
	signal := func() { close(changed); changed = make(chan struct{}) } // holds mu
	gotData := func(t time.Time) { lastOK, pause, lastMove = t, 0, t } // holds mu
	track := func(d int) { busy += d; lastMove = time.Now() }          // holds mu
	// outage tells whether a request sent at sent failed because the server or the line is
	// down rather than its range: no request got data since it was sent, and the server
	// did not deliver an article it delivered before in the last 2 s either (asked in the
	// background; until it answers, failures do not count). Then nothing new is sent for a
	// pause (0.5 s, doubling to 8 s), and after opts.Outage without data the scan ends.
	// Holds mu.
	outage := func(err error, sent time.Time) bool {
		if classify(err) != failServer || lastOK.After(sent) || time.Since(aliveAt) < 2*time.Second {
			return false
		}
		if good > 0 && !checking {
			checking = true
			track(1)
			go func(n int) {
				got := false
				err := fetch(ctx, n, n, func(int, []byte) { got = true })
				mu.Lock()
				checking = false
				track(-1)
				if got || err == nil {
					aliveAt = time.Now()     // the server answers: the next failures count,
					pauseUntil = time.Time{} // and there is no need to wait
				}
				signal()
				mu.Unlock()
			}(good)
		}
		now := time.Now()
		st.Waited++
		if !now.Before(pauseUntil) { // once per round, not for each request of it
			pause = min(max(2*pause, 500*time.Millisecond), 8*time.Second)
			pauseUntil = now.Add(pause)
		}
		if opts.Outage > 0 && now.Sub(lastOK) > opts.Outage && now.Sub(aliveAt) > opts.Outage && fatal == nil {
			fatal, stopped = fmt.Errorf("%w for %s (%v)", ErrServerDown, opts.Outage, err), true
			cancelAll()
		}
		return true
	}

	finish := func(c *chunk) { // holds mu
		c.done = true
		doneN++
		for _, r := range c.copies {
			r.cancel()
		}
		delete(finished, c)
		c.seen = nil
		signal()
	}

	// reap aborts the copies of chunks that even the newest copy got nothing for
	// deadAfter (a lone copy: twice that): the server does not answer that range (the
	// copies then count as failed).
	// Called by pick and by a ticker, as all workers may wait in such copies (holds mu).
	reap := func() {
		if deadAfter <= 0 {
			return
		}
		now := time.Now()
		for _, x := range chunks[:next] {
			if x.done || x.dead || len(x.copies) == 0 {
				continue
			}
			last := x.sentAt
			if x.lastData.After(last) {
				last = x.lastData
			}
			// after a second copy; a lone copy (no worker was free for another) twice as long
			if q := now.Sub(last); x.sent >= 2 && q > deadAfter || q > 2*deadAfter {
				x.dead = true
				st.Dead++
				for _, r := range x.copies {
					r.cancel()
				}
			}
		}
	}

	// pick hands out the next request: a copy of a silent chunk first (stragglers near the
	// center may hold the missing part of the post), then a failed chunk, then side work,
	// then a new chunk.
	pick := func() (c *chunk, from int, job func(context.Context), wait <-chan struct{}, over bool) {
		if stopped || doneN == len(chunks) || ctx.Err() != nil {
			return nil, 0, nil, nil, true
		}
		reap()
		now := time.Now()
		if now.Before(pauseUntil) {
			return nil, 0, nil, changed, false // the workers look again within IdleHedge/4
		}
		idle := next == len(chunks) && len(retry) == 0
		slowAfter := opts.HedgeAfter
		if typical > 0 {
			slowAfter = max(opts.IdleHedge, 2*typical)
		}
		if idle && opts.EagerCopies > 1 {
			var best *chunk
			for _, x := range chunks[:next] {
				if x.done || x.dead || len(x.copies) == 0 || len(x.copies) >= min(opts.EagerCopies, opts.MaxCopies) {
					continue
				}
				if best == nil || len(x.copies) < len(best.copies) {
					best = x
				}
			}
			if best != nil {
				if from := best.covered(finished[best]) + 1; from <= best.last {
					st.Hedges++
					return best, from, nil, nil, false
				}
			}
		}
		for _, x := range chunks[:next] {
			if x.done || len(x.copies) == 0 {
				continue
			}
			last := x.sentAt
			if x.lastData.After(last) {
				last = x.lastData
			}
			quiet := now.Sub(last)
			if x.dead || len(x.copies) >= opts.MaxCopies {
				continue
			}
			// a chunk inside the post's area (Area) holds the whole search: it is copied as
			// at the end of the scan
			inPost := areaLo > 0 && x.last >= areaLo && x.first <= areaHi
			wait := opts.HedgeAfter * time.Duration(len(x.copies))
			if idle || inPost {
				wait = min(wait, opts.IdleHedge*time.Duration(len(x.copies)))
			}
			// at the end, free connections also take over chunks that come in slowly
			slow := (idle || inPost) && !opts.noSlowCopies && now.Sub(x.sentAt) > slowAfter*time.Duration(len(x.copies))
			if quiet > wait || slow {
				if from := x.covered(finished[x]) + 1; from <= x.last {
					st.Hedges++
					return x, from, nil, nil, false
				}
			}
		}
		if len(retry) > 0 {
			x := retry[0]
			retry = retry[1:]
			x.queued = false
			return x, x.covered(finished[x]) + 1, nil, nil, false
		}
		if opts.Side != nil {
			if job := opts.Side(idle); job != nil {
				st.Side++
				return nil, 0, job, nil, false
			}
		}
		if next < len(chunks) {
			x := chunks[next]
			next++
			return x, x.first, nil, nil, false
		}
		return nil, 0, nil, changed, false
	}

	// nextProbe hands out the next probe position to a probing worker (holds mu).
	nextProbe := func() (int, bool) {
		for {
			if stopped || probeDone || probeNext >= len(opts.Probes) || doneN == len(chunks) {
				return 0, false
			}
			var p int
			if len(probeAgain) > 0 {
				p, probeAgain = probeAgain[0], probeAgain[1:]
			} else {
				if probeNext >= opts.ProbeCoarse && probing > opts.KeepProbing {
					probing-- // coarse grid done: this worker scans now
					return 0, false
				}
				p = opts.Probes[probeNext]
				probeNext++
			}
			if c := chunkAt(p); skipped(p) || c != nil && (c.done || !c.sentAt.IsZero()) {
				continue // the scan is already there
			}
			st.Probes++
			return p, true
		}
	}
	// focusOn orders the chunks left by their distance to a hit (under mu)
	focusOn := func(hit int) {
		focused = true
		st.Focus = hit
		rest := chunks[next:]
		dist := func(c *chunk) int {
			d := (c.first+c.last)/2 - hit
			return max(d, -d)
		}
		sort.SliceStable(rest, func(i, j int) bool { return dist(rest[i]) < dist(rest[j]) })
		signal()
	}
	// revive puts the ranges given up that the post needs back at the front (under mu)
	revive = func() {
		if opts.Needed == nil || stopped {
			return
		}
		keep := lost[:0]
		var back []*chunk
		for _, c := range lost {
			if revived[c.first] < reviveRounds && opts.Needed(c.first, c.last) {
				revived[c.first]++
				st.Revived++
				back = append(back, c)
			} else {
				keep = append(keep, c)
			}
		}
		lost = keep
		if len(back) > 0 {
			chunks = append(chunks[:next:next], append(back, chunks[next:]...)...)
			signal()
		}
	}
	// focusArea orders the chunks left by their distance to the articles lo-hi (under mu)
	focusArea := func(lo, hi int) {
		focused = true
		rest := chunks[next:]
		dist := func(c *chunk) int {
			switch {
			case c.last < lo:
				return lo - c.last
			case c.first > hi:
				return c.first - hi
			}
			return 0
		}
		sort.SliceStable(rest, func(i, j int) bool { return dist(rest[i]) < dist(rest[j]) })
		signal()
	}
	runProbe := func(p int) {
		pctx, cancel := context.WithCancel(ctx)
		defer cancel()
		w := opts.ProbeWindow
		if opts.ProbeWindowAt != nil {
			if x := opts.ProbeWindowAt(p); x > 0 {
				w = x
			}
		}
		hit, got := 0, false
		mu.Lock()
		track(1)
		mu.Unlock()
		sent := time.Now()
		var firstAt time.Time
		lines := 0
		err := fetch(pctx, p, min(p+w-1, opts.Last), func(n int, v []byte) {
			got = true
			lines++
			if firstAt.IsZero() {
				firstAt = time.Now()
			}
			if hit == 0 && opts.Probe(v) {
				hit = n
				cancel()
			}
		})
		mu.Lock()
		track(-1)
		if opts.Trace {
			r := TraceReq{Kind: 'p', From: p, To: min(p+w-1, opts.Last), Sent: sent.Sub(start), Done: time.Since(sent), Lines: lines}
			if !firstAt.IsZero() {
				r.First = max(firstAt.Sub(sent), time.Microsecond)
			}
			switch {
			case hit > 0:
				r.Result = 'x'
			case err == nil:
				r.Result = 'o'
			case ctx.Err() != nil || probeDone:
				r.Result = 's'
			default:
				r.Result = traceResult(err)
			}
			st.Trace = append(st.Trace, r)
		}
		if got || err == nil {
			gotData(time.Now())
		}
		if err == nil && hit == 0 {
			st.ProbeTimes = append(st.ProbeTimes, time.Since(sent))
		}
		if err != nil && !got && ctx.Err() == nil {
			st.LastErr = err.Error()
			switch {
			case classify(err) == failFinal:
				if fatal == nil {
					fatal, stopped = err, true
					cancelAll()
				}
			case outage(err, sent):
				probeAgain = append(probeAgain, p)
			}
		}
		if opts.OnProbe != nil {
			opts.OnProbe(p, min(p+w-1, opts.Last), hit)
		}
		mu.Unlock()
		if hit == 0 {
			return
		}
		mu.Lock()
		if st.ProbeHit == 0 {
			probeDone = true
			st.ProbeHit, st.ProbeHitAfter = hit, time.Since(start)
			if !focused {
				focusOn(hit)
			}
			// this group has the post: it comes first in the share from now on. Without it
			// the group, its samples done, waited for every scan before it (the probe's
			// lines do not reach the sink, where a hit of the scan marks it)
			if opts.Lane != nil {
				opts.Lane.setHit()
			}
		}
		mu.Unlock()
	}

	// the connection share (opts.Lane): what this scan still has to send, and its samples
	// (the coarse probe grid, or a small window's chunks) (hold mu)
	sharePending := func(prober bool) bool {
		return next < len(chunks) || len(retry) > 0 || prober && !probeDone && probeNext < len(opts.Probes)
	}
	shareSamples := func() int {
		if len(opts.Probes) > 0 {
			if probeDone {
				return 0
			}
			return max(0, min(opts.ProbeCoarse, len(opts.Probes))-probeNext)
		}
		if len(chunks) <= sampleChunks {
			return max(0, len(chunks)-next)
		}
		return 0
	}
	laneRelease := func() {
		if opts.Lane != nil {
			opts.Lane.release()
		}
	}

	worker := func() {
		prober := len(opts.Probes) > 0
		for {
			mu.Lock()
			if prober && time.Now().Before(pauseUntil) {
				mu.Unlock()
				select {
				case <-time.After(opts.IdleHedge / 4):
				case <-ctx.Done():
					return
				}
				continue
			}
			// another group's turn: a short sleep (its end does not wake this scan)
			if opts.Lane != nil && !opts.Lane.acquire(sharePending(prober), shareSamples()) {
				mu.Unlock()
				select {
				case <-time.After(shareGate):
				case <-ctx.Done():
					return
				}
				continue
			}
			if prober {
				if p, ok := nextProbe(); ok {
					mu.Unlock()
					runProbe(p)
					laneRelease()
					continue
				}
				prober = false
			}
			c, from, job, wait, over := pick()
			if over {
				mu.Unlock()
				laneRelease()
				return
			}
			if job != nil {
				track(1)
				mu.Unlock()
				job(ctx)
				mu.Lock()
				track(-1)
				mu.Unlock()
				laneRelease()
				continue
			}
			if c == nil {
				mu.Unlock()
				laneRelease()
				select {
				case <-wait:
				case <-time.After(opts.IdleHedge / 4):
				case <-ctx.Done():
				}
				continue
			}
			cctx, cancel := context.WithCancel(ctx)
			run := &copyRun{from: from, readTo: from - 1, shownTo: from - 1, cancel: cancel}
			c.copies = append(c.copies, run)
			c.sentAt = time.Now()
			c.sent++
			st.Copies++
			kind := byte('c')
			switch {
			case c.piece:
				kind = 'r'
			case c.sent > 1:
				kind = 'h'
			}
			track(1)
			mu.Unlock()

			sent := time.Now()
			var firstAt time.Time
			lines := 0
			cf := fetch
			if opts.chunkFetch != nil {
				cf = opts.chunkFetch
			}
			err := cf(cctx, from, c.last, func(n int, v []byte) {
				mu.Lock()
				defer mu.Unlock()
				if n >= from && n <= c.last {
					lines++
					if firstAt.IsZero() {
						firstAt = time.Now()
					}
				}
				if c.done || stopped || n < from || n > c.last {
					return
				}
				run.readTo = n
				c.lastData = time.Now()
				gotData(c.lastData)
				if opts.OnChunk != nil && n-run.shownTo >= 500 {
					opts.OnChunk(run.shownTo+1, n) // the live display fills as the copy reads
					run.shownTo = n
				}
				if c.bit(n) {
					return
				}
				c.set(n)
				st.Lines++
				if sink(n, v) {
					stopped = true
					st.Stopped = true
					cancelAll()
					signal()
				} else if opts.IsHit != nil && opts.IsHit(n) {
					probeDone = true // the scan found the post: probes would only look elsewhere
					if len(lost) > 0 {
						revive()
					}
					if lo, hi, ok := areaOf(opts); ok {
						if lo != areaLo || hi != areaHi {
							if time.Since(areaAt) >= areaEvery || lo < areaLo-opts.Chunk || hi > areaHi+opts.Chunk || areaLo == 0 {
								areaAt, areaLo, areaHi = time.Now(), lo, hi
								focusArea(lo, hi)
							}
						}
					} else if opts.Rank != nil && !focused {
						focusOn(n)
					}
				}
			})
			cancel()

			mu.Lock()
			track(-1)
			if opts.Trace {
				r := TraceReq{Kind: kind, From: from, To: c.last, Sent: sent.Sub(start), Done: time.Since(sent), Lines: lines}
				if !firstAt.IsZero() {
					r.First = max(firstAt.Sub(sent), time.Microsecond)
				}
				switch {
				case err == nil:
					r.Result = 'o'
				case c.done || stopped:
					r.Result = 's'
				case c.dead:
					r.Result = 'd'
				default:
					r.Result = traceResult(err)
				}
				st.Trace = append(st.Trace, r)
			}
			for i, r := range c.copies {
				if r == run {
					c.copies = append(c.copies[:i], c.copies[i+1:]...)
					break
				}
			}
			switch {
			case c.done || stopped:
			case err == nil:
				gotData(time.Now())
				good = c.last
				if from == c.first {
					st.ChunkTimes = append(st.ChunkTimes, time.Since(sent))
					if n := len(st.ChunkTimes); n >= 4 && n&(n-1) == 0 {
						// at 4, 8, 16, … chunks: the median, and 3 × p90 so far
						ts := slices.Clone(st.ChunkTimes)
						slices.Sort(ts)
						typical = ts[n/2]
						if opts.DeadAfter > 0 && n >= 16 {
							deadAfter = max(opts.DeadAfter, 3*ts[n*9/10])
						}
					}
				}
				finished[c] = append(finished[c], [2]int{from, c.last})
				if c.covered(finished[c]) >= c.last {
					finish(c)
					st.ChunksDone++
					if opts.OnChunk != nil {
						opts.OnChunk(c.first, c.last)
					}
				}
			default:
				finished[c] = append(finished[c], [2]int{from, run.readTo})
				if c.covered(finished[c]) >= c.last {
					finish(c)
					st.ChunksDone++
					if opts.OnChunk != nil {
						opts.OnChunk(c.first, c.last)
					}
					break
				}
				if c.dead {
					c.fails = max(c.fails, opts.Retries) // no further copy of the same range
				}
				st.LastErr = err.Error()
				if run.readTo < from {
					// this copy read nothing. Counted for every copy, not only the last one
					// standing: with overlapping copies there is always another one running,
					// and a range the server never answers was never given up. Not while
					// the whole server is silent: then nothing is sent for a pause.
					switch {
					case classify(err) == failFinal:
						if fatal == nil {
							fatal, stopped = err, true
							cancelAll()
						}
					case !c.dead && outage(err, sent):
					default:
						c.fails++
					}
				}
				switch {
				case c.fails >= opts.Retries && !c.piece && c.last-c.covered(finished[c]) > rescueMin:
					// read the rest again in pieces, before any new chunk
					pieces := c.split(c.covered(finished[c]) + 1)
					st.Split++
					finish(c)
					chunks = append(chunks[:next:next], append(pieces, chunks[next:]...)...)
				case c.fails >= opts.Retries:
					st.ChunksFailed++
					st.FailedArticles += c.last - c.covered(finished[c])
					lost = append(lost, c.split(c.covered(finished[c])+1)...)
					finish(c)
					revive()
					if st.ChunksFailed*2 > len(chunks) && fatal == nil {
						fatal = ErrScanFailed
						stopped = true
						cancelAll()
					}
				case len(c.copies) == 0 && !c.queued && ctx.Err() == nil:
					c.queued = true
					retry = append(retry, c)
				}
			}
			signal()
			mu.Unlock()
			laneRelease()
		}
	}

	if deadAfter > 0 {
		tick := time.NewTicker(min(deadAfter/4, time.Second))
		defer tick.Stop()
		over := make(chan struct{})
		defer close(over)
		go func() {
			for {
				select {
				case <-tick.C:
					mu.Lock()
					reap()
					mu.Unlock()
				case <-over:
					return
				}
			}
		}()
	}
	if opts.Watchdog > 0 {
		// the state as the workers see it (holds mu)
		state := func() string {
			var b strings.Builder
			now := time.Now()
			ago := func(t time.Time) string {
				if t.IsZero() {
					return "never"
				}
				return now.Sub(t).Round(time.Millisecond).String() + " ago"
			}
			fmt.Fprintf(&b, "%d requests or jobs out, chunks %d of %d done (next %d), retry %d, lost %d, stopped %v, fatal %v, "+
				"probing %d, probes %d of %d, probe done %v, pause %s (until %s), alive check out %v (alive %s), last data %s, dead after %s; open:",
				busy, doneN, len(chunks), next, len(retry), len(lost), stopped, fatal,
				probing, probeNext, len(opts.Probes), probeDone, pause, ago(pauseUntil), checking, ago(aliveAt), ago(lastOK), deadAfter)
			shown := 0
			for _, c := range chunks[:next] {
				if c.done {
					continue
				}
				if shown++; shown > 16 {
					b.WriteString(" ...")
					break
				}
				fmt.Fprintf(&b, " [%d-%d copies %d sent %d fails %d dead %v queued %v data %s]",
					c.first, c.last, len(c.copies), c.sent, c.fails, c.dead, c.queued, ago(c.lastData))
			}
			return b.String()
		}
		stall := func(report string) {
			buf := make([]byte, 1<<20)
			buf = buf[:runtime.Stack(buf, true)]
			if opts.OnStall != nil {
				opts.OnStall(fmt.Sprintf("scan stalled (%s without a request sent, ended or getting data): %s\ngoroutines:\n%s",
					opts.Watchdog, report, buf))
			}
		}
		tick := time.NewTicker(min(opts.Watchdog/4, time.Second))
		defer tick.Stop()
		over := make(chan struct{})
		defer close(over)
		go func() {
			var locked time.Time // since when the lock could not be had
			for {
				select {
				case <-tick.C:
				case <-over:
					return
				}
				if !mu.TryLock() {
					if locked.IsZero() {
						locked = time.Now()
					} else if time.Since(locked) > opts.Watchdog {
						stall("the scan's lock is held") // nothing to end: the holder is stuck
						return
					}
					continue
				}
				locked = time.Time{}
				if opts.Lane != nil && opts.Lane.waiting() {
					lastMove = time.Now() // another group's turn in the share: not stalled
				}
				if time.Since(lastMove) <= opts.Watchdog {
					mu.Unlock()
					continue
				}
				report := state()
				mu.Unlock()
				stall(report)
				mu.Lock()
				if fatal == nil {
					fatal = fmt.Errorf("%w for %s", ErrScanStalled, opts.Watchdog)
				}
				stopped = true
				cancelAll()
				signal()
				mu.Unlock()
				return
			}
		}()
	}
	var wg sync.WaitGroup
	for range opts.Workers {
		wg.Add(1)
		go func() { defer wg.Done(); worker() }()
	}
	wg.Wait()
	if fatal != nil {
		return st, fatal
	}
	if !st.Stopped && ctx.Err() != nil {
		return st, ctx.Err()
	}
	return st, nil
}

// ProbeGrid returns probe positions outward from center: a coarse grid every spacing
// articles (coarse is its length), then grids of half the pitch down to minPitch, at most
// maxProbes in all.
func ProbeGrid(center, first, last, spacing, minPitch, maxProbes int) (out []int, coarse int) {
	if spacing <= 0 {
		return nil, 0
	}
	add := func(off int) bool {
		ok := false
		if center+off <= last {
			out = append(out, center+off)
			ok = true
		}
		if off > 0 && center-off >= first {
			out = append(out, center-off)
			ok = true
		}
		return ok
	}
	for j := 0; add(j * spacing); j++ {
		if len(out) >= maxProbes {
			return out, len(out)
		}
	}
	coarse = len(out)
	for pitch := spacing; pitch/2 >= minPitch; pitch /= 2 {
		for j := 0; add(j*pitch + pitch/2); j++ {
			if len(out) >= maxProbes {
				return out, coarse
			}
		}
	}
	return out, coarse
}

// areaOf asks the search for the articles it still needs (ScanOptions.Area).
func areaOf(o ScanOptions) (lo, hi int, ok bool) {
	if o.Area == nil {
		return 0, 0, false
	}
	return o.Area()
}
