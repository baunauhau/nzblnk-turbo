package tiles

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/nzb"
	"github.com/baunauhau/nzblnk-turbo/internal/pool"
	"github.com/baunauhau/nzblnk-turbo/internal/search"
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

// readChunks reads the overview of the ranges with workers connections; commit gets a
// part's lines (with its owner) once a copy has read it completely. With subjects, only
// the Subject header is read (a quarter of the bytes, 2-3 times as fast): the lines have
// no dates.
//
// limit (may change while it runs) caps the connections in use: workers above it stop,
// cutting their parts short, which are read again later (a search from a link was started
// and gets the connections).
func readChunks(ctx context.Context, pl *pool.Pool, group string, ranges []nntp.Range, owner []int, workers int, limit *atomic.Int32,
	p *progress, h Hedge, subjects bool, commit func(owner int, lines []seenLine, n int64)) error {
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
		cctx, cancel := context.WithCancel(ctx)
		defer cancel()
		mu.Lock()
		pt.cancels = append(pt.cancels, cancel)
		slot[w], yielded[w] = cancel, false
		mu.Unlock()
		var last atomic.Int64
		last.Store(time.Now().UnixNano())
		var stalled atomic.Bool
		watch := make(chan struct{})
		go func() {
			t := time.NewTicker(min(h.Stall/4, 5*time.Second))
			defer t.Stop()
			for {
				select {
				case <-t.C:
					if time.Since(time.Unix(0, last.Load())) > h.Stall {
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
		conn, err := pl.Get(cctx, group)
		if err == nil {
			got := func() {
				n++
				for d := pt.done.Load(); n > d; d = pt.done.Load() {
					if pt.done.CompareAndSwap(d, n) {
						p.read.Add(n - d)
						break
					}
				}
			}
			if subjects {
				err = conn.HeadersPipelined(cctx, []nntp.Range{pt.r}, func(_, num int, subject []byte) error {
					last.Store(time.Now().UnixNano())
					s := string(subject)
					lines = append(lines, seenLine{subjectHashes(s), index.OneSegment(s), time.Time{}, num})
					got()
					return nil
				})
			} else {
				err = conn.OverviewPipelined(cctx, []nntp.Range{pt.r}, func(_, _ int, line []byte) error {
					last.Store(time.Now().UnixNano())
					if o, err := nzb.ParseOverview(string(line)); err == nil {
						lines = append(lines, seenLine{subjectHashes(o.Subject), index.OneSegment(o.Subject), o.Date, o.Number})
					}
					got()
					return nil
				})
			}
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

// dateSamples: the most dates fetched for a day's names; with more names, the others get
// theirs between the nearest (a date every ~17 s of a day: still the right minute). Each
// date is a request (~50 ms; 5,000 on 50 connections take ~5 s).
const dateSamples = 5000

// spread: at most n of the articles, evenly over them (the first and the last included).
func spread(arts []int, n int) []int {
	if len(arts) <= n {
		return arts
	}
	slices.Sort(arts)
	out := make([]int, 0, n)
	for i := range n {
		out = append(out, arts[i*(len(arts)-1)/(n-1)])
	}
	return out
}

// dateBatchTimeout: the most a batch of date lookups may take on one connection.
var dateBatchTimeout = 15 * time.Second

// articleDates reads the Date header of the articles with up to workers connections.
// Articles close together are asked for in one range (a few lines more cost less than a
// request); every date read is returned, not only those asked for.
func articleDates(ctx context.Context, pl *pool.Pool, group string, arts []int, workers int) (map[int]time.Time, error) {
	out := map[int]time.Time{}
	if len(arts) == 0 {
		return out, nil
	}
	slices.Sort(arts)
	arts = slices.Compact(arts)
	const gap, span, batch = 4, 64, 50
	var ranges []nntp.Range
	for _, a := range arts {
		if n := len(ranges); n > 0 && a-ranges[n-1].Last <= gap && a-ranges[n-1].First < span {
			ranges[n-1].Last = a
			continue
		}
		ranges = append(ranges, nntp.Range{First: a, Last: a})
	}
	work := make(chan []nntp.Range)
	go func() {
		defer close(work)
		for i := 0; i < len(ranges); i += batch {
			select {
			case work <- ranges[i:min(i+batch, len(ranges))]:
			case <-ctx.Done():
				return
			}
		}
	}()
	var mu sync.Mutex
	var first error
	var wg sync.WaitGroup
	for range max(1, workers) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for rs := range work {
				var err error
				for try := 0; try < 4; try++ {
					var conn *nntp.Conn
					if conn, err = pl.Get(ctx, group); err != nil {
						break
					}
					got := map[int]time.Time{}
					// a connection that stops answering is given up: a batch takes ~1 s
					bctx, cancel := context.WithTimeout(ctx, dateBatchTimeout)
					stop := context.AfterFunc(bctx, conn.Abort)
					err = conn.HeaderPipelined(bctx, "Date", rs, func(_, num int, v []byte) error {
						if t, err := nzb.ParseDate(string(v)); err == nil {
							got[num] = t
						}
						return nil
					})
					stop()
					cancel()
					if err != nil {
						pl.Discard(conn)
						if ctx.Err() != nil {
							break
						}
						continue
					}
					pl.Put(conn)
					mu.Lock()
					maps.Copy(out, got)
					mu.Unlock()
					break
				}
				if err != nil {
					mu.Lock()
					first = cmp.Or(first, err)
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	if first != nil && len(out) == 0 {
		return nil, first
	}
	return out, ctx.Err()
}

// nearestDate: the date of an article from the dates read; an article without one gets
// the date of its neighbours (between them by its number), or of the day's middle.
func nearestDate(dates map[int]time.Time, from, to time.Time) func(art int) time.Time {
	arts := slices.Sorted(maps.Keys(dates))
	return func(art int) time.Time {
		if t, ok := dates[art]; ok {
			return t
		}
		i, _ := slices.BinarySearch(arts, art)
		switch {
		case len(arts) == 0:
			return from.Add(to.Sub(from) / 2)
		case i == 0:
			return dates[arts[0]]
		case i == len(arts):
			return dates[arts[len(arts)-1]]
		}
		a, b := arts[i-1], arts[i]
		ta, tb := dates[a], dates[b]
		return ta.Add(time.Duration(float64(tb.Sub(ta)) * float64(art-a) / float64(b-a)))
	}
}

// readPoints: the slot points (slotPoints) of the dates read.
func readPoints(dates map[int]time.Time) []search.DatePoint {
	lines := make([]seenLine, 0, len(dates))
	for a, t := range dates {
		lines = append(lines, seenLine{date: t, article: a})
	}
	return slotPoints(lines)
}
