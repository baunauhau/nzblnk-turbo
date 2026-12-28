package tiles

import (
	"context"
	"errors"
	"sort"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/nzb"
	"github.com/baunauhau/nzblnk-turbo/internal/pool"
)

// Hedge tunes readChunks. Servers answer parts of old months very unevenly (the same
// 20,000 overview lines in 2.5 s or in 47 s), so connections take the next part as they
// get free, and once no part is left a part that takes much longer than usual gets a
// second copy on a free connection: whichever ends first counts.
type Hedge struct {
	After time.Duration // a second copy no sooner than this (default 20 s)
	Times float64       // and not before this many times the usual time of a part (default 3)
	Stall time.Duration // a copy without a line for this long is given up and the part read again (default 60 s)
	Tries int           // reads of a part before the job fails (default 4)
}

func (c *Crawler) hedge() Hedge {
	h := c.Hedge
	if h.After <= 0 {
		h.After = 20 * time.Second
	}
	if h.Times <= 0 {
		h.Times = 3
	}
	if h.Stall <= 0 {
		h.Stall = 60 * time.Second
	}
	if h.Tries <= 0 {
		h.Tries = 4
	}
	return h
}

type part struct {
	r        nntp.Range
	owner    int
	done     atomic.Int64 // most lines a copy has read (for the progress)
	copies   int
	tries    int
	start    time.Time
	cancels  []context.CancelFunc
	finished bool
}

type seenLine struct {
	hashes  []uint64
	single  bool // the file is one article "(1/1)": its name is kept though seen once
	date    time.Time
	article int
}

type hardKey struct{}

// withHard: ctx stops a job (no new requests); hard, later, cuts the requests running.
func withHard(ctx, hard context.Context) context.Context {
	return context.WithValue(ctx, hardKey{}, hard)
}

// hardOf returns the context that cuts running requests (ctx itself if none was set).
func hardOf(ctx context.Context) context.Context {
	if h, ok := ctx.Value(hardKey{}).(context.Context); ok {
		return h
	}
	return ctx
}

// readChunks reads the overview of the ranges with workers connections; commit gets a
// part's lines (with its owner) once a copy has read it completely.
//
// limit (may change while it runs) caps the connections in use: workers above it stop,
// cutting their parts short, which are read again later (a search from a link was started
// and gets the connections).
func readChunks(ctx context.Context, pl *pool.Pool, group string, ranges []nntp.Range, owner []int, workers int, limit *atomic.Int32,
	p *progress, h Hedge, commit func(owner int, lines []seenLine, n int64)) error {
	var mu sync.Mutex
	cond := sync.NewCond(&mu)
	todo := make([]*part, len(ranges))
	for i, r := range ranges {
		todo[i] = &part{r: r, owner: owner[i]}
	}
	running := map[*part]bool{}
	slot := make([]context.CancelFunc, workers) // the copy each worker reads
	yielded := make([]bool, workers)
	left := len(todo)
	var took []time.Duration
	var failed error
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-tick.C:
				mu.Lock()
				for w := int(limit.Load()); w < workers; w++ {
					if slot[w] != nil && !yielded[w] {
						yielded[w] = true
						slot[w]()
					}
				}
				cond.Broadcast()
				mu.Unlock()
			case <-stop:
				return
			}
		}
	}()
	usual := func() time.Duration { // under mu
		if len(took) < 5 {
			return 0
		}
		d := append([]time.Duration(nil), took...)
		sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
		return d[len(d)/2]
	}
	// pick returns a part to read, or nil when the job is over
	pick := func(w int) *part {
		mu.Lock()
		defer mu.Unlock()
		for {
			if left == 0 || failed != nil || ctx.Err() != nil {
				return nil
			}
			if w >= int(limit.Load()) {
				cond.Wait()
				continue
			}
			if len(todo) > 0 {
				pt := todo[0]
				todo = todo[1:]
				if len(todo) == 0 {
					p.atTail() // the next job may start
				}
				pt.copies++
				if pt.start.IsZero() {
					pt.start = time.Now()
				}
				running[pt] = true
				return pt
			}
			wait := max(h.After, time.Duration(h.Times*float64(usual())))
			var slow *part
			for pt := range running {
				if pt.copies == 1 && !pt.finished && time.Since(pt.start) > wait && (slow == nil || pt.start.Before(slow.start)) {
					slow = pt
				}
			}
			if slow != nil {
				slow.copies++
				return slow
			}
			cond.Wait()
		}
	}
	read := func(pt *part, w int) {
		// a stopped job (ctx) takes no new part, but the request running goes on to its end
		// (until hardOf(ctx) ends): its connection then goes back to the pool for the next
		// job, rather than being cut and still counted by the server for a while
		cctx, cancel := context.WithCancel(hardOf(ctx))
		defer cancel()
		mu.Lock()
		pt.cancels = append(pt.cancels, cancel)
		slot[w], yielded[w] = cancel, false
		mu.Unlock()
		// lines seen: the watch notes when the count last moved (no clock per line: at a
		// million lines a second that was a few per cent of the CPU)
		var seen atomic.Int64
		var stalled atomic.Bool
		watch := make(chan struct{})
		go func() {
			t := time.NewTicker(min(h.Stall/4, 5*time.Second))
			defer t.Stop()
			lastN, since := int64(0), time.Now()
			for {
				select {
				case <-t.C:
					if n := seen.Load(); n != lastN {
						lastN, since = n, time.Now()
					} else if time.Since(since) > h.Stall {
						stalled.Store(true)
						cancel()
						return
					}
				case <-watch:
					return
				}
			}
		}()
		var lines []seenLine
		n := int64(0)
		// the progress of the part (the most any copy read), shared by all readers: every
		// 256 lines and at the end, not per line
		reported := int64(0)
		report := func() {
			for d := pt.done.Load(); n > d; d = pt.done.Load() {
				if pt.done.CompareAndSwap(d, n) {
					p.read.Add(n - d)
					break
				}
			}
			if p.lines != nil { // every line read counts here (also of a copy that loses)
				p.lines.Add(n - reported)
				reported = n
			}
		}
		var names nameCache
		conn, err := pl.Get(cctx, group)
		if err == nil {
			err = conn.OverviewPipelined(cctx, []nntp.Range{pt.r}, func(_, _ int, line []byte) error {
				seen.Add(1)
				// the line is read in place (no copy): nothing of it is kept but the hashes
				// (the name cache copies its keys)
				if len(line) > 0 {
					if o, err := nzb.ParseOverview(unsafe.String(&line[0], len(line))); err == nil {
						lines = append(lines, seenLine{names.hashes(o.Subject), index.FirstSegment(o.Subject), o.Date, o.Number})
					}
				}
				n++
				if n&255 == 0 {
					report()
				}
				return nil
			})
			report()
			if err == nil && w < int(limit.Load()) {
				pl.Put(conn)
			} else {
				pl.Discard(conn) // (or its place is given away)
			}
		}
		close(watch)
		if stalled.Load() && err != nil {
			err = errors.New("no answer for a part")
		}
		mu.Lock()
		gaveWay := yielded[w]
		slot[w], yielded[w] = nil, false
		pt.copies--
		won := false
		switch {
		case pt.finished:
		case err != nil && gaveWay && ctx.Err() == nil:
			if pt.copies == 0 { // read again later, first of all; not a failure
				delete(running, pt)
				p.read.Add(-pt.done.Swap(0))
				pt.start, pt.cancels = time.Time{}, nil
				todo = append([]*part{pt}, todo...)
			}
		case err == nil:
			pt.finished, won = true, true
			left--
			delete(running, pt)
			took = append(took, time.Since(pt.start))
			for _, cf := range pt.cancels {
				cf()
			}
		case ctx.Err() != nil:
		case pt.copies == 0:
			delete(running, pt)
			pt.tries++
			if pt.tries >= h.Tries {
				failed = err
			} else {
				p.read.Add(-pt.done.Swap(0))
				pt.start, pt.cancels = time.Time{}, nil
				todo = append(todo, pt)
			}
		}
		cond.Broadcast()
		mu.Unlock()
		if won {
			commit(pt.owner, lines, n)
		}
	}
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for pt := pick(w); pt != nil; pt = pick(w) {
				read(pt, w)
			}
		}(w)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	return failed
}
