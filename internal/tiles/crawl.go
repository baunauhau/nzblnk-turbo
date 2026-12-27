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
	// KindCheck: samples of the days read (a year, a month, a day, or "" = every month of
	// the group): names they should have kept but did not are counted, and days missing
	// too many are queued to be read again
	KindCheck = "check"
)

// The check: three samples of checkLines lines a day; a day is read again when more than
// checkShare of the names its samples keep are not in the index, and at least checkMin.
const (
	checkLines = 3_000
	checkShare = 0.01
	checkMin   = 3
)

// readLane: the jobs that read overview lines (any server; the read lane).
func readLane(kind string) bool { return kind == KindCrawl || kind == KindCheck }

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
	// Server: the host a map runs on ("" = the first server); reads run on any
	Server string `json:"server,omitempty"`
	// Again: a read of days read before (they are replaced)
	Again bool `json:"again,omitempty"`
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
	// Server: the host of the server a map runs on ("" = the first); while it runs or after,
	// the server that runs or ran it
	Server     string `json:"server,omitempty"`
	Again      bool   `json:"again,omitempty"` // reads the days again, replacing them
	pausing    bool
	forced     bool // Force: the next to run
	overBudget bool // paused: its server read its budget
}

// Backend is a further news server the jobs run on as well (reads of any job; maps only
// when asked for by its host). Each has its own connections and date points.
type Backend struct {
	NNTP     nntp.Config
	Host     string
	MaxConns int
	// Budget: the most bytes it may read in this run of the index (0 = no limit): a plan
	// with a quota
	Budget int64
	Others func() int // as Crawler.Others, for its provider
	// From (YYYY-MM, "" = none): reads of the months from this one on run on this server
	// (while its budget lasts), earlier ones never: its overview reaches back only so far
	From string

	primary bool
	conns   *atomic.Int32
	// the connections each lane uses now (reads, dates), and whether a date job runs
	readLim, dateLim atomic.Int32
	datesBusy        atomic.Bool
	read             atomic.Int64 // bytes received (compressed, as on the line)
	wake             chan struct{}
}

// Read is the bytes the server sent in this run of the index.
func (b *Backend) Read() int64 { return b.read.Load() }

// over: its budget is used up.
func (b *Backend) over() bool { return b.Budget > 0 && b.read.Load() >= b.Budget }

// Crawler runs jobs one after another against one news server.
type Crawler struct {
	Store *Store
	NNTP  nntp.Config
	// Dates keeps the date points (the cache the direct search uses as well)
	Dates func(server string) search.DateCache
	Host  string
	// FullLines: reads whole overview lines (each with its date) instead of only the
	// subjects and then the date of each kept name's first article
	FullLines bool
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
	// More: further servers that run jobs at the same time (set before Run)
	More []*Backend

	mu      sync.Mutex
	jobs    []*Job
	running *Job
	cancels map[int]context.CancelFunc // of the running jobs
	all     []*Backend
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
		cancels: map[int]context.CancelFunc{}, live: map[int]*progress{}, points: map[string][]search.DatePoint{}}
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
			jobs, err := c.Add(JobSpec{Kind: s.Kind, Group: s.Group, Span: sp, Server: s.Server})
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
	case KindCrawl, KindCheck:
		cur := MonthOf(c.now())
		switch len(s.Span) {
		case 0:
			if s.Kind == KindCheck { // every month of the group with a day read
				for _, m := range monthsRead(c.Store, s.Group) {
					crawl = append(crawl, Job{Month: m})
				}
				if len(crawl) == 0 {
					return nil, errors.New("no day of this group is read yet")
				}
			}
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
	c.backends()
	c.mu.Lock()
	defer c.mu.Unlock()
	if s.Server != "" && c.backendOf(s.Server) == nil {
		return nil, errors.New("no such server for the index: " + s.Server)
	}
	var out []Job
	add := func(j *Job) {
		c.nextID++
		j.ID, j.State = c.nextID, StateQueued
		c.jobs = append(c.jobs, j)
		out = append(out, *j)
	}
	if s.Kind == KindMap {
		add(&Job{Kind: KindMap, Group: s.Group, Month: s.Span, Server: s.Server})
	}
	if s.Kind == KindDays {
		add(&Job{Kind: KindDays, Group: s.Group, Month: s.Span, Server: s.Server})
	}
	for _, cj := range crawl {
		kind := KindCrawl
		if s.Kind == KindCheck {
			kind = KindCheck
		}
		add(&Job{Kind: kind, Group: s.Group, Month: cj.Month, Day: cj.Day, Again: s.Again && kind == KindCrawl})
	}
	if len(c.jobs) > 200 { // forget old finished jobs
		var keep []*Job
		for i, j := range c.jobs {
			if j.State == StateQueued || j.State == StateRunning || j.State == StatePaused || i >= len(c.jobs)-100 {
				keep = append(keep, j)
			}
		}
		c.jobs = keep
	}
	c.signal()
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
			if f := c.cancels[j.ID]; f != nil {
				f()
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
	c.signal()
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
		var target, pause *Job
		for _, j := range c.jobs {
			if j.ID == id {
				target = j
			}
		}
		for _, j := range c.jobs {
			b := c.backendOf(j.Server)
			if j.State != StateRunning || j.ID == id || b == nil || !b.canRun(target) || laneOf(j) != laneOf(target) {
				continue
			}
			if pause == nil || j.Started.After(pause.Started) {
				pause = j // the one started last
			}
		}
		if pause != nil {
			pause.pausing = true
			if f := c.cancels[pause.ID]; f != nil {
				f()
			}
		}
	}
	c.mu.Unlock()
	c.signal()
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
			if f := c.cancels[j.ID]; f != nil {
				f()
			}
		}
	}
}

// signal wakes the servers waiting for a job.
func (c *Crawler) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
	for _, b := range c.all {
		select {
		case b.wake <- struct{}{}:
		default:
		}
	}
}

// backends: the first server (from the Crawler's fields) and the further ones.
func (c *Crawler) backends() []*Backend {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.all == nil {
		first := &Backend{NNTP: c.NNTP, Host: c.Host, MaxConns: c.MaxConns, Others: c.Others, primary: true, conns: &c.conns, wake: c.wake}
		c.all = append([]*Backend{first}, c.More...)
		for _, b := range c.all {
			b.NNTP.Counter = &b.read
			if b.conns == nil {
				b.conns = &atomic.Int32{}
				b.conns.Store(int32(b.MaxConns))
			}
			if b.wake == nil {
				b.wake = make(chan struct{}, 1)
			}
		}
	}
	return c.all
}

// Servers: the servers jobs run on, the first first.
func (c *Crawler) Servers() []*Backend { return c.backends() }

// backendOf is the server of a host ("" = the first); nil = none. Call with c.mu held or
// after backends.
func (c *Crawler) backendOf(host string) *Backend {
	for _, b := range c.all {
		if b.Host == host || (host == "" && b.primary) {
			return b
		}
	}
	return nil
}

// Two lanes run on each server at once: reads, and date jobs beside them on a few
// connections (a date job sends small requests and waits for answers: alone it leaves the
// line nearly idle).
const (
	laneRead = iota
	laneDates
)

func laneOf(j *Job) int {
	if readLane(j.Kind) {
		return laneRead
	}
	return laneDates
}

// dateConns: the connections of the date lane (of conns in all).
func dateConns(conns int) int { return max(2, min(8, conns/6)) }

// canRun: a read runs on any server whose budget is not used up; a map only on its own.
func (b *Backend) canRun(j *Job) bool {
	if j == nil || b.over() {
		return false
	}
	if readLane(j.Kind) {
		return true
	}
	return j.Server == b.Host || (j.Server == "" && b.primary)
}

// Run works through the queue until ctx ends, on every server at once.
func (c *Crawler) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, b := range c.backends() {
		for _, lane := range []int{laneRead, laneDates} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				c.runOn(ctx, b, lane)
			}()
		}
	}
	wg.Wait()
}

// runOn runs the jobs of one lane on one server; its connections stay open from one job
// to the next (a new set for every job cost the logins each time).
func (c *Crawler) runOn(ctx context.Context, b *Backend, lane int) {
	most := b.MaxConns
	if lane == laneDates {
		most = dateConns(b.MaxConns)
	}
	// idle connections close soon: places given away must be free on the server
	pl := pool.New(pool.Config{MaxConns: max(1, most), IdleClose: 3 * time.Second, NNTP: b.NNTP})
	defer pl.Close()
	for {
		j := c.next(b, lane)
		if j == nil {
			select {
			case <-ctx.Done():
				return
			case <-b.wake:
				continue
			case <-time.After(5 * time.Second): // a budget, another server's job ending
				continue
			}
		}
		jctx, cancel := context.WithCancel(ctx)
		p := &progress{}
		c.mu.Lock()
		c.cancels[j.ID] = cancel
		c.live[j.ID] = p
		c.mu.Unlock()
		if lane == laneDates {
			b.datesBusy.Store(true)
		}
		note, err := c.run(jctx, b, j, p, pl, lane)
		if lane == laneDates {
			b.datesBusy.Store(false)
		}
		if err != nil && jctx.Err() != nil {
			err = context.Canceled // a cancel cuts connections: their errors mean the cancel
		}
		cancel()
		c.mu.Lock()
		j.Read, j.Total, j.Names = p.read.Load(), p.total.Load(), p.names.Load()
		delete(c.live, j.ID)
		delete(c.cancels, j.ID)
		j.Ended, j.Note = c.now(), note
		switch {
		case j.pausing && errors.Is(err, context.Canceled):
			j.State, j.pausing, j.Ended = StatePaused, false, time.Time{}
			j.Note = "paused: the days done are in the index"
			if j.overBudget {
				j.State, j.overBudget = StateQueued, false // another server goes on with it
				j.Note = fmt.Sprintf("%s read its budget: the days done are in the index", b.Host)
			}
		case err == nil:
			j.State = StateDone
		case errors.Is(err, context.Canceled):
			j.State = StateCancelled
		default:
			j.State, j.Error = StateFailed, err.Error()
		}
		c.mu.Unlock()
		c.signal()
		if ctx.Err() != nil {
			return
		}
	}
}

// preferred: a read of a month that a server with From covers runs there (while its
// budget lasts); a server with From reads no earlier months. Under c.mu.
func (c *Crawler) preferred(j *Job, b *Backend) bool {
	if !readLane(j.Kind) {
		return true
	}
	if b.From != "" && j.Month < b.From {
		return false
	}
	var best *Backend
	for _, o := range c.all {
		if o.From != "" && j.Month >= o.From && !o.over() && (best == nil || o.From > best.From) {
			best = o
		}
	}
	return best == nil || best == b
}

func (c *Crawler) next(b *Backend, lane int) *Job {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, forced := range []bool{true, false} {
		for _, j := range c.jobs {
			if j.State == StateQueued && (j.forced || !forced) && laneOf(j) == lane && b.canRun(j) && c.preferred(j, b) {
				j.State, j.Started, j.forced = StateRunning, c.now(), false
				if readLane(j.Kind) || j.Server == "" {
					j.Server = b.Host
				}
				return j
			}
		}
	}
	return nil
}

func (c *Crawler) run(ctx context.Context, b *Backend, j *Job, p *progress, pl *pool.Pool, lane int) (string, error) {
	all := int(b.conns.Load())
	conns := all
	if lane == laneDates {
		conns = dateConns(all)
	}
	// the connections in use: fewer while a search from a link runs on the same server,
	// and the reads leave the date lane its share while a date job runs
	limit := &atomic.Int32{}
	mine := &b.readLim
	if lane == laneDates {
		mine = &b.dateLim
	}
	update := func() {
		lim := conns
		if lane == laneRead && b.datesBusy.Load() {
			lim = max(1, all-dateConns(all))
		}
		if c.Share != "" && share.Searching(c.Share, b.Host) {
			few := c.YieldConns
			if few <= 0 {
				few = 2
			}
			if lane == laneDates {
				lim = 1
			} else if b.datesBusy.Load() {
				lim = min(lim, max(1, few-1))
			} else {
				lim = min(lim, few)
			}
		}
		if b.Others != nil {
			if n := b.Others(); n > 0 {
				free := max(1, b.MaxConns-n)
				if lane == laneDates {
					lim = min(lim, max(1, free/6))
				} else {
					lim = min(lim, max(1, free-int(b.dateLim.Load())))
				}
			}
		}
		if b.over() {
			c.mu.Lock()
			if j.State == StateRunning && !j.pausing {
				j.pausing, j.overBudget = true, true
				if f := c.cancels[j.ID]; f != nil {
					f()
				}
			}
			c.mu.Unlock()
		}
		limit.Store(int32(lim))
		pl.SetMax(lim) // hedged copies and date probes too
		p.yielding.Store(lim < conns && !(lane == laneRead && b.datesBusy.Load() && lim == all-dateConns(all)))
		mine.Store(int32(lim))
		if c.Share != "" {
			share.Reading(c.Share, b.Host, int(b.readLim.Load()+b.dateLim.Load()))
		}
	}
	update()
	stop := make(chan struct{})
	defer func() {
		close(stop)
		mine.Store(0)
		if c.Share != "" {
			share.Reading(c.Share, b.Host, int(b.readLim.Load()+b.dateLim.Load()))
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
	dc := c.Dates(b.Host)
	switch j.Kind {
	case KindMap:
		return c.mapGroup(ctx, pl, dc, j, p, info, conns, limit)
	case KindDays:
		return c.mapDays(ctx, pl, dc, j, p, info, conns, limit)
	case KindCheck:
		return c.check(ctx, pl, dc, j, p, info, conns, limit)
	}
	return c.crawl(ctx, pl, dc, j, p, info, conns, limit)
}

// check reads samples of the days read of the job's month (or day) and counts the names
// they keep that the index lacks; days missing too many are queued to be read again.
func (c *Crawler) check(ctx context.Context, pl *pool.Pool, dc search.DateCache, j *Job, p *progress, info nntp.GroupInfo, conns int, limit *atomic.Int32) (string, error) {
	start, _ := MonthStart(j.Month)
	have := DaysRead(c.Store, j.Group, j.Month)
	day := func(d int) time.Time { return start.AddDate(0, 0, d-1) }
	var want []int
	for d := 1; d <= Days(j.Month); d++ {
		if (j.Day == 0 || d == j.Day) && have&(1<<(d-1)) != 0 {
			want = append(want, d)
		}
	}
	if len(want) == 0 {
		return "no day read to check", nil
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
	var ranges []nntp.Range
	var owner []int
	for _, d := range want {
		a0, a1 := info.First, info.Last
		if b := at[day(d)]; !b.High.Date.IsZero() {
			a0 = b.High.Article
		}
		if b := at[day(d+1)]; !b.Low.Date.IsZero() {
			a1 = b.Low.Article
		}
		if a1-a0 < checkLines {
			continue
		}
		for k := 1; k <= 5; k += 2 { // at a sixth, the middle and five sixths of the day
			m := a0 + (a1-a0)/6*k
			ranges = append(ranges, nntp.Range{First: max(a0, m-checkLines/2), Last: min(a1, m+checkLines/2-1)})
			owner = append(owner, d)
		}
	}
	var total int64
	for _, r := range ranges {
		total += int64(r.Last - r.First + 1)
	}
	p.total.Store(total)
	prev := MonthOf(start.AddDate(0, 0, -1))
	known, err := c.Store.Hashes(j.Group, prev, j.Month)
	if err != nil {
		return "", err
	}
	var mu sync.Mutex
	perDay := map[int]*names{}
	err = readChunks(ctx, pl, j.Group, ranges, owner, conns, limit, p, c.hedge(), false, func(d int, lines []seenLine, n int64) {
		mu.Lock()
		defer mu.Unlock()
		x := perDay[d]
		if x == nil {
			x = newNames(p)
			perDay[d] = x
		}
		for _, l := range lines {
			x.add(l.hashes, l.date, l.single, l.article)
		}
	})
	if err != nil {
		return "", err
	}
	var bad []int
	var expect, miss int
	for _, d := range want {
		x := perDay[d]
		if x == nil {
			continue
		}
		e, m := 0, 0
		for _, r := range x.records(start, 1<<(d-1)) {
			e++
			if !known[r.Hash] {
				m++
			}
		}
		expect, miss = expect+e, miss+m
		if m >= checkMin && float64(m) > checkShare*float64(e) {
			bad = append(bad, d)
		}
	}
	for _, d := range bad {
		if _, err := c.Add(JobSpec{Kind: KindCrawl, Group: j.Group, Span: day(d).Format(time.DateOnly), Again: true}); err != nil {
			return "", err
		}
	}
	note := fmt.Sprintf("%d days checked: %d of %d names of the samples missing", len(want), miss, expect)
	if len(bad) > 0 {
		note += fmt.Sprintf("; queued to be read again: %s", dayList(daysMask(bad)))
	}
	return note, nil
}

func daysMask(ds []int) uint64 {
	var m uint64
	for _, d := range ds {
		m |= 1 << (d - 1)
	}
	return m
}

// monthsRead: the months of the group with a day read, ascending.
func monthsRead(st *Store, group string) []string {
	sfs, err := st.shards(strings.ToLower(group))
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, sf := range sfs {
		if sf.header.Days != 0 && !seen[sf.header.Month] {
			seen[sf.header.Month] = true
			out = append(out, sf.header.Month)
		}
	}
	slices.Sort(out)
	return out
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
	if j.Again {
		have = 0
	}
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
		if j.Again { // what the earlier read of these days put in goes
			if err := c.Store.DropDays(j.Group, j.Month, days); err != nil {
				return err
			}
		}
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
	var kept, ones int64
	var putErr error
	subjects := !c.FullLines
	var dating sync.WaitGroup // days whose names get their dates
	var commit func(d int, lines []seenLine, n int64)
	finish := func(d int, x *names, pts []search.DatePoint) { // under mu
		recs := x.records(start, 1<<(d-1))
		if err := put(1<<(d-1), articles[d], recs); err != nil && putErr == nil {
			putErr = err
		}
		// the dates read fill the date cache: a point in every slot of the day, if the day
		// gave names worth keeping
		if len(recs) > 0 && len(pts) > 0 {
			dc.Add(j.Group, pts)
		}
		done |= 1 << (d - 1)
		kept += int64(len(recs))
		x.mu.Lock()
		ones += x.ones
		x.mu.Unlock()
		p.names.Store(kept)
	}
	commit = func(d int, lines []seenLine, n int64) {
		mu.Lock()
		defer mu.Unlock()
		x := perDay[d]
		if x == nil {
			x = newNames(p)
			perDay[d] = x
		}
		for _, l := range lines {
			x.add(l.hashes, l.date, l.single, l.article)
		}
		if !subjects {
			dayPts[d] = append(dayPts[d], slotPoints(lines)...)
		}
		articles[d] += n
		if pending[d]--; pending[d] > 0 {
			return
		}
		pts := dayPts[d]
		delete(perDay, d)
		delete(dayPts, d)
		if !subjects {
			finish(d, x, pts)
			return
		}
		// read without dates: the first article of each name kept gets its date, then the
		// day is written (beside the reads still running)
		dating.Add(1)
		go func() {
			defer dating.Done()
			dates, err := articleDates(ctx, pl, j.Group, spread(x.undated(), dateSamples), conns)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if putErr == nil {
					putErr = err
				}
				return
			}
			x.date(nearestDate(dates, day(d), day(d+1)))
			finish(d, x, readPoints(dates))
		}()
	}
	err = readChunks(ctx, pl, j.Group, ranges, owner, conns, limit, p, c.hedge(), subjects, commit)
	dating.Wait()
	c.Store.Compact(j.Group, j.Month) // the day shards of the month as one
	if err != nil {
		return "", err
	}
	if putErr != nil {
		return "", putErr
	}
	return fmt.Sprintf("%s: %d names (%d of single-article files) from %s articles", dayList(done|empty), kept, ones, short(int(p.read.Load()))), nil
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

// names collects the names of a read: names seen at least twice are kept, and the names of
// files of a single article "(1/1)" (e-books, small files); random subjects of obfuscated
// posts (one article, no counter) would otherwise fill the tile.
type names struct {
	mu     sync.Mutex
	p      *progress
	seen   map[uint64]nameSeen // this window
	kept   map[uint64]time.Time
	first  map[uint64]int  // the first article of each kept name (its date may come later)
	one    map[uint64]bool // kept only as the name of a single-article file
	ones   int64           // of the records given out, those
	window int
}

type nameSeen struct {
	n     int
	first time.Time
	art   int
}

func newNames(p *progress) *names {
	return &names{p: p, seen: map[uint64]nameSeen{}, kept: map[uint64]time.Time{}, first: map[uint64]int{}, one: map[uint64]bool{}, window: 2_000_000}
}

func (x *names) add(hs []uint64, date time.Time, single bool, art int) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, h := range hs {
		if t, ok := x.kept[h]; ok {
			delete(x.one, h) // seen again
			if !date.IsZero() && date.Before(t) {
				x.kept[h] = date
			}
			if a := x.first[h]; art > 0 && (a == 0 || art < a) {
				x.first[h] = art
			}
			continue
		}
		s := x.seen[h]
		s.n++
		if s.first.IsZero() || (!date.IsZero() && date.Before(s.first)) {
			s.first = date
		}
		if art > 0 && (s.art == 0 || art < s.art) {
			s.art = art
		}
		if s.n >= 2 || single {
			if s.n < 2 {
				x.one[h] = true
			}
			x.kept[h], x.first[h] = s.first, s.art
			delete(x.seen, h)
			continue
		}
		x.seen[h] = s
	}
	if len(x.seen) >= x.window {
		x.seen = map[uint64]nameSeen{} // names seen once in a whole window are dropped
	}
}

// undated: the first articles of the kept names without a date (read without dates).
func (x *names) undated() []int {
	x.mu.Lock()
	defer x.mu.Unlock()
	var out []int
	for h, t := range x.kept {
		if t.IsZero() && x.first[h] > 0 {
			out = append(out, x.first[h])
		}
	}
	return out
}

// date gives the kept names without a date the date of their first article.
func (x *names) date(at func(art int) time.Time) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for h, t := range x.kept {
		if t.IsZero() && x.first[h] > 0 {
			x.kept[h] = at(x.first[h])
		}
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
		if x.one[h] {
			x.ones++
		}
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
