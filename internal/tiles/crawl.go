package tiles

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/match"
	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/pool"
	"github.com/baunauhau/nzblnk-turbo/internal/search"
	"github.com/baunauhau/nzblnk-turbo/internal/share"
)

// CrawlSource marks shards read from a news server.
const CrawlSource = "crawl"

// Job kinds.
const (
	KindMap   = "map"   // look up where the months of a group start (date points): all, or Job.Month's year or month
	KindCrawl = "crawl" // read the days of a month not read yet (or one day)
	// KindDays: a date point in every day of a year or a month (Job.Month is YYYY or
	// YYYY-MM), into the date cache the direct search starts its lookup from
	KindDays = "days"
)

// Job states.
const (
	StateQueued    = "queued"
	StatePaused    = "paused"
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
	// Spans: several at once (the page's "load all": every month not read yet)
	Spans []string `json:"spans,omitempty"`
}

// Job is one step of the pipeline, as the page shows it.
type Job struct {
	ID    int    `json:"id"`
	Kind  string `json:"kind"`
	Group string `json:"group"`
	Month string `json:"month,omitempty"`
	Day   int    `json:"day,omitempty"` // 0 = the days of the month not read yet
	State string `json:"state"`
	Read  int64  `json:"read"`  // articles read
	Total int64  `json:"total"` // articles to read (0 = not known yet)
	Names int64  `json:"names"` // names kept so far
	// Yielding: a search from a link runs, the job uses only a few connections
	Yielding bool      `json:"yielding,omitempty"`
	Note     string    `json:"note,omitempty"`
	Error    string    `json:"error,omitempty"`
	Started  time.Time `json:"started,omitzero"`
	Ended    time.Time `json:"ended,omitzero"`
	pausing  bool
	forced   bool // Force: the next to run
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
	// Share, if set, is the cache folder where searches from links mark themselves (package
	// share): while one runs on Host, jobs use only YieldConns connections
	Share      string
	YieldConns int // default 2
	// Others (optional): the connections another program (a downloader) holds on Host's
	// provider now; jobs leave them free: at most MaxConns minus these, at least one.
	// Asked about once a second: it should answer from a cache.
	Others func() int
	// Hedge: when a part is given a second copy and when a copy that gets no lines is
	// given up (zero: defaults)
	Hedge Hedge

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

type progress struct {
	read, total, names atomic.Int64
	yielding           atomic.Bool
}

// NewCrawler returns a crawler; Run must be started for jobs to run.
func NewCrawler(st *Store, cfg nntp.Config, host string, maxConns int, dates func(string) search.DateCache) *Crawler {
	c := &Crawler{Store: st, NNTP: cfg, Host: host, MaxConns: maxConns, Dates: dates, wake: make(chan struct{}, 1),
		live: map[int]*progress{}, points: map[string][]search.DatePoint{}}
	c.conns.Store(int32(maxConns)) // all of them: a search from a link still gets its own (share)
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
	if len(s.Spans) > 0 {
		if len(s.Spans) > 1000 {
			return nil, errors.New("too many at once")
		}
		var all []Job
		for _, sp := range s.Spans {
			jobs, err := c.Add(JobSpec{Kind: s.Kind, Group: s.Group, Span: sp})
			if err != nil {
				return all, err
			}
			all = append(all, jobs...)
		}
		return all, nil
	}
	s.Group = strings.ToLower(strings.TrimSpace(s.Group))
	if !safeGroup.MatchString(s.Group) {
		return nil, errors.New("not a group name")
	}
	var crawl []Job
	switch s.Kind {
	case KindMap, KindDays:
		cur := MonthOf(c.now())
		ok := len(s.Span) == 4 && s.Span <= cur[:4]
		if len(s.Span) == 7 {
			ok = Days(s.Span) > 0 && s.Span <= cur
		}
		if !ok {
			if s.Kind == KindMap && s.Span == "" {
				break // every month
			}
			return nil, errors.New("map a year (YYYY) or a month (YYYY-MM) up to now")
		}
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
		add(&Job{Kind: KindMap, Group: s.Group, Month: s.Span})
	}
	if s.Kind == KindDays {
		add(&Job{Kind: KindDays, Group: s.Group, Month: s.Span})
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
			out[i].Yielding = p.yielding.Load()
		}
	}
	return out
}

// Pause stops a running job (the days it has read are kept) or holds a queued one.
func (c *Crawler) Pause(id int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, j := range c.jobs {
		if j.ID != id {
			continue
		}
		switch j.State {
		case StateQueued:
			j.State = StatePaused
		case StateRunning:
			j.pausing = true
			if c.cancel != nil {
				c.cancel()
			}
		}
	}
}

// Resume queues a paused job again: it reads the days not read yet.
func (c *Crawler) Resume(id int) {
	c.mu.Lock()
	for _, j := range c.jobs {
		if j.ID == id && j.State == StatePaused {
			j.State, j.Note = StateQueued, ""
		}
	}
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// Force runs a queued or paused job at once: a running job is paused (the days it has read
// are kept; resume it to go on) and this one runs next.
func (c *Crawler) Force(id int) {
	c.mu.Lock()
	found := false
	for _, j := range c.jobs {
		if j.ID == id && (j.State == StateQueued || j.State == StatePaused) {
			j.State, j.Note, j.forced, found = StateQueued, "", true, true
		}
	}
	if found {
		for _, j := range c.jobs {
			if j.State == StateRunning && j.ID != id {
				j.pausing = true
				if c.cancel != nil {
					c.cancel()
				}
			}
		}
	}
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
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
		case StateQueued, StatePaused:
			j.State, j.Ended = StateCancelled, c.now()
		case StateRunning:
			j.pausing = false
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
		case j.pausing && errors.Is(err, context.Canceled):
			j.State, j.pausing, j.Ended = StatePaused, false, time.Time{}
			j.Note = "paused: the days done are in the index"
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
	for _, forced := range []bool{true, false} {
		for _, j := range c.jobs {
			if j.State == StateQueued && (j.forced || !forced) {
				j.State, j.Started, j.forced = StateRunning, c.now(), false
				return j
			}
		}
	}
	return nil
}

func (c *Crawler) run(ctx context.Context, j *Job, p *progress) (string, error) {
	conns := c.Connections()
	// the connections in use: fewer while a search from a link runs on the same server
	limit := &atomic.Int32{}
	// idle connections close soon: places given away must be free on the server
	pl := pool.New(pool.Config{MaxConns: conns, IdleClose: 3 * time.Second, NNTP: c.NNTP})
	defer pl.Close()
	update := func() {
		lim := conns
		if c.Share != "" && share.Searching(c.Share, c.Host) {
			few := c.YieldConns
			if few <= 0 {
				few = 2
			}
			lim = min(conns, few)
		}
		if c.Others != nil {
			if n := c.Others(); n > 0 {
				lim = min(lim, max(1, c.MaxConns-n))
			}
		}
		limit.Store(int32(lim))
		pl.SetMax(lim) // hedged copies and date probes too
		p.yielding.Store(lim < conns)
		if c.Share != "" {
			share.Reading(c.Share, c.Host, lim)
		}
	}
	update()
	stop := make(chan struct{})
	defer func() {
		close(stop)
		if c.Share != "" {
			share.Reading(c.Share, c.Host, 0)
		}
	}()
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				update()
			case <-stop:
				return
			}
		}
	}()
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
	switch j.Kind {
	case KindMap:
		return c.mapGroup(ctx, pl, dc, j, p, info, conns, limit)
	case KindDays:
		return c.mapDays(ctx, pl, dc, j, p, info, conns, limit)
	}
	return c.crawl(ctx, pl, dc, j, p, info, conns, limit)
}

// mapGroup looks up where every month starts, from the first one the view shows to now.
func (c *Crawler) mapGroup(ctx context.Context, pl *pool.Pool, dc search.DateCache, j *Job, p *progress, info nntp.GroupInfo, conns int, limit *atomic.Int32) (string, error) {
	first, _ := MonthStart(FirstMonth)
	end := c.now()
	switch len(j.Month) { // only a year (its 12 starts and the next year's) or a month (its two ends)
	case 4:
		first, _ = MonthStart(j.Month + "-01")
		end = first.AddDate(1, 0, 1)
	case 7:
		first, _ = MonthStart(j.Month)
		end = first.AddDate(0, 1, 1)
	}
	var targets []time.Time
	for t := first; t.Before(end) && t.Before(c.now()); t = t.AddDate(0, 1, 0) {
		targets = append(targets, t)
	}
	p.total.Store(int64(len(targets)))
	c.mu.Lock()
	c.points[j.Group] = nil // the group shows on the page at once
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.points, j.Group)
		c.mu.Unlock()
	}()
	// a month's start to within 12 hours is enough for its article count (a read of
	// days looks up the days more closely)
	if _, err := search.Dates(ctx, pl, search.DateOptions{Group: j.Group, First: info.First, Last: info.Last,
		Workers: conns, Tolerance: 12 * time.Hour, Cache: dc, Cap: limit, Watch: &mapWatch{c: c, p: p, targets: targets}}, targets); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d months mapped, %s articles in the group", len(targets), short(info.Last-info.First+1)), nil
}

// mapDays looks up a date point in every slot of the date cache (index.SlotHours) of the
// days of the job's year or month that has none yet (days over, UTC), a month at a time,
// so a pause keeps the months done. Each slot's middle is looked up to within half a slot:
// the points around it lie in the slot.
func (c *Crawler) mapDays(ctx context.Context, pl *pool.Pool, dc search.DateCache, j *Job, p *progress, info nntp.GroupInfo, conns int, limit *atomic.Int32) (string, error) {
	months := []string{j.Month}
	if len(j.Month) == 4 {
		months = nil
		for m := 1; m <= 12; m++ {
			months = append(months, fmt.Sprintf("%s-%02d", j.Month, m))
		}
	}
	slot := int64(index.SlotHours * 3600)
	have := map[int64]bool{}
	for _, pt := range dc.Points(j.Group) {
		have[pt.Date.Unix()/slot] = true
	}
	today := c.now().UTC().Truncate(24 * time.Hour)
	var todo [][]time.Time
	total := 0
	for _, m := range months {
		start, err := MonthStart(m)
		if err != nil {
			continue
		}
		var ts []time.Time
		for d := start; d.Before(start.AddDate(0, 1, 0)) && d.Before(today); d = d.AddDate(0, 0, 1) {
			for s := d; s.Before(d.Add(24 * time.Hour)); s = s.Add(time.Duration(slot) * time.Second) {
				if !have[s.Unix()/slot] {
					ts = append(ts, s.Add(time.Duration(slot)*time.Second/2))
				}
			}
		}
		if len(ts) > 0 {
			todo = append(todo, ts)
			total += len(ts)
		}
	}
	if total == 0 {
		return "every day has its date points already", nil
	}
	p.total.Store(int64(total))
	done, outside := 0, 0
	for _, ts := range todo {
		res, err := search.Dates(ctx, pl, search.DateOptions{Group: j.Group, First: info.First, Last: info.Last,
			Workers: conns, Tolerance: time.Duration(slot) * time.Second / 2, MinSpan: 100, Cache: dc, Cap: limit}, ts)
		if err != nil {
			return "", err
		}
		for _, b := range res { // a day before the group's oldest article, or after the newest
			if b.Low.Date.IsZero() || b.High.Date.IsZero() {
				outside++
			}
		}
		done += len(ts)
		p.read.Store(int64(done))
	}
	note := fmt.Sprintf("%d points mapped (%d a day)", total-outside, 24/index.SlotHours)
	if outside > 0 {
		note += fmt.Sprintf(", %d outside the articles the server keeps", outside)
	}
	return note, nil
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
func (c *Crawler) crawl(ctx context.Context, pl *pool.Pool, dc search.DateCache, j *Job, p *progress, info nntp.GroupInfo, conns int, limit *atomic.Int32) (string, error) {
	start, _ := MonthStart(j.Month)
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
		Workers: conns, Tolerance: 10 * time.Minute, MinSpan: 1000, Cache: dc, Cap: limit}, targets)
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
	// each day is read in pieces of 20,000 and written to the index as soon as all its
	// pieces are in, so a pause or a cancel keeps the days done (a day read on its own
	// reads a few hundred articles around its edges twice)
	var ranges []nntp.Range
	var owner []int
	pending := map[int]int{}
	var empty uint64
	for _, d := range want {
		a0, a1 := from(day(d)), upto(day(d+1))
		if a1 < a0 {
			empty |= 1 << (d - 1)
			continue
		}
		for a := a0; a <= a1; a += 20_000 {
			ranges = append(ranges, nntp.Range{First: a, Last: min(a+19_999, a1)})
			owner = append(owner, d)
			pending[d]++
		}
	}
	var total int64
	for _, r := range ranges {
		total += int64(r.Last - r.First + 1)
	}
	p.total.Store(total)
	put := func(days uint64, articles int64, recs []Record) error {
		_, err := c.Store.Put(Shard{Header: Header{Group: j.Group, Month: j.Month, HashBits: MaxHashBits, Days: days,
			Articles: articles, Source: CrawlSource}, Records: recs})
		return err
	}
	if empty != 0 {
		if err := put(empty, 0, nil); err != nil {
			return "", err
		}
	}
	var mu sync.Mutex
	perDay := map[int]*names{}
	dayPts := map[int][]search.DatePoint{} // date points from the lines read, per day
	articles := map[int]int64{}
	var done uint64
	var kept int64
	var putErr error
	commit := func(d int, lines []seenLine, n int64) {
		mu.Lock()
		defer mu.Unlock()
		x := perDay[d]
		if x == nil {
			x = newNames(p)
			perDay[d] = x
		}
		for _, l := range lines {
			x.add(l.hashes, l.date)
		}
		dayPts[d] = append(dayPts[d], slotPoints(lines)...)
		articles[d] += n
		if pending[d]--; pending[d] > 0 {
			return
		}
		recs := x.records(start, 1<<(d-1))
		if err := put(1<<(d-1), articles[d], recs); err != nil && putErr == nil {
			putErr = err
		}
		// the dates read fill the date cache: a point in every slot of the day, if the day
		// gave names worth keeping
		if len(recs) > 0 && len(dayPts[d]) > 0 {
			dc.Add(j.Group, dayPts[d])
		}
		delete(perDay, d)
		delete(dayPts, d)
		done |= 1 << (d - 1)
		kept += int64(len(recs))
		p.names.Store(kept)
	}
	err = readChunks(ctx, pl, j.Group, ranges, owner, conns, limit, p, c.hedge(), commit)
	c.Store.Compact(j.Group, j.Month) // the day shards of the month as one
	if err != nil {
		return "", err
	}
	if putErr != nil {
		return "", putErr
	}
	return fmt.Sprintf("%s: %d names from %s articles", dayList(done|empty), kept, short(int(p.read.Load()))), nil
}

// slotPoints: a date point for each slot of the date cache (index.SlotHours) the lines
// fall in, robust against wrong clocks: the median article and the median date of the
// slot's lines.
func slotPoints(lines []seenLine) []search.DatePoint {
	slot := int64(index.SlotHours * 3600)
	by := map[int64][]seenLine{}
	for _, l := range lines {
		if !l.date.IsZero() && l.article > 0 {
			k := l.date.Unix() / slot
			by[k] = append(by[k], l)
		}
	}
	var out []search.DatePoint
	for _, ls := range by {
		if len(ls) < 5 { // a few stray dates (reposts, wrong clocks): no point
			continue
		}
		arts := make([]int, len(ls))
		dates := make([]int64, len(ls))
		for i, l := range ls {
			arts[i], dates[i] = l.article, l.date.Unix()
		}
		slices.Sort(arts)
		slices.Sort(dates)
		out = append(out, search.DatePoint{Article: arts[len(arts)/2], Date: time.Unix(dates[len(dates)/2], 0)})
	}
	return out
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

func (x *names) add(hs []uint64, date time.Time) {
	x.mu.Lock()
	defer x.mu.Unlock()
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
func (x *names) records(start time.Time, days uint64) []Record {
	x.mu.Lock()
	defer x.mu.Unlock()
	out := make([]Record, 0, len(x.kept))
	for h, t := range x.kept {
		if !onDays(t, start, days) {
			continue // first seen on a day not read (beside a gap, or the day before)
		}
		m := uint16(0)
		if d := t.Sub(start); d > 0 {
			m = uint16(d / time.Minute)
		}
		out = append(out, Record{Hash: h, Minute: m})
	}
	return out
}

// dayEdge: a name first seen this close to a day that was read still counts for it (the
// server's order and the posters' clocks differ by minutes).
const dayEdge = time.Hour

// onDays tells whether t is on one of the days (of the month starting at start), give or
// take dayEdge; an article without a date counts.
func onDays(t, start time.Time, days uint64) bool {
	if t.IsZero() {
		return true
	}
	for _, u := range []time.Time{t, t.Add(-dayEdge), t.Add(dayEdge)} {
		if d := int(u.Sub(start).Hours() / 24); u.Sub(start) >= 0 && d < 31 && days&(1<<d) != 0 {
			return true
		}
	}
	return false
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
