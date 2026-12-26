package tiles

import (
	"context"
	"errors"
	"fmt"
	"html"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/match"
	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/nzb"
	"github.com/baunauhau/nzblnk-turbo/internal/pool"
	"github.com/baunauhau/nzblnk-turbo/internal/search"
)

// CrawlSource marks shards read from a news server.
const CrawlSource = "crawl"

// Job kinds.
const (
	KindMap   = "map"   // look up where every month of a group starts (date points)
	KindCrawl = "crawl" // read the days of a month not read yet (or one day)
)

// Job states.
const (
	StateQueued    = "queued"
	StateRunning   = "running"
	StateDone      = "done"
	StateCancelled = "cancelled"
	StateFailed    = "failed"
)

// JobSpec is what the page asks for: Span is a year (YYYY), a month (YYYY-MM) or a day
// (YYYY-MM-DD, UTC) to read; a map needs none.
type JobSpec struct {
	Kind  string `json:"kind"`
	Group string `json:"group"`
	Span  string `json:"span"`
}

// Job is one step of the pipeline, as the page shows it.
type Job struct {
	ID      int       `json:"id"`
	Kind    string    `json:"kind"`
	Group   string    `json:"group"`
	Month   string    `json:"month,omitempty"`
	Day     int       `json:"day,omitempty"` // 0 = the days of the month not read yet
	State   string    `json:"state"`
	Read    int64     `json:"read"`  // articles read
	Total   int64     `json:"total"` // articles to read (0 = not known yet)
	Names   int64     `json:"names"` // names kept so far
	Note    string    `json:"note,omitempty"`
	Error   string    `json:"error,omitempty"`
	Started time.Time `json:"started,omitzero"`
	Ended   time.Time `json:"ended,omitzero"`
}

// Crawler runs jobs one after another against one news server.
type Crawler struct {
	Store *Store
	NNTP  nntp.Config
	// Dates keeps the date points (the cache the direct search uses as well)
	Dates func(server string) search.DateCache
	Host  string
	// MaxConns: the most connections a job may use (the plan's limit for this program)
	MaxConns int
	Now      func() time.Time

	mu      sync.Mutex
	jobs    []*Job
	running *Job
	cancel  context.CancelFunc
	nextID  int
	wake    chan struct{}
	conns   atomic.Int32 // connections for the next job
	live    map[int]*progress
	points  map[string][]search.DatePoint // dates found by a running map, for the view
}

type progress struct{ read, total, names atomic.Int64 }

// NewCrawler returns a crawler; Run must be started for jobs to run.
func NewCrawler(st *Store, cfg nntp.Config, host string, maxConns int, dates func(string) search.DateCache) *Crawler {
	c := &Crawler{Store: st, NNTP: cfg, Host: host, MaxConns: maxConns, Dates: dates, wake: make(chan struct{}, 1),
		live: map[int]*progress{}, points: map[string][]search.DatePoint{}}
	c.conns.Store(int32(min(10, maxConns)))
	return c
}

// SetConnections sets the connections later jobs use (1..MaxConns).
func (c *Crawler) SetConnections(n int) int {
	n = max(1, min(n, c.MaxConns))
	c.conns.Store(int32(n))
	return n
}

// Connections is what later jobs use.
func (c *Crawler) Connections() int { return int(c.conns.Load()) }

func (c *Crawler) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Add queues the jobs for a spec: a year becomes its months (up to the current one); only
// days over (UTC) are read.
func (c *Crawler) Add(s JobSpec) ([]Job, error) {
	s.Group = strings.ToLower(strings.TrimSpace(s.Group))
	if !safeGroup.MatchString(s.Group) {
		return nil, errors.New("not a group name")
	}
	var crawl []Job
	switch s.Kind {
	case KindMap:
	case KindCrawl:
		cur := MonthOf(c.now())
		switch len(s.Span) {
		case 4:
			for m := 1; m <= 12; m++ {
				if mm := fmt.Sprintf("%s-%02d", s.Span, m); mm <= cur && Days(mm) > 0 {
					crawl = append(crawl, Job{Month: mm})
				}
			}
		case 7:
			if Days(s.Span) > 0 && s.Span <= cur {
				crawl = []Job{{Month: s.Span}}
			}
		case 10:
			if d, err := time.Parse(time.DateOnly, s.Span); err == nil {
				if !d.AddDate(0, 0, 1).After(c.now()) {
					crawl = []Job{{Month: MonthOf(d), Day: d.Day()}}
				} else {
					return nil, errors.New("this day is not over yet (UTC)")
				}
			}
		}
		if len(crawl) == 0 {
			return nil, errors.New("no such day, month or year")
		}
	default:
		return nil, errors.New("unknown kind")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []Job
	add := func(j *Job) {
		c.nextID++
		j.ID, j.State = c.nextID, StateQueued
		c.jobs = append(c.jobs, j)
		out = append(out, *j)
	}
	if s.Kind == KindMap {
		add(&Job{Kind: KindMap, Group: s.Group})
	}
	for _, cj := range crawl {
		add(&Job{Kind: KindCrawl, Group: s.Group, Month: cj.Month, Day: cj.Day})
	}
	if len(c.jobs) > 200 { // forget old finished jobs
		var keep []*Job
		for i, j := range c.jobs {
			if j.State == StateQueued || j.State == StateRunning || i >= len(c.jobs)-100 {
				keep = append(keep, j)
			}
		}
		c.jobs = keep
	}
	select {
	case c.wake <- struct{}{}:
	default:
	}
	return out, nil
}

// Jobs returns the pipeline, oldest first, with live progress.
func (c *Crawler) Jobs() []Job {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Job, len(c.jobs))
	for i, j := range c.jobs {
		out[i] = *j
		if p := c.live[j.ID]; p != nil {
			out[i].Read, out[i].Total, out[i].Names = p.read.Load(), p.total.Load(), p.names.Load()
		}
	}
	return out
}

// Cancel stops a running job or drops a queued one; id 0 cancels all.
func (c *Crawler) Cancel(id int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, j := range c.jobs {
		if id != 0 && j.ID != id {
			continue
		}
		switch j.State {
		case StateQueued:
			j.State, j.Ended = StateCancelled, c.now()
		case StateRunning:
			if c.cancel != nil {
				c.cancel()
			}
		}
	}
}

// Run works through the queue until ctx ends.
func (c *Crawler) Run(ctx context.Context) {
	for {
		j := c.next()
		if j == nil {
			select {
			case <-ctx.Done():
				return
			case <-c.wake:
				continue
			}
		}
		jctx, cancel := context.WithCancel(ctx)
		p := &progress{}
		c.mu.Lock()
		c.cancel = cancel
		c.live[j.ID] = p
		c.mu.Unlock()
		note, err := c.run(jctx, j, p)
		if err != nil && jctx.Err() != nil {
			err = context.Canceled // a cancel cuts connections: their errors mean the cancel
		}
		cancel()
		c.mu.Lock()
		j.Read, j.Total, j.Names = p.read.Load(), p.total.Load(), p.names.Load()
		delete(c.live, j.ID)
		c.cancel = nil
		j.Ended, j.Note = c.now(), note
		switch {
		case err == nil:
			j.State = StateDone
		case errors.Is(err, context.Canceled):
			j.State = StateCancelled
		default:
			j.State, j.Error = StateFailed, err.Error()
		}
		c.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
	}
}

func (c *Crawler) next() *Job {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, j := range c.jobs {
		if j.State == StateQueued {
			j.State, j.Started = StateRunning, c.now()
			return j
		}
	}
	return nil
}

func (c *Crawler) run(ctx context.Context, j *Job, p *progress) (string, error) {
	conns := c.Connections()
	cfg := c.NNTP
	pl := pool.New(pool.Config{MaxConns: conns, NNTP: cfg})
	defer pl.Close()
	conn, err := pl.Get(ctx, j.Group)
	if err != nil {
		return "", err
	}
	info, err := conn.Group(j.Group)
	pl.Put(conn)
	if err != nil {
		return "", err
	}
	dc := c.Dates(c.Host)
	if j.Kind == KindMap {
		return c.mapGroup(ctx, pl, dc, j, p, info, conns)
	}
	return c.crawl(ctx, pl, dc, j, p, info, conns)
}

// mapGroup looks up where every month starts, from the first one the view shows to now.
func (c *Crawler) mapGroup(ctx context.Context, pl *pool.Pool, dc search.DateCache, j *Job, p *progress, info nntp.GroupInfo, conns int) (string, error) {
	first, _ := MonthStart(FirstMonth)
	var targets []time.Time
	for t := first; t.Before(c.now()); t = t.AddDate(0, 1, 0) {
		targets = append(targets, t)
	}
	p.total.Store(int64(len(targets)))
	defer func() {
		c.mu.Lock()
		delete(c.points, j.Group)
		c.mu.Unlock()
	}()
	// a month's start to within 12 hours is enough for its article count (a read of
	// days looks up the days more closely)
	if _, err := search.Dates(ctx, pl, search.DateOptions{Group: j.Group, First: info.First, Last: info.Last,
		Workers: conns, Tolerance: 12 * time.Hour, Cache: dc, Watch: &mapWatch{c: c, p: p, targets: targets}}, targets); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d months mapped, %s articles in the group", len(targets), short(info.Last-info.First+1)), nil
}

func short(n int) string {
	switch {
	case n >= 1e9:
		return fmt.Sprintf("%.1f G", float64(n)/1e9)
	case n >= 1e6:
		return fmt.Sprintf("%.0f M", float64(n)/1e6)
	}
	return fmt.Sprint(n)
}

// crawl reads the days of a month not read yet (or one day) and stores a shard of the
// names seen twice. Days are found by their date: each run of days is read in one piece.
func (c *Crawler) crawl(ctx context.Context, pl *pool.Pool, dc search.DateCache, j *Job, p *progress, info nntp.GroupInfo, conns int) (string, error) {
	start, _ := MonthStart(j.Month)
	end := start.AddDate(0, 1, 0)
	have := DaysRead(c.Store, j.Group, j.Month)
	now := c.now()
	day := func(d int) time.Time { return start.AddDate(0, 0, d-1) } // start of day d
	var want []int
	for d := 1; d <= Days(j.Month); d++ {
		if (j.Day == 0 || d == j.Day) && have&(1<<(d-1)) == 0 && !day(d+1).After(now) {
			want = append(want, d)
		}
	}
	if len(want) == 0 {
		if j.Day != 0 || DayCount(have) == Days(j.Month) {
			return "already read", nil
		}
		return "no day over yet that is not read", nil
	}
	var targets []time.Time
	for _, d := range want {
		if len(targets) == 0 || !targets[len(targets)-1].Equal(day(d)) {
			targets = append(targets, day(d))
		}
		targets = append(targets, day(d+1))
	}
	res, err := search.Dates(ctx, pl, search.DateOptions{Group: j.Group, First: info.First, Last: info.Last,
		Workers: conns, Tolerance: 10 * time.Minute, MinSpan: 1000, Cache: dc}, targets)
	if err != nil {
		return "", err
	}
	at := map[time.Time]search.Bracket{}
	for _, b := range res {
		at[b.Target] = b
	}
	from := func(t time.Time) int { // the first article of the day starting at t (a little before)
		if b := at[t]; !b.Low.Date.IsZero() {
			return b.Low.Article
		}
		return info.First
	}
	upto := func(t time.Time) int { // the last article before t (a little after)
		if b := at[t]; !b.High.Date.IsZero() {
			return b.High.Article
		}
		return info.Last
	}
	var ranges []nntp.Range // in pieces of 20,000 for the workers
	var mask uint64
	for i := 0; i < len(want); {
		k := i
		for k+1 < len(want) && want[k+1] == want[k]+1 {
			k++
		}
		a0, a1 := from(day(want[i])), upto(day(want[k]+1))
		for a := a0; a <= a1; a += 20_000 {
			ranges = append(ranges, nntp.Range{First: a, Last: min(a+19_999, a1)})
		}
		for _, d := range want[i : k+1] {
			mask |= 1 << (d - 1)
		}
		i = k + 1
	}
	var total int64
	for _, r := range ranges {
		total += int64(r.Last - r.First + 1)
	}
	p.total.Store(total)
	names := newNames(p)
	per := 1
	work := make(chan []nntp.Range)
	go func() {
		defer close(work)
		for i := 0; i < len(ranges); i += per {
			select {
			case work <- ranges[i:min(i+per, len(ranges))]:
			case <-ctx.Done():
				return
			}
		}
	}()
	var wg sync.WaitGroup
	errs := make(chan error, conns)
	for w := 0; w < conns; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for batch := range work {
				if err := readBatch(ctx, pl, j.Group, batch, names); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	for err := range errs {
		return "", err
	}
	recs := names.records(start, end)
	if _, err := c.Store.Put(Shard{Header: Header{Group: j.Group, Month: j.Month, HashBits: MaxHashBits, Days: mask,
		Articles: p.read.Load(), Source: CrawlSource}, Records: recs}); err != nil {
		return "", err
	}
	p.names.Store(int64(len(recs)))
	what := dayList(mask)
	return fmt.Sprintf("%s: %d names from %s articles", what, len(recs), short(int(p.read.Load()))), nil
}

// readBatch reads the overview of some ranges on one connection; a broken connection is
// retried once on another.
func readBatch(ctx context.Context, pl *pool.Pool, group string, batch []nntp.Range, names *names) error {
	var err error
	for try := 0; try < 3; try++ {
		var conn *nntp.Conn
		conn, err = pl.Get(ctx, group)
		if err != nil {
			return err
		}
		done, last := 0, 0
		err = conn.OverviewPipelined(ctx, batch, func(i, num int, line []byte) error {
			done, last = i, num
			o, err := nzb.ParseOverview(string(line))
			if err == nil {
				names.add(html.UnescapeString(strings.ToValidUTF8(o.Subject, "")), o.Date)
			}
			return nil
		})
		if err == nil {
			pl.Put(conn)
			return nil
		}
		pl.Discard(conn)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// go on after the last article read
		batch = append([]nntp.Range(nil), batch[done:]...)
		if last >= batch[0].First {
			batch[0].First = last + 1
		}
		if batch[0].First > batch[0].Last {
			batch = batch[1:]
		}
		if len(batch) == 0 {
			return nil
		}
	}
	return err
}

// names collects the names of a read: only names seen at least twice are kept (single
// random subjects of obfuscated posts would otherwise fill the tile).
type names struct {
	mu     sync.Mutex
	p      *progress
	seen   map[uint64]nameSeen // this window
	kept   map[uint64]time.Time
	window int
}

type nameSeen struct {
	n     int
	first time.Time
}

func newNames(p *progress) *names {
	return &names{p: p, seen: map[uint64]nameSeen{}, kept: map[uint64]time.Time{}, window: 2_000_000}
}

func (x *names) add(subject string, date time.Time) {
	hs := index.SubjectHashes(subject)
	x.mu.Lock()
	defer x.mu.Unlock()
	x.p.read.Add(1)
	for _, h := range hs {
		if t, ok := x.kept[h]; ok {
			if !date.IsZero() && date.Before(t) {
				x.kept[h] = date
			}
			continue
		}
		s := x.seen[h]
		s.n++
		if s.first.IsZero() || (!date.IsZero() && date.Before(s.first)) {
			s.first = date
		}
		if s.n >= 2 {
			x.kept[h] = s.first
			delete(x.seen, h)
			x.p.names.Store(int64(len(x.kept)))
			continue
		}
		x.seen[h] = s
	}
	if len(x.seen) >= x.window {
		x.seen = map[uint64]nameSeen{} // names seen once in a whole window are dropped
	}
}

// records are the kept names, dated by their first article (minutes from the month's start;
// dates outside the month, from posters' clocks, are moved to its edge).
func (x *names) records(start, end time.Time) []Record {
	x.mu.Lock()
	defer x.mu.Unlock()
	last := uint16(end.Sub(start) / time.Minute)
	out := make([]Record, 0, len(x.kept))
	for h, t := range x.kept {
		m := uint16(0)
		if d := t.Sub(start); d > 0 {
			m = uint16(min(d/time.Minute, time.Duration(last-1)))
		}
		out = append(out, Record{Hash: h, Minute: m})
	}
	return out
}

// DaysRead returns the days of a month read so far.
func DaysRead(st *Store, group, month string) (days uint64) {
	sfs, err := st.shards(group)
	if err != nil {
		return 0
	}
	for _, sf := range sfs {
		if sf.header.Month == month {
			days |= sf.header.Days
		}
	}
	return days
}

// dayList writes a day mask as "days 1-5, 9".
func dayList(mask uint64) string {
	var parts []string
	for d := 1; d <= 31; d++ {
		if mask&(1<<(d-1)) == 0 {
			continue
		}
		e := d
		for e+1 <= 31 && mask&(1<<e) != 0 {
			e++
		}
		if e > d {
			parts = append(parts, fmt.Sprintf("%d-%d", d, e))
		} else {
			parts = append(parts, fmt.Sprint(d))
		}
		d = e
	}
	if len(parts) == 1 && !strings.Contains(parts[0], "-") {
		return "day " + parts[0]
	}
	return "days " + strings.Join(parts, ", ")
}

// mapWatch counts the months whose start is known to within the tolerance (read = months
// placed, from the answers so far: a month is placed once probes on both sides of its
// start are less than an hour apart).
type mapWatch struct {
	c       *Crawler
	p       *progress
	targets []time.Time
	mu      sync.Mutex
	pts     []search.DatePoint
}

func (w *mapWatch) DatesStart(group string, first, last int, targets []time.Time, cached []search.DatePoint) {
}
func (w *mapWatch) DateProbe(group string, n int) {}
func (w *mapWatch) DateAnswer(group string, n int, date time.Time) {
	if date.IsZero() {
		return
	}
	pt := search.DatePoint{Article: n, Date: date}
	w.c.mu.Lock()
	w.c.points[group] = append(w.c.points[group], pt)
	w.c.mu.Unlock()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pts = append(w.pts, pt)
	placed := 0
	for _, t := range w.targets {
		var lo, hi time.Time
		for _, pt := range w.pts {
			if !pt.Date.After(t) && (lo.IsZero() || pt.Date.After(lo)) {
				lo = pt.Date
			}
			if pt.Date.After(t) && (hi.IsZero() || pt.Date.Before(hi)) {
				hi = pt.Date
			}
		}
		if !lo.IsZero() && !hi.IsZero() && hi.Sub(lo) <= 24*time.Hour {
			placed++
		}
	}
	w.p.read.Store(int64(placed))
}
func (w *mapWatch) DatesDone(group string, res []search.Bracket, err error) {
	if err == nil {
		w.p.read.Store(w.p.total.Load())
	}
}
func (w *mapWatch) ScanStart(group string, first, last, center int, skip [2]int) {}
func (w *mapWatch) ScanSample(group string, first, last, hit int)                {}
func (w *mapWatch) ScanRead(group string, first, last int)                       {}
func (w *mapWatch) ScanHit(group string, n int)                                  {}
func (w *mapWatch) ScanPost(group string, files []match.FileProgress, total int) {}
func (w *mapWatch) ScanNote(group, note string)                                  {}
func (w *mapWatch) ScanDone(group string, err error)                             {}

// MapPoints returns the dates a running map has found so far, per group.
func (c *Crawler) MapPoints() map[string][]search.DatePoint {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string][]search.DatePoint{}
	for g, pts := range c.points {
		out[g] = append([]search.DatePoint(nil), pts...)
	}
	return out
}
