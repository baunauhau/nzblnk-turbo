package viz

import (
	"fmt"
	"io"
	"sort"
	"sync"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/engines"
	"github.com/baunauhau/nzblnk-turbo/internal/match"
	"github.com/baunauhau/nzblnk-turbo/internal/search"
)

// Term is the plain terminal Live draws over: it prints everything before the board
// starts and after it closed, and asks the questions.
type Term interface {
	Step(format string, a ...any)
	Info(format string, a ...any)
	Warn(format string, a ...any)
	Error(format string, a ...any)
	Success(format string, a ...any)
	Progress(msg string)
	AskDate(timeout time.Duration) (date time.Time, exact, ok bool)
	Confirm(question string, timeout time.Duration, onTimeout bool) bool
	Choose(question string, options []string, none string, preset int, timeout time.Duration) int
}

// Live shows a search on a board: the board on top, below it the messages the plain
// terminal would print. It starts with the first search step; Close leaves the board and
// prints the final board and all messages, so they stay in the terminal.
//
// It is the run's UI (messages, questions), its source board (app.Board) and the watcher
// of the direct search (engines.Watcher) at once.
type Live struct {
	Term   Term
	Board  *Board
	Screen *Screen
	Color  bool

	mu      sync.Mutex // started, closed
	started bool
	closed  bool
	stop    chan struct{}

	// under Board's lock
	sources  map[string]*Source
	since    map[*Source]time.Time
	dates    map[string]*liveDates
	used     func() (inUse, limit int)
	lastScan *Scan // the scan the rate was measured on
	lastRead int64
	lastAt   time.Time
}

// NewLive returns a Live board writing to out.
func NewLive(t Term, out io.Writer, color bool, version string) *Live {
	b := &Board{Version: version, Start: time.Now()}
	return &Live{Term: t, Board: b, Color: color, Screen: &Screen{Board: b, Out: out, Style: Style{Color: color}}}
}

func (l *Live) on() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.started && !l.closed
}

func (l *Live) start() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.started || l.closed {
		return
	}
	l.started = true
	l.stop = make(chan struct{})
	l.Screen.Start()
	go l.stats(l.stop)
}

// Close leaves the board: the final board and every message are printed once. Later
// messages go to the plain terminal.
func (l *Live) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.started || l.closed {
		l.closed = true
		return
	}
	l.closed = true
	close(l.stop)
	l.Board.Do(func(b *Board) {
		if b.End.IsZero() {
			b.End = time.Now()
		}
	})
	l.Screen.Stop()
}

// stats updates the connections and the read rate twice a second.
func (l *Live) stats(stop chan struct{}) {
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
		}
		l.Board.Do(func(b *Board) {
			if l.used != nil {
				b.Conns, b.MaxConns = l.used()
			}
			// the rate: how fast the read part of the scan grows (its spans never overlap)
			sc, read, now := b.Scan, int64(0), time.Now()
			for _, c := range b.Scans {
				for _, s := range c.Read {
					read += s.To - s.From + 1
				}
			}
			if sc != l.lastScan {
				l.lastScan, l.lastRead, l.lastAt, b.Articles = sc, read, now, 0
				return
			}
			if sc != nil && now.Sub(l.lastAt) > 0 {
				r := float64(read-l.lastRead) / now.Sub(l.lastAt).Seconds()
				b.Articles = 0.5*b.Articles + 0.5*r
			}
			l.lastRead, l.lastAt = read, now
		})
	}
}

func (l *Live) wrap(code, s string) string {
	if !l.Color {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[22;" + cTxt + "m" // (keeps the board's background)
}

// the run's messages

func (l *Live) Step(f string, a ...any) {
	l.start()
	if !l.on() {
		l.Term.Step(f, a...)
		return
	}
	l.Board.Logf("%s", l.wrap("1", fmt.Sprintf(f, a...)))
}

func (l *Live) Info(f string, a ...any) {
	if !l.on() {
		l.Term.Info(f, a...)
		return
	}
	l.Board.Logf("   %s", fmt.Sprintf(f, a...))
}

func (l *Live) Warn(f string, a ...any) {
	if !l.on() {
		l.Term.Warn(f, a...)
		return
	}
	l.Board.Logf("%s", l.wrap("33", "   "+fmt.Sprintf(f, a...)))
}

func (l *Live) Error(f string, a ...any) {
	if !l.on() {
		l.Term.Error(f, a...)
		return
	}
	l.Board.Logf("%s", l.wrap("31", fmt.Sprintf(f, a...)))
}

func (l *Live) Success(f string, a ...any) {
	if !l.on() {
		l.Term.Success(f, a...)
		return
	}
	l.Board.Logf("%s", l.wrap("32", fmt.Sprintf(f, a...)))
}

// Note: what a cache saved (a highlighted line of the log).
func (l *Live) Note(f string, a ...any) {
	if !l.on() {
		if n, ok := l.Term.(interface{ Note(string, ...any) }); ok {
			n.Note(f, a...)
		} else {
			l.Term.Info(f, a...)
		}
		return
	}
	l.Board.Logf("%s", l.wrap("36", "   "+fmt.Sprintf(f, a...)))
}

// Progress: on the board every status message is a line of the log.
func (l *Live) Progress(msg string) {
	if !l.on() {
		l.Term.Progress(msg)
		return
	}
	l.Board.Logf("   %s", msg)
}

func (l *Live) AskDate(timeout time.Duration) (time.Time, bool, bool) {
	if !l.on() {
		return l.Term.AskDate(timeout)
	}
	l.Screen.Pause()
	d, exact, ok := l.Term.AskDate(timeout)
	l.Screen.Resume()
	if ok {
		l.Board.Logf("   Date entered: %s", d.Format("02.01.2006 15:04"))
	} else {
		l.Board.Logf("   No date entered")
	}
	return d, exact, ok
}

// Choose asks on the plain terminal, the board paused while it is up.
func (l *Live) Choose(q string, options []string, none string, preset int, timeout time.Duration) int {
	if !l.on() {
		return l.Term.Choose(q, options, none, preset, timeout)
	}
	l.Screen.Pause()
	i := l.Term.Choose(q, options, none, preset, timeout)
	l.Screen.Resume()
	return i
}

func (l *Live) Confirm(q string, timeout time.Duration, onTimeout bool) bool {
	if !l.on() {
		return l.Term.Confirm(q, timeout, onTimeout)
	}
	l.Screen.Pause()
	yes := l.Term.Confirm(q, timeout, onTimeout)
	l.Screen.Resume()
	ans := "no"
	if yes {
		ans = "yes"
	}
	l.Board.Logf("   %s %s", q, ans)
	return yes
}

// the sources (app.Board)

func (l *Live) Sources(names []string) {
	l.Board.Do(func(b *Board) {
		b.Sources = nil
		l.sources, l.since = map[string]*Source{}, map[*Source]time.Time{}
		for _, n := range names {
			s := &Source{Name: n}
			b.Sources = append(b.Sources, s)
			l.sources[n] = s
		}
	})
}

func (l *Live) SourceStart(name string) {
	l.start()
	l.Board.Do(func(b *Board) {
		s := l.sources[name]
		if s == nil {
			return
		}
		s.State, s.Result = Running, ""
		l.since[s] = time.Now()
		b.Owner, b.Dates, b.Scans, b.Scan, b.Post, b.Load = s, nil, nil, nil, nil, nil
		b.Conns, b.MaxConns, b.Articles = 0, 0, 0
		l.used, l.dates = nil, map[string]*liveDates{}
	})
}

func (l *Live) SourceDone(name, result string, found bool) {
	l.Board.Do(func(b *Board) {
		s := l.sources[name]
		if s == nil {
			return
		}
		s.State, s.Result, s.Took = Nothing, result, time.Since(l.since[s])
		if found {
			s.State = Done
		}
		b.Conns = 0
	})
}

func (l *Live) Watcher() engines.Watcher { return l }

// the direct search (engines.Watcher)

func (l *Live) Connections(used func() (int, int)) {
	l.Board.Do(func(*Board) { l.used = used })
}

// liveDates: what the board knows of one group's date lookup.
type liveDates struct {
	d           *Dates
	first, last int
	targets     []time.Time
	pts         map[int]*livePoint
}

type livePoint struct {
	date   time.Time
	out    int  // probes not answered yet
	probed bool // dated by a probe (not only cached)
	none   bool // probed, no date
}

var _ search.Watcher = (*Live)(nil)

func (l *Live) DatesStart(group string, first, last int, targets []time.Time, cached []search.DatePoint) {
	l.Board.Do(func(b *Board) {
		ld := &liveDates{d: &Dates{Group: group, Target: targetText(targets), First: int64(first), Last: int64(last)}, first: first, last: last,
			targets: targets, pts: map[int]*livePoint{}}
		for _, p := range cached {
			if p.Article > first && p.Article < last && !p.Date.IsZero() {
				ld.pts[p.Article] = &livePoint{date: p.Date}
			}
		}
		ld.d.Cached = len(ld.pts) > 0
		if l.dates == nil {
			l.dates = map[string]*liveDates{}
		}
		l.dates[group] = ld
		replaced := false
		for i, d := range b.Dates {
			if d.Group == group {
				b.Dates[i], replaced = ld.d, true
			}
		}
		if !replaced {
			b.Dates = append(b.Dates, ld.d)
		}
		ld.update()
	})
}

func (l *Live) DateProbe(group string, n int) {
	l.Board.Do(func(*Board) {
		ld := l.dates[group]
		if ld == nil {
			return
		}
		p := ld.pts[n]
		if p == nil {
			p = &livePoint{}
			ld.pts[n] = p
		}
		p.out++
		ld.d.Sent++
		ld.update()
	})
}

func (l *Live) DateAnswer(group string, n int, date time.Time) {
	l.Board.Do(func(*Board) {
		ld := l.dates[group]
		if ld == nil || ld.pts[n] == nil {
			return
		}
		p := ld.pts[n]
		p.out = max(0, p.out-1)
		switch {
		case !date.IsZero():
			p.date, p.probed, p.none = date, true, false
		case !p.probed:
			p.none = true
		}
		ld.update()
	})
}

func (l *Live) DatesDone(group string, res []search.Bracket, err error) {
	l.Board.Do(func(*Board) {
		ld := l.dates[group]
		if ld == nil {
			return
		}
		for _, p := range ld.pts {
			p.out = 0
		}
		ld.update()
		d := ld.d
		d.Done, d.DoneAt = true, time.Now()
		switch {
		case err != nil:
			d.Result = "failed"
		case len(res) >= 2:
			d.Result = fmt.Sprintf("window %s articles", short(float64(res[1].High.Article-res[0].Low.Article+1)))
		case len(res) == 1:
			d.Result = "article " + group64(res[0].Low.Article)
		}
		// the article the dial ends on: that of the post's date (the centre, see update)
		if len(res) > 0 {
			r := res[min(2, len(res)-1)]
			d.Article = int64((r.Low.Article + r.High.Article) / 2)
		}
	})
}

func group64(n int) string { return group(int64(n)) }

func targetText(ts []time.Time) string {
	switch len(ts) {
	case 0:
		return ""
	case 1:
		return ts[0].Format("02.01. 15:04")
	}
	return ts[0].Format("02.01. 15:04") + "–" + ts[1].Format("02.01. 15:04")
}

// update draws the probes: the points that bracket a date bold, the others grey; the
// range from below the first date to above the second is the one zoomed.
func (ld *liveDates) update() {
	type kp struct {
		n int
		t time.Time
	}
	var known []kp
	inFlight := 0
	for n, p := range ld.pts {
		inFlight += p.out
		if !p.date.IsZero() && !p.none {
			known = append(known, kp{n, p.date})
		}
	}
	sort.Slice(known, func(i, j int) bool { return known[i].n < known[j].n })
	// bracket: the last point before t and the first at or after it (-1: a group end)
	bracket := func(t time.Time) (lo, hi int) {
		lo, hi = -1, -1
		for i, k := range known {
			if !k.t.Before(t) {
				return lo, i
			}
			lo = i
		}
		return lo, -1
	}
	near := map[int]bool{}
	for _, t := range ld.targets {
		lo, hi := bracket(t)
		if lo >= 0 {
			near[known[lo].n] = true
		}
		if hi >= 0 {
			near[known[hi].n] = true
		}
	}
	span := float64(max(1, ld.last-ld.first))
	pos := func(n int) float64 { return float64(n-ld.first) / span }
	d := ld.d
	d.Probes = d.Probes[:0]
	for n, p := range ld.pts {
		st := Far
		switch {
		case p.out > 0:
			st = Asking
		case near[n]:
			st = Near
		case p.none:
			continue
		}
		d.Probes = append(d.Probes, Probe{Pos: pos(n), State: st})
	}
	d.InFlight = inFlight
	if len(ld.targets) == 0 {
		return
	}
	// the dial: the bracket around the post's date (the third target, the centre; a day
	// link has a fourth, its second start)
	want := ld.targets[min(2, len(ld.targets)-1)]
	d.Want = want
	wlo, whi := bracket(want)
	d.LoArt, d.HiArt, d.LoAt, d.HiAt = 0, 0, time.Time{}, time.Time{}
	if wlo >= 0 {
		d.LoArt, d.LoAt = int64(known[wlo].n), known[wlo].t
	}
	if whi >= 0 {
		d.HiArt, d.HiAt = int64(known[whi].n), known[whi].t
	}
	tLo, tHi := ld.targets[0], ld.targets[0]
	if len(ld.targets) > 1 {
		tHi = ld.targets[1]
	}
	lo, _ := bracket(tLo)
	_, hi := bracket(tHi)
	d.Lo, d.Hi, d.LoText, d.HiText = 0, 1, "start of the group", "newest article"
	if lo >= 0 {
		d.Lo = pos(known[lo].n)
		d.LoText = fmt.Sprintf("%s (%s)", known[lo].t.Format("02.01. 15:04"), Ago(known[lo].t.Sub(tLo)))
	}
	if hi >= 0 {
		d.Hi = pos(known[hi].n)
		d.HiText = fmt.Sprintf("%s (%s)", known[hi].t.Format("02.01. 15:04"), Ago(known[hi].t.Sub(tHi)))
	}
}

func (l *Live) scanOf(group string) *Scan {
	for _, sc := range l.Board.Scans {
		if sc.Group == group {
			return sc
		}
	}
	return nil
}

func (l *Live) ScanStart(group string, first, last, center int, skip [2]int) {
	l.Board.Do(func(b *Board) {
		sc := &Scan{Group: group, First: int64(first), Last: int64(last), Center: int64(center), Start: "start"}
		if skip[1] > 0 {
			sc.Read = []Span{{int64(skip[0]), int64(skip[1])}}
			sc.Note = "the middle was read before"
		}
		replaced := false
		for i, o := range b.Scans {
			if o.Group == group {
				b.Scans[i], replaced = sc, true
			}
		}
		if !replaced {
			b.Scans = append(b.Scans, sc)
		}
		b.Scan, b.Load = sc, nil
	})
}

// gap: hits closer than this are kept as one span (far below one cell of the bar)
func (sc *Scan) gap() int64 { return max(1, (sc.Last-sc.First)/2000) }

func (l *Live) ScanSample(group string, first, last, hit int) {
	l.Board.Do(func(*Board) {
		if sc := l.scanOf(group); sc != nil {
			sc.Samples = append(sc.Samples, Span{int64(first), int64(last)})
			if hit > 0 {
				sc.Hits = addSpan(sc.Hits, Span{int64(hit), int64(hit)}, sc.gap())
				sc.HitN++
			}
		}
	})
}

func (l *Live) ScanRead(group string, first, last int) {
	l.Board.Do(func(*Board) {
		if sc := l.scanOf(group); sc != nil {
			sc.Read = addSpan(sc.Read, Span{int64(first), int64(last)}, 1)
		}
	})
}

func (l *Live) ScanHit(group string, n int) {
	l.Board.Do(func(*Board) {
		if sc := l.scanOf(group); sc != nil {
			sc.Hits = addSpan(sc.Hits, Span{int64(n), int64(n)}, sc.gap())
			sc.HitN++
		}
	})
}

func (l *Live) ScanPost(group string, files []match.FileProgress, total int) {
	l.Board.Do(func(b *Board) {
		if l.scanOf(group) == nil || len(files) == 0 {
			return // a group without the post: the post found before stays shown
		}
		total = max(total, len(files))
		p := &Post{Files: make([]FileState, total)}
		of := 0
		for _, f := range files {
			p.Segments += f.Segments
			of += f.Total
			if f.Number < 1 || f.Number > total {
				continue
			}
			if f.Segments >= f.Total {
				p.Files[f.Number-1] = Complete
			} else {
				p.Files[f.Number-1] = Partial
			}
		}
		if len(files) == total {
			p.Of = of
		}
		b.Post, l.scanOf(group).Post = p, p
	})
}

func (l *Live) ScanNote(group, note string) {
	l.Board.Do(func(*Board) {
		if sc := l.scanOf(group); sc != nil {
			sc.Note = note
		}
	})
}

func (l *Live) ScanDone(group string, err error) {
	l.Board.Do(func(*Board) {
		if sc := l.scanOf(group); sc != nil {
			sc.Note, sc.Done = "", true
			if err != nil {
				sc.Note = "stopped: " + err.Error()
			}
		}
	})
}

// addSpan adds s to the sorted list, merging spans closer than gap.
func addSpan(list []Span, s Span, gap int64) []Span {
	i := sort.Search(len(list), func(i int) bool { return list[i].To+gap >= s.From })
	if i < len(list) && list[i].From <= s.To+gap {
		// merge with i and every following span it reaches
		list[i].From, list[i].To = min(list[i].From, s.From), max(list[i].To, s.To)
		j := i + 1
		for j < len(list) && list[j].From <= list[i].To+gap {
			list[i].To = max(list[i].To, list[j].To)
			j++
		}
		return append(list[:i+1], list[j:]...)
	}
	list = append(list, Span{})
	copy(list[i+1:], list[i:])
	list[i] = s
	return list
}

func (l *Live) LoadQueued(group string, first, last int) {
	l.Board.Do(func(b *Board) {
		sc := l.scanOf(group)
		if sc == nil {
			return
		}
		ld := sc.Load
		if ld == nil {
			ld = &Load{Group: group, First: int64(first), Last: int64(last)}
			sc.Load = ld
		}
		b.Load = ld
		ld.First, ld.Last = min(ld.First, int64(first)), max(ld.Last, int64(last))
		ld.Ranges = append(ld.Ranges, Span{int64(first), int64(last)})
	})
}

func (l *Live) LoadRead(group string, first, last int) {
	l.Board.Do(func(b *Board) {
		if sc := l.scanOf(group); sc != nil && sc.Load != nil {
			sc.Load.Read = addSpan(sc.Load.Read, Span{int64(first), int64(last)}, 1)
		}
	})
}
