package search

import (
	"context"
	"errors"
	"slices"
	"sort"
	"sync"
	"time"
)

// FetchFunc reads the lines of articles first..last in ascending order and calls line for
// each. It returns nil when the whole range has been read. It must stop soon after ctx
// is cancelled.
type FetchFunc func(ctx context.Context, first, last int, line func(num int, value []byte)) error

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
	// Center: chunks are read in order of their distance to it (the article at the date of
	// the post). 0 = newest first.
	Center int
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
	// this time (default 1 s): at the end of a scan, all wait for the slowest chunk.
	IdleHedge time.Duration
	// MaxCopies of one chunk at the same time (default 3).
	MaxCopies int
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

	// Battleship probing: before scanning outward, workers read ProbeWindow lines at each
	// of Probes (a coarse grid first, then finer ones). Large posts span many articles, so
	// a probe lands in one long before the outward scan gets there. The first probe line
	// for which Probe returns true re-orders the chunks not started yet by their distance
	// to it and ends probing. All workers probe the first ProbeCoarse positions; after that
	// KeepProbing of them go on with the rest and the others scan. Probe lines are not
	// passed to the sink (the scan reads them again).
	Probes      []int
	ProbeCoarse int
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
	Split                            int  // chunks split into pieces after failing
	Dead                             int  // chunks (or pieces) silent past DeadAfter
	Probes                           int  // probe requests sent
	ProbeHit                         int  // article of the first probe hit (0 = none)
	ProbeHitAfter                    time.Duration
	// how long each request took: complete chunk reads (a whole copy) and probes; for the
	// debug log and a model of the server
	ChunkTimes, ProbeTimes []time.Duration
}

// ErrScanFailed: more than half of the chunks were given up.
var ErrScanFailed = errors.New("search: most of the range could not be read")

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
)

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
	skipped := func(n int) bool { return opts.Skip[1] > 0 && n >= opts.Skip[0] && n <= opts.Skip[1] }
	if opts.Ranges == nil {
		for a := opts.First; a <= opts.Last; a += opts.Chunk {
			b := min(a+opts.Chunk-1, opts.Last)
			switch {
			case skipped(a) && skipped(b):
				byPos = append(byPos, &chunk{first: a, last: b, done: true})
				continue
			case skipped(a):
				a2 := opts.Skip[1] + 1
				c := &chunk{first: a2, last: b, seen: make([]uint64, (b-a2+64)/64)}
				byPos, chunks = append(byPos, c), append(chunks, c)
			case skipped(b):
				b2 := opts.Skip[0] - 1
				c := &chunk{first: a, last: b2, seen: make([]uint64, (b2-a+64)/64)}
				byPos, chunks = append(byPos, c), append(chunks, c)
			case opts.Skip[1] > 0 && a < opts.Skip[0] && opts.Skip[1] < b: // the skipped part lies inside
				l, r := opts.Skip[0]-1, opts.Skip[1]+1
				c := &chunk{first: a, last: l, seen: make([]uint64, (l-a+64)/64)}
				c2 := &chunk{first: r, last: b, seen: make([]uint64, (b-r+64)/64)}
				byPos, chunks = append(byPos, c), append(chunks, c, c2) // byPos only steers probes
			default:
				c := &chunk{first: a, last: b, seen: make([]uint64, (b-a+64)/64)}
				byPos, chunks = append(byPos, c), append(chunks, c)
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
		stopped  bool
		fatal    error

		probeNext int
		probeDone bool
		probing   = opts.Workers // workers still probing
		start     = time.Now()
		deadAfter = opts.DeadAfter // grows with the p90 of the chunk times
	)
	signal := func() { close(changed); changed = make(chan struct{}) } // holds mu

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
	// center may hold the missing part of the post), then a failed chunk, then a new one.
	pick := func() (c *chunk, from int, wait <-chan struct{}, over bool) {
		if stopped || doneN == len(chunks) || ctx.Err() != nil {
			return nil, 0, nil, true
		}
		reap()
		now := time.Now()
		idle := next == len(chunks) && len(retry) == 0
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
			wait := opts.HedgeAfter * time.Duration(len(x.copies))
			if idle {
				wait = min(wait, opts.IdleHedge*time.Duration(len(x.copies)))
			}
			if quiet > wait {
				if from := x.covered(finished[x]) + 1; from <= x.last {
					st.Hedges++
					return x, from, nil, false
				}
			}
		}
		if len(retry) > 0 {
			x := retry[0]
			retry = retry[1:]
			x.queued = false
			return x, x.covered(finished[x]) + 1, nil, false
		}
		if next < len(chunks) {
			x := chunks[next]
			next++
			return x, x.first, nil, false
		}
		return nil, 0, changed, false
	}

	// nextProbe hands out the next probe position to a probing worker (holds mu).
	nextProbe := func() (int, bool) {
		for {
			if stopped || probeDone || probeNext >= len(opts.Probes) || doneN == len(chunks) {
				return 0, false
			}
			if probeNext >= opts.ProbeCoarse && probing > opts.KeepProbing {
				probing-- // coarse grid done: this worker scans now
				return 0, false
			}
			p := opts.Probes[probeNext]
			probeNext++
			if c := chunkAt(p); skipped(p) || c != nil && (c.done || !c.sentAt.IsZero()) {
				continue // the scan is already there
			}
			st.Probes++
			return p, true
		}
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
		hit := 0
		sent := time.Now()
		err := fetch(pctx, p, min(p+w-1, opts.Last), func(n int, v []byte) {
			if hit == 0 && opts.Probe(v) {
				hit = n
				cancel()
			}
		})
		mu.Lock()
		if err == nil && hit == 0 {
			st.ProbeTimes = append(st.ProbeTimes, time.Since(sent))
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
			rest := chunks[next:]
			dist := func(c *chunk) int {
				d := (c.first+c.last)/2 - hit
				return max(d, -d)
			}
			sort.SliceStable(rest, func(i, j int) bool { return dist(rest[i]) < dist(rest[j]) })
			signal()
		}
		mu.Unlock()
	}

	worker := func() {
		prober := len(opts.Probes) > 0
		for {
			mu.Lock()
			if prober {
				if p, ok := nextProbe(); ok {
					mu.Unlock()
					runProbe(p)
					continue
				}
				prober = false
			}
			c, from, wait, over := pick()
			if over {
				mu.Unlock()
				return
			}
			if c == nil {
				mu.Unlock()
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
			mu.Unlock()

			sent := time.Now()
			err := fetch(cctx, from, c.last, func(n int, v []byte) {
				mu.Lock()
				defer mu.Unlock()
				if c.done || stopped || n < from || n > c.last {
					return
				}
				run.readTo = n
				c.lastData = time.Now()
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
				}
			})
			cancel()

			mu.Lock()
			for i, r := range c.copies {
				if r == run {
					c.copies = append(c.copies[:i], c.copies[i+1:]...)
					break
				}
			}
			switch {
			case c.done || stopped:
			case err == nil:
				if from == c.first {
					st.ChunkTimes = append(st.ChunkTimes, time.Since(sent))
					if n := len(st.ChunkTimes); opts.DeadAfter > 0 && n >= 16 && n&(n-1) == 0 {
						// at 16, 32, 64, … chunks: 3 × p90 so far
						ts := slices.Clone(st.ChunkTimes)
						slices.Sort(ts)
						deadAfter = max(opts.DeadAfter, 3*ts[n*9/10])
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
				if run.readTo < from {
					// this copy read nothing. Counted for every copy, not only the last one
					// standing: with overlapping copies there is always another one running,
					// and a range the server never answers was never given up.
					c.fails++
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
					finish(c)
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
