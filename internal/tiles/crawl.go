package tiles

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"slices"
	"sort"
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
func laneName(lane int) string {
	switch lane {
	case laneDates:
		return "dates"
	}
	return "read"
}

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
	Yielding bool `json:"yielding,omitempty"`
	// Limited: the server refused more connections than this many just now (it may still
	// count connections of an index that ended a moment ago); 0 = not
	Limited int       `json:"limited,omitempty"`
	Note    string    `json:"note,omitempty"`
	Error   string    `json:"error,omitempty"`
	Started time.Time `json:"started,omitzero"`
	Ended   time.Time `json:"ended,omitzero"`
	// Server: the host of the server a map runs on ("" = the first); while it runs or after,
	// the server that runs or ran it
	Server     string `json:"server,omitempty"`
	Again      bool   `json:"again,omitempty"` // reads the days again, replacing them
	pausing    bool
	held       bool // paused by Hold: Release queues it again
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
	// Until (YYYY-MM, "" = none): reads of the months after this one never run on this
	// server (another one reads them)
	Until string
	// Renew (0 = never): a connection about this old is closed and a new one opened (some
	// servers serve a connection slower the longer it is in use)
	Renew time.Duration
	// Chunk: the articles one request of a read asks for (0 = 20,000); some servers answer
	// smaller requests much faster when they fetch old months from slow storage
	Chunk int

	primary bool
	conns   *atomic.Int32
	// the connections each lane uses now (reads, dates), and whether a date job runs
	readLim, dateLim atomic.Int32
	datesBusy        atomic.Bool
	readBusy         atomic.Bool  // a read job runs on this server
	read             atomic.Int64 // bytes received (compressed, as on the line)
	wake             chan struct{}
}

// Read is the bytes the server sent in this run of the index.
func (b *Backend) Read() int64 { return b.read.Load() }

// over: its budget is used up.
func (b *Backend) over() bool { return b.Budget > 0 && b.read.Load() >= b.Budget }

// DefaultChunk is the articles a request of a read asks for when the server sets none.
const DefaultChunk = 20_000

// chunk is the articles one request of a read asks for on this server.
func (b *Backend) chunk() int {
	if b.Chunk <= 0 {
		return DefaultChunk
	}
	return max(b.Chunk, 100)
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
	Chunk    int // as Backend.Chunk, for the first server
	// Budget, From, Until, Renew: as in Backend, for the first server
	Budget      int64
	From, Until string
	Renew       time.Duration
	Now         func() time.Time
	// Share, if set, is the cache folder where searches from links mark themselves (package
	// share): while one runs on Host, jobs use only YieldConns connections
	Share      string
	YieldConns int // default 2
	// Others (optional): the connections another program (a downloader) holds on Host's
	// provider now; jobs leave them free: at most MaxConns minus these, at least one.
	// Asked about once a second: it should answer from a cache.
	Others func() int
	// Network (optional): the bytes received from and sent to the other computers of the
	// network (the index's network), for the throughput display
	Network func() (in, out int64)
	// Hedge: when a part is given a second copy and when a copy that gets no lines is
	// given up (zero: defaults)
	Hedge Hedge
	// More: further servers that run jobs at the same time (set before Run)
	More []*Backend
	// QueueFile, if set: the jobs waiting, paused or running are kept there (LoadQueue reads
	// them back at the next start), so a restart of the index loses none
	QueueFile string
	// Log (optional): each job's start, end and progress, and refused connections
	Log *slog.Logger
	// Extras (optional, set before Run and LoadQueue): further job kinds, each in a lane of
	// its own
	Extras []Extra
	// MyServers (optional): the date folders (index.Folder) of the servers configured here
	// and of those with the same numbering: date points of other servers are of no use here
	// (their article numbers differ). nil = every server counts as one of these.
	MyServers func() map[string]bool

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
	extraCh chan struct{}                 // wakes the lanes of Extras
	pools   map[*pool.Pool]string         // the pools open now, by server (Stats)
	hold    atomic.Bool                   // Hold: no job of the news servers starts
	holdX   map[string]bool               // HoldLane: no job of these Extras starts (under mu)
	holdAll bool                          // the hold file of an older version: Extras held too
	lines   atomic.Int64                  // overview lines read in this run (Stats)
}

type progress struct {
	read, total, names atomic.Int64
	lines              *atomic.Int64 // the crawler's count of all lines read (nil: none)
	// tail, if set, is closed when the job's parts are all handed out (atTail)
	tail     chan struct{}
	tailOnce sync.Once
	yielding atomic.Bool
	limited  atomic.Int32
}

// atTail: the job hands out no more parts; its last requests run.
func (p *progress) atTail() {
	if p.tail != nil {
		p.tailOnce.Do(func() { close(p.tail) })
	}
}

// NewCrawler returns a crawler; Run must be started for jobs to run.
func NewCrawler(st *Store, cfg nntp.Config, host string, maxConns int, dates func(string) search.DateCache) *Crawler {
	c := &Crawler{Store: st, NNTP: cfg, Host: host, MaxConns: maxConns, Dates: dates, wake: make(chan struct{}, 1),
		cancels: map[int]context.CancelFunc{}, live: map[int]*progress{}, points: map[string][]search.DatePoint{},
		extraCh: make(chan struct{}, 1), pools: map[*pool.Pool]string{}, holdX: map[string]bool{}}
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

func (c *Crawler) log() *slog.Logger {
	if c.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return c.Log
}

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
		x := c.extraOf(s.Kind)
		if x == nil {
			return nil, errors.New("unknown kind")
		}
		js, err := x.Plan(s)
		if err != nil {
			return nil, err
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		var out []Job
		for _, j := range js {
			j.Kind, j.Group = s.Kind, s.Group
			c.nextID++
			j.ID, j.State = c.nextID, StateQueued
			c.jobs = append(c.jobs, &j)
			out = append(out, j)
		}
		c.trimJobs()
		c.saveQueue()
		c.signal()
		return out, nil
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
	var left []Job
	for _, cj := range crawl {
		if c.readable(cj.Month) {
			left = append(left, cj)
		}
	}
	if len(crawl) > 0 && len(left) == 0 {
		return nil, errors.New("no server reads these months for the index (index_from, index_until)")
	}
	for _, cj := range left {
		kind := KindCrawl
		if s.Kind == KindCheck {
			kind = s.Kind
		}
		add(&Job{Kind: kind, Group: s.Group, Month: cj.Month, Day: cj.Day, Again: s.Again && kind == KindCrawl})
	}
	c.trimJobs()
	c.saveQueue()
	c.signal()
	return out, nil
}

// trimJobs forgets old finished jobs (c.mu held).
func (c *Crawler) trimJobs() {
	if len(c.jobs) > 200 {
		var keep []*Job
		for i, j := range c.jobs {
			if j.State == StateQueued || j.State == StateRunning || j.State == StatePaused || i >= len(c.jobs)-100 {
				keep = append(keep, j)
			}
		}
		c.jobs = keep
	}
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
			out[i].Limited = int(p.limited.Load())
		}
	}
	return out
}

// QueuedReads: the days the reads waiting, paused or running will read, per tile (a
// whole month for a job without a day): what other indexes may be told (nzblnk-indexer), so
// nobody queues them twice.
func (c *Crawler) QueuedReads() []Have {
	c.mu.Lock()
	defer c.mu.Unlock()
	days := map[[2]string]uint64{}
	for _, j := range c.jobs {
		if j.Kind != "crawl" || j.Month == "" || j.State != "queued" && j.State != "running" && j.State != "paused" {
			continue
		}
		d := AllDays(j.Month)
		if j.Day > 0 {
			d &= 1 << (j.Day - 1)
		}
		days[[2]string{j.Group, j.Month}] |= d
	}
	out := make([]Have, 0, len(days))
	for k, d := range days {
		if d != 0 {
			out = append(out, Have{Group: k[0], Month: k[1], Days: d})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Group != out[j].Group {
			return out[i].Group < out[j].Group
		}
		return out[i].Month < out[j].Month
	})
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
	c.saveQueue()
}

// Resume queues a paused job again: it reads the days not read yet.
func (c *Crawler) Resume(id int) {
	c.mu.Lock()
	for _, j := range c.jobs {
		if j.ID == id && j.State == StatePaused {
			j.State, j.Note = StateQueued, ""
		}
	}
	c.saveQueue()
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
			if j.State != StateRunning || j.ID == id || b == nil || !b.canRun(target) || c.laneOf(j) != c.laneOf(target) {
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
	c.saveQueue()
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
	c.saveQueue()
}

// LaneNews names the jobs of the crawler's own kinds (they read the news servers) for
// HoldLane; an Extra's jobs go by its Name.
const LaneNews = "news"

// laneName: the lane of a job's kind for HoldLane.
func (c *Crawler) laneName(kind string) string {
	if x := c.extraOf(kind); x != nil {
		return x.Name()
	}
	return LaneNews
}

// Lanes: LaneNews, then the names of the Extras.
func (c *Crawler) Lanes() []string {
	out := []string{LaneNews}
	for _, x := range c.Extras {
		out = append(out, x.Name())
	}
	return out
}

// Hold stops the whole queue: running jobs are paused (the days read are kept) and no job
// starts until Release. It outlasts a restart of the index.
func (c *Crawler) Hold() { c.HoldLane("") }

// Release lets the whole queue run again.
func (c *Crawler) Release() { c.ReleaseLane("") }

// HoldLane stops the jobs of one lane (LaneNews or an Extra's name; "" = all): running
// ones are paused (what they did is kept) and none starts until ReleaseLane. It outlasts
// a restart of the index.
func (c *Crawler) HoldLane(lane string) {
	c.mu.Lock()
	c.oldHold()
	for _, l := range c.Lanes() {
		if lane == "" || lane == l {
			c.setHeld(l, true)
		}
	}
	for _, j := range c.jobs {
		if j.State == StateRunning && c.laneHeld(c.laneName(j.Kind)) {
			j.pausing, j.held = true, true
			if f := c.cancels[j.ID]; f != nil {
				f()
			}
		}
	}
	c.saveQueue()
	c.saveHold()
	c.mu.Unlock()
}

// ReleaseLane lets the jobs of a lane run again ("" = all); the jobs its HoldLane paused
// are queued again (those paused one by one stay paused).
func (c *Crawler) ReleaseLane(lane string) {
	c.mu.Lock()
	c.oldHold()
	for _, l := range c.Lanes() {
		if lane == "" || lane == l {
			c.setHeld(l, false)
		}
	}
	for _, j := range c.jobs {
		if j.held && !c.laneHeld(c.laneName(j.Kind)) {
			j.held = false
			if j.State == StatePaused {
				j.State, j.Note = StateQueued, ""
			}
		}
	}
	c.saveQueue()
	c.saveHold()
	c.mu.Unlock()
	c.signal()
}

// oldHold: the hold file of an older version held every lane; the Extras are known now
// (they come after LoadQueue). Under mu.
func (c *Crawler) oldHold() {
	if !c.holdAll || len(c.Extras) == 0 {
		return
	}
	c.holdAll = false
	for _, x := range c.Extras {
		c.setHeld(x.Name(), true)
	}
}

// setHeld and laneHeld: under mu (the news lane's flag is read without it too).
func (c *Crawler) setHeld(lane string, on bool) {
	if lane == LaneNews {
		c.hold.Store(on)
		return
	}
	if c.holdX == nil {
		c.holdX = map[string]bool{}
	}
	if on {
		c.holdX[lane] = true
	} else {
		delete(c.holdX, lane)
	}
}

func (c *Crawler) laneHeld(lane string) bool {
	if lane == LaneNews {
		return c.hold.Load()
	}
	return c.holdX[lane] || c.holdAll
}

// HeldLanes: the lanes held now.
func (c *Crawler) HeldLanes() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, l := range c.Lanes() {
		if c.laneHeld(l) {
			out = append(out, l)
		}
	}
	return out
}

// LaneHeld: the jobs of a lane are held.
func (c *Crawler) LaneHeld(lane string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.laneHeld(lane)
}

// saveHold keeps the lanes held in QueueFile+".hold", one a line (under mu). The file of
// older versions says "held": all lanes.
func (c *Crawler) saveHold() {
	if c.QueueFile == "" {
		return
	}
	var held []string
	if c.hold.Load() {
		held = append(held, LaneNews)
	}
	for l := range c.holdX {
		held = append(held, l)
	}
	if len(held) == 0 {
		os.Remove(c.QueueFile + ".hold")
		return
	}
	sort.Strings(held)
	os.WriteFile(c.QueueFile+".hold", []byte(strings.Join(held, "\n")+"\n"), 0o644)
}

// Held: the jobs of the news servers are held (Hold or HoldLane(LaneNews)).
func (c *Crawler) Held() bool { return c.hold.Load() }

// MoveUp moves a waiting job (queued or paused) before the waiting job ahead of it.
func (c *Crawler) MoveUp(id int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	waiting := func(j *Job) bool { return j.State == StateQueued || j.State == StatePaused }
	prev := -1
	for i, j := range c.jobs {
		if !waiting(j) {
			continue
		}
		if j.ID == id {
			if prev >= 0 {
				c.jobs[prev], c.jobs[i] = c.jobs[i], c.jobs[prev]
			}
			break
		}
		prev = i
	}
	c.saveQueue()
}

// ClearFinished forgets the jobs that ended (done, cancelled, failed).
func (c *Crawler) ClearFinished() {
	c.mu.Lock()
	defer c.mu.Unlock()
	keep := c.jobs[:0]
	for _, j := range c.jobs {
		if j.State == StateQueued || j.State == StateRunning || j.State == StatePaused {
			keep = append(keep, j)
		}
	}
	clear(c.jobs[len(keep):])
	c.jobs = keep
}

// Writing reports whether a running job may still write days of the group's month (a
// read, a check, or a job of an Extra that writes).
func (c *Crawler) Writing(group, month string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, j := range c.jobs {
		if j.State == StateRunning && strings.EqualFold(j.Group, group) && (j.Kind == KindCrawl || j.Kind == KindCheck || c.extraWrites(j.Kind)) &&
			(j.Month == "" || j.Month == month) {
			return true
		}
	}
	return false
}

func (c *Crawler) extraWrites(kind string) bool {
	x := c.extraOf(kind)
	return x != nil && x.Writes(kind)
}

// MyServer: the date points of this server (its folder or host) are of use here.
func (c *Crawler) MyServer(server string) bool {
	return c.MyServers == nil || c.MyServers()[index.Folder(server)]
}

// CancelWaiting drops every waiting job (queued or paused); running ones go on.
func (c *Crawler) CancelWaiting() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, j := range c.jobs {
		if j.State == StateQueued || j.State == StatePaused {
			j.State, j.Ended, j.held = StateCancelled, c.now(), false
		}
	}
	c.saveQueue()
}

// Stats is the index's work now, for a throughput display: counters since the start (the
// page takes differences) and the connections open.
type Stats struct {
	At      int64   `json:"at"`      // Unix milliseconds
	Lines   int64   `json:"lines"`   // overview lines read
	Bytes   int64   `json:"bytes"`   // bytes received from the news servers
	Open    int     `json:"open"`    // connections open now
	Allowed int     `json:"allowed"` // connections the jobs may use
	CPU     float64 `json:"cpu"`     // CPU seconds of the program (0 = not known here)
	Cores   int     `json:"cores"`
	Held    bool    `json:"held"` // the jobs of the news servers are held
	// Lanes: LaneNews and the Extras' names, when there are Extras; HeldLanes: those held
	Lanes     []string `json:"lanes,omitempty"`
	HeldLanes []string `json:"held_lanes,omitempty"`
	// NetIn, NetOut: bytes received from and sent to the network's other computers
	// (only with a network)
	NetIn  int64 `json:"net_in"`
	NetOut int64 `json:"net_out"`
	Net    bool  `json:"net,omitempty"`
}

// Stats returns the counters.
func (c *Crawler) Stats() Stats {
	s := Stats{At: c.now().UnixMilli(), Lines: c.lines.Load(), CPU: cpuSeconds(), Cores: runtime.NumCPU(), Held: c.hold.Load()}
	if len(c.Extras) > 0 {
		s.Lanes, s.HeldLanes = c.Lanes(), c.HeldLanes()
	}
	if c.Network != nil {
		s.NetIn, s.NetOut = c.Network()
		s.Net = true
	}
	for _, b := range c.backends() {
		s.Bytes += b.Read()
		s.Allowed += int(b.conns.Load())
	}
	c.mu.Lock()
	pools := make([]*pool.Pool, 0, len(c.pools))
	for pl := range c.pools {
		pools = append(pools, pl)
	}
	c.mu.Unlock()
	for _, pl := range pools {
		s.Open += pl.Stats().Open
	}
	return s
}

// queued is a job of the queue file.
type queued struct {
	Kind   string `json:"kind"`
	Group  string `json:"group"`
	Month  string `json:"month,omitempty"`
	Day    int    `json:"day,omitempty"`
	Server string `json:"server,omitempty"`
	Again  bool   `json:"again,omitempty"`
	Paused bool   `json:"paused,omitempty"`
	Held   bool   `json:"held,omitempty"` // paused by Hold
}

// saveQueue writes the jobs not over (waiting, paused, running: to run again) to QueueFile.
// Under c.mu.
func (c *Crawler) saveQueue() {
	if c.QueueFile == "" {
		return
	}
	var q []queued
	for _, j := range c.jobs {
		switch j.State {
		case StateQueued, StatePaused, StateRunning:
			q = append(q, queued{Kind: j.Kind, Group: j.Group, Month: j.Month, Day: j.Day, Server: j.Server,
				Again: j.Again, Paused: j.State == StatePaused || j.pausing, Held: j.held})
		}
	}
	b, err := json.Marshal(q)
	if err != nil {
		return
	}
	tmp := c.QueueFile + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		os.Rename(tmp, c.QueueFile)
	}
}

// LoadQueue queues the jobs of QueueFile again (before Run); it returns how many.
func (c *Crawler) LoadQueue() int {
	if c.QueueFile == "" {
		return 0
	}
	if b, err := os.ReadFile(c.QueueFile + ".hold"); err == nil {
		// held when the index ended: still held ("held" of older versions: all lanes)
		c.mu.Lock()
		for _, l := range strings.Fields(string(b)) {
			if l == "held" {
				c.hold.Store(true)
				c.holdAll = true
				continue
			}
			c.setHeld(l, true)
		}
		c.mu.Unlock()
	}
	b, err := os.ReadFile(c.QueueFile)
	if err != nil {
		return 0
	}
	var q []queued
	if json.Unmarshal(b, &q) != nil {
		return 0
	}
	c.backends()
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, x := range q {
		if x.Group == "" || !validKind(x.Kind) && c.extraOf(x.Kind) == nil {
			continue
		}
		if readLane(x.Kind) && !c.readable(x.Month) {
			continue // no server reads the month any more
		}
		if x.Server != "" && c.extraOf(x.Kind) == nil && (c.backendOf(x.Server) == nil || readLane(x.Kind)) {
			x.Server = "" // a read runs on any server; a server no longer set up: the first one
		}
		c.nextID++
		j := &Job{ID: c.nextID, Kind: x.Kind, Group: x.Group, Month: x.Month, Day: x.Day, Server: x.Server,
			Again: x.Again, State: StateQueued}
		if x.Paused {
			j.State, j.held = StatePaused, x.Held
		}
		c.jobs = append(c.jobs, j)
		n++
	}
	return n
}

func validKind(k string) bool {
	switch k {
	case KindCrawl, KindCheck, KindMap, KindDays:
		return true
	}
	return false
}

// signal wakes the servers waiting for a job.
func (c *Crawler) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
	if c.extraCh != nil {
		select {
		case c.extraCh <- struct{}{}:
		default:
		}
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
		first := &Backend{NNTP: c.NNTP, Host: c.Host, MaxConns: c.MaxConns, Chunk: c.Chunk, Others: c.Others, Budget: c.Budget,
			From: c.From, Until: c.Until, Renew: c.Renew, primary: true, conns: &c.conns, wake: c.wake}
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
	laneExtra // the jobs of an Extra: no news server
)

func (c *Crawler) laneOf(j *Job) int {
	if c.extraOf(j.Kind) != nil {
		return laneExtra
	}
	if readLane(j.Kind) {
		return laneRead
	}
	return laneDates
}

// dateConns: the connections of the date lane (of conns in all).
// drainGrace: how long the requests of a stopped job may run on to their end.
const drainGrace = 4 * time.Second

func dateConns(conns int) int { return max(2, min(8, conns/6)) }

// datesAlone: the connections of a date job while no read runs on its server: all of them
// (a date job asks many small questions, the more at once the sooner it is done); a read
// that starts takes them back within a beat (the date job then has dateConns).
func datesAlone(conns int) int { return max(dateConns(conns), conns) }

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
	for _, x := range c.Extras {
		wg.Add(1)
		go func() { defer wg.Done(); c.runExtra(ctx, x) }()
	}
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
		most = datesAlone(b.MaxConns)
	}
	// connections are kept between the requests and jobs (each new one is a login, which
	// some servers count against an account when many come); they are given up when no job
	// is left, and lowering the limit (a search from a link) closes the idle ones at once
	pl := pool.New(pool.Config{MaxConns: max(1, most), IdleClose: time.Minute, NNTP: b.NNTP, MaxAge: b.Renew})
	defer pl.Close()
	c.mu.Lock()
	c.pools[pl] = b.Host
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.pools, pl); c.mu.Unlock() }()
	// a read whose parts are all handed out (its last requests running, connections
	// coming free) lets the next job start: it finds its articles while the first ends,
	// and its requests take the connections the first gives back (one overlap at a time)
	active, tailed := 0, false
	var tail chan struct{} // the newest job's, nil once it came
	ended := make(chan struct{}, 2)
	busy := func(on bool) {
		if lane == laneDates {
			b.datesBusy.Store(on)
		} else {
			b.readBusy.Store(on)
		}
	}
	for {
		if ctx.Err() == nil && (active == 0 || active == 1 && tailed && lane == laneRead) {
			if j := c.next(b, lane); j != nil {
				p := &progress{lines: &c.lines, tail: make(chan struct{})}
				active, tailed, tail = active+1, false, p.tail
				busy(true)
				go func() {
					c.runJob(ctx, b, lane, pl, j, p)
					ended <- struct{}{}
				}()
				continue
			}
		}
		if active == 0 {
			if ctx.Err() != nil {
				return
			}
			pl.DropIdle()
		}
		select {
		case <-ctx.Done():
			if active == 0 {
				return
			}
			<-ended // (the jobs end with ctx)
			active--
		case <-ended:
			// the other one, if any, started first: its parts were all handed out
			active--
			tailed = active > 0
			if active == 0 {
				busy(false)
			}
		case <-tail:
			tail, tailed = nil, true
		case <-b.wake:
		case <-time.After(5 * time.Second): // a budget, another server's job ending
		}
	}
}

// runJob runs one job of the lane on the server's pool and notes how it ended.
func (c *Crawler) runJob(ctx context.Context, b *Backend, lane int, pl *pool.Pool, j *Job, p *progress) {
	// a pause, a cancel or the end of the index stops the job (no new requests); the
	// requests running get drainGrace to end, so their connections stay usable (a cut
	// one is still counted by the server for a while: the next job got refused)
	jctx, cancel := context.WithCancel(ctx)
	hctx, hard := context.WithCancel(context.WithoutCancel(ctx))
	stopDrain := context.AfterFunc(jctx, func() { time.AfterFunc(drainGrace, hard) })
	jctx = withHard(jctx, hctx)
	c.mu.Lock()
	c.cancels[j.ID] = cancel
	c.live[j.ID] = p
	c.mu.Unlock()
	c.log().Info("job start", "id", j.ID, "kind", j.Kind, "group", j.Group, "month", j.Month, "day", j.Day,
		"again", j.Again, "server", b.Host, "chunk", b.chunk(), "lane", laneName(lane))
	s0 := pl.Stats()
	note, err := c.run(jctx, b, j, p, pl, lane)
	stopDrain()
	hard()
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
		if readLane(j.Kind) {
			j.Server = "" // a read runs on whichever server is free when it goes on
		}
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
	s1 := pl.Stats() // (logins, cut connections and refusals of this job)
	c.log().Info("job end", "id", j.ID, "state", j.State, "server", b.Host, "read", j.Read, "total", j.Total,
		"names", j.Names, "took", c.now().Sub(j.Started).Round(time.Second), "note", note, "err", err,
		"dials", s1.Dials-s0.Dials, "cut", s1.Discarded-s0.Discarded, "refused", s1.Refused-s0.Refused,
		"refused_settling", s1.Settling-s0.Settling, "renewed", s1.Renewed-s0.Renewed)
	if ctx.Err() == nil { // (the index ending: the file keeps the job, to run again)
		c.saveQueue()
	}
	c.mu.Unlock()
	c.signal()
}

// preferred: a read of a month that a server with From covers runs there (while its
// budget lasts), unless that server is reading another job: then any other server may
// take it rather than wait; a server with From reads no earlier months. Under c.mu.
func (c *Crawler) preferred(j *Job, b *Backend) bool {
	if !readLane(j.Kind) {
		return true
	}
	if !b.reads(j.Month) {
		return false
	}
	var best *Backend
	for _, o := range c.all {
		if o.From != "" && o.reads(j.Month) && !o.over() && (best == nil || o.From > best.From) {
			best = o
		}
	}
	return best == nil || best == b || c.reading(best)
}

// reads: the server may read the month (index_from, index_until).
func (b *Backend) reads(month string) bool {
	return (b.From == "" || month >= b.From) && (b.Until == "" || month <= b.Until)
}

// readable: some server may read the month. After backends.
func (c *Crawler) readable(month string) bool {
	for _, b := range c.all {
		if b.reads(month) {
			return true
		}
	}
	return false
}

// reading: the server's read lane runs a job now. Under c.mu.
func (c *Crawler) reading(b *Backend) bool {
	for _, j := range c.jobs {
		if j.State == StateRunning && readLane(j.Kind) && j.Server == b.Host {
			return true
		}
	}
	return false
}

func (c *Crawler) next(b *Backend, lane int) *Job {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.hold.Load() {
		return nil
	}
	for _, forced := range []bool{true, false} {
		for _, j := range c.jobs {
			if j.State == StateQueued && (j.forced || !forced) && c.laneOf(j) == lane && b.canRun(j) && c.preferred(j, b) {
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
		conns = datesAlone(all) // (fewer while a read runs: dateConns)
	}
	// the connections in use: fewer while a search from a link runs on the same server,
	// and the reads leave the date lane its share while a date job runs
	limit := &atomic.Int32{}
	mine := &b.readLim
	if lane == laneDates {
		mine = &b.dateLim
	}
	update := func() {
		// base: this lane's share now (the date lane takes its small share while a read
		// runs; the read leaves the date lane what it uses, at least that share)
		base := conns
		if lane == laneDates && b.readBusy.Load() {
			base = dateConns(all)
		}
		if lane == laneRead && b.datesBusy.Load() {
			base = max(1, all-max(dateConns(all), int(b.dateLim.Load())))
		}
		lim := base
		if lane == laneDates { // no more than the read lane leaves free now (it gives way within a beat)
			lim = min(lim, max(1, all-int(b.readLim.Load())))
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
		p.yielding.Store(lim < base)
		mine.Store(int32(lim))
		if c.Share != "" {
			share.Reading(c.Share, b.Host, int(b.readLim.Load()+b.dateLim.Load()))
		}
	}
	update()
	// refused connections (the server may still count those of an index that ended a
	// moment ago, or another program's): shown on the job and logged as they come
	base := pl.Stats()
	seen := base.Refused + base.Settling
	lastNote := time.Now()
	watchPool := func() {
		st := pl.Stats()
		if n := st.Refused + st.Settling; n > seen {
			c.log().Info("server refused connections", "id", j.ID, "server", b.Host, "lane", laneName(lane),
				"refused", n-(base.Refused+base.Settling), "open", st.Open, "allowed_now", st.Limit, "wanted", limit.Load())
			seen = n
		}
		if st.Limit < int(limit.Load()) && st.Refused+st.Settling > base.Refused+base.Settling {
			p.limited.Store(int32(st.Limit))
		} else {
			p.limited.Store(0)
		}
		if time.Since(lastNote) >= time.Minute {
			lastNote = time.Now()
			c.log().Info("job progress", "id", j.ID, "server", b.Host, "read", p.read.Load(), "total", p.total.Load(),
				"names", p.names.Load(), "open", st.Open, "allowed", limit.Load())
		}
	}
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
				watchPool()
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
	return c.crawl(ctx, pl, dc, j, p, info, conns, limit, b.chunk())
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
	err = readChunks(ctx, pl, j.Group, ranges, owner, conns, limit, p, c.hedge(), func(d int, lines []seenLine, n int64) {
		mu.Lock()
		defer mu.Unlock()
		x := perDay[d]
		if x == nil {
			x = newNames(p)
			perDay[d] = x
		}
		for _, l := range lines {
			x.add(l.hashes, l.date, l.single)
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
		Workers: conns, Tolerance: 12 * time.Hour, Cache: dc, Cap: limit, Watch: &mapWatch{c: c, p: p, targets: targets, width: 24 * time.Hour, show: true}}, targets); err != nil {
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
		// (progress while a month is looked up: its slots placed so far)
		watch := &mapWatch{c: c, p: p, targets: ts, width: time.Duration(slot) * time.Second, base: int64(done)}
		res, err := search.Dates(ctx, pl, search.DateOptions{Group: j.Group, First: info.First, Last: info.Last,
			Workers: conns, Tolerance: time.Duration(slot) * time.Second / 2, MinSpan: 100, Cache: dc, Cap: limit,
			Watch: watch}, ts)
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
func (c *Crawler) crawl(ctx context.Context, pl *pool.Pool, dc search.DateCache, j *Job, p *progress, info nntp.GroupInfo, conns int, limit *atomic.Int32, chunk int) (string, error) {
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
	// each day is read in pieces of chunk articles (the server's index_chunk) and written to the index as soon as all its
	// pieces are in, so a pause or a cancel keeps the days done (a day read on its own
	// reads a few hundred articles around its edges twice)
	var ranges []nntp.Range
	var owner []int
	pending := map[int]int{}
	var empty, gone uint64
	// older: this server has no article from before t (its oldest article, probed at the
	// group's start, is dated at or after t). A day that ends so is older than the server
	// keeps: it is not read here (a read found only the first article of the group and
	// marked the day as read, empty), another server may have it. A day that only starts
	// so is read (the first day of a new group is whole), and the note says so.
	var oldest time.Time
	var partly uint64
	older := func(t time.Time) bool {
		b, ok := at[t]
		if ok && b.Low.Article <= info.First && !b.Low.Date.IsZero() && !b.Low.Date.Before(t) {
			oldest = b.Low.Date
			return true
		}
		return false
	}
	for _, d := range want {
		if older(day(d + 1)) {
			gone |= 1 << (d - 1)
			continue
		}
		if older(day(d)) {
			partly |= 1 << (d - 1)
		}
		a0, a1 := from(day(d)), upto(day(d+1))
		if a1 < a0 {
			empty |= 1 << (d - 1)
			continue
		}
		for a := a0; a <= a1; a += chunk {
			ranges = append(ranges, nntp.Range{First: a, Last: min(a+chunk-1, a1)})
			owner = append(owner, d)
			pending[d]++
		}
	}
	// the note on days older than the server keeps (not read), or begun before it (read)
	goneNote := ""
	if gone != 0 {
		goneNote += fmt.Sprintf("; %s: older than this server keeps (its oldest article is from %s), not read", dayList(gone), oldest.UTC().Format("2006-01-02 15:04"))
	}
	if partly != 0 {
		goneNote += fmt.Sprintf("; %s: begins before this server's oldest article (%s)", dayList(partly), oldest.UTC().Format("2006-01-02 15:04"))
	}
	if len(ranges) == 0 && empty == 0 && gone != 0 {
		return strings.TrimPrefix(goneNote, "; "), nil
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
	commit := func(d int, lines []seenLine, n int64) {
		// the work on the lines runs outside the lock all readers share (at two million
		// lines a second it took most of a core there): the date points alone, the names
		// under the day's own lock; the day is finished below, after its last part's names
		pts := slotPoints(lines)
		mu.Lock()
		x := perDay[d]
		if x == nil {
			x = newNames(p)
			perDay[d] = x
		}
		mu.Unlock()
		x.addLines(lines)
		mu.Lock()
		defer mu.Unlock()
		dayPts[d] = append(dayPts[d], pts...)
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
		x.mu.Lock()
		ones += x.ones
		x.mu.Unlock()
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
	return fmt.Sprintf("%s: %d names (%d seen once, in the first part of a file) from %s articles", dayList(done|empty), kept, ones, short(int(p.read.Load()))) + goneNote, nil
}

// slotPoints: a date point for each slot of the date cache (index.SlotHours) the lines
// fall in, robust against wrong clocks: the median article and the median date of the
// slot's lines.
func slotPoints(lines []seenLine) []search.DatePoint {
	slot := int64(index.SlotHours * 3600)
	type slotLines struct {
		arts  []int
		dates []int64
	}
	by := map[int64]*slotLines{}
	for _, l := range lines {
		if !l.date.IsZero() && l.article > 0 {
			u := l.date.Unix()
			k := u / slot
			sl := by[k]
			if sl == nil {
				sl = &slotLines{}
				by[k] = sl
			}
			sl.arts, sl.dates = append(sl.arts, l.article), append(sl.dates, u)
		}
	}
	var out []search.DatePoint
	for _, sl := range by {
		if len(sl.arts) < 5 { // a few stray dates (reposts, wrong clocks): no point
			continue
		}
		out = append(out, search.DatePoint{Article: median(sl.arts), Date: time.Unix(median(sl.dates), 0)})
	}
	return out
}

// median: the element a sort would put at len/2 (found without sorting: quickselect);
// the order of xs changes.
func median[T int | int64](xs []T) T {
	k := len(xs) / 2
	lo, hi := 0, len(xs)-1
	for lo < hi {
		// the middle of three as the pivot (dates come mostly in order)
		m := lo + (hi-lo)/2
		if xs[m] < xs[lo] {
			xs[m], xs[lo] = xs[lo], xs[m]
		}
		if xs[hi] < xs[lo] {
			xs[hi], xs[lo] = xs[lo], xs[hi]
		}
		if xs[hi] < xs[m] {
			xs[hi], xs[m] = xs[m], xs[hi]
		}
		pivot := xs[m]
		i, j := lo, hi
		for i <= j {
			for xs[i] < pivot {
				i++
			}
			for xs[j] > pivot {
				j--
			}
			if i <= j {
				xs[i], xs[j] = xs[j], xs[i]
				i++
				j--
			}
		}
		switch {
		case k <= j:
			hi = j
		case k >= i:
			lo = i
		default:
			return xs[k]
		}
	}
	return xs[k]
}

// names collects the names of a read: names seen at least twice are kept, and names seen
// in the first part of a file ("(1/N)": e-books and other small files, files whose other
// parts are in other groups); random subjects of obfuscated posts (no counter, or a new
// name in every article) would otherwise fill the tile.
type names struct {
	mu sync.Mutex
	p  *progress
	// seen: the names seen once in this window, with their date (Unix seconds, 0 = none)
	seen *u64table[int64]
	// kept: the names kept, as keptName: the first date, and whether the name was kept
	// for the first part of a file seen only once (a single article)
	kept   *u64table[int64]
	ones   int64 // of the records given out, those kept for a single article
	window int
}

// keptName packs a kept name's first date (Unix seconds, 0 = none) and its "seen once"
// mark into one number: date*2 + once.
func keptName(date int64, once bool) int64 {
	if once {
		return date<<1 | 1
	}
	return date << 1
}

func newNames(p *progress) *names {
	return &names{p: p, seen: newU64table[int64](0), kept: newU64table[int64](0), window: 2_000_000}
}

func (x *names) add(hs []uint64, date time.Time, single bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.addLocked(hs, unixOrZero(date), single)
}

// addLines adds the names of the lines of a part (under one lock).
func (x *names) addLines(lines []seenLine) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, l := range lines {
		x.addLocked(l.hashes, unixOrZero(l.date), l.single)
	}
}

func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func (x *names) addLocked(hs []uint64, date int64, single bool) {
	for _, h := range hs {
		if k := x.kept.find(h); k != nil {
			first := *k >> 1 // (and seen again: no longer once)
			if date != 0 && date < first {
				first = date
			}
			*k = keptName(first, false)
			continue
		}
		s, added := x.seen.put(h)
		if added && !single {
			*s = date // the first time
			continue
		}
		first := date
		if !added && *s != 0 && date >= *s { // (a line without a date sets none, as before)
			first = *s
		}
		x.seen.del(h)
		k, _ := x.kept.put(h)
		*k = keptName(first, added) // added here: a single article, seen once
	}
	if x.seen.len() >= x.window {
		x.seen.reset() // names seen once in a whole window are dropped
	}
}

// records are the kept names, dated by their first article (minutes from the month's start;
// dates outside the month, from posters' clocks, are moved to its edge).
func (x *names) records(start time.Time, days uint64) []Record {
	x.mu.Lock()
	defer x.mu.Unlock()
	out := make([]Record, 0, x.kept.len())
	x.kept.each(func(h uint64, k int64) {
		var t time.Time
		if u := k >> 1; u != 0 {
			t = time.Unix(u, 0)
		}
		if !onDays(t, start, days) {
			return // first seen on a day not read (beside a gap, or the day before)
		}
		m := uint16(0)
		if d := t.Sub(start); d > 0 {
			m = uint16(d / time.Minute)
		}
		out = append(out, Record{Hash: h, Minute: m})
		if k&1 != 0 {
			x.ones++
		}
	})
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
// DayList: the days of a mask, as "days 1-3, 5".
func DayList(mask uint64) string { return dayList(mask) }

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

// mapWatch counts the targets placed (read = base plus those placed so far): a target is
// placed once the probes on both sides of it are at most width apart. A map counts the
// months (width a day) and shows its probes on the page (show); a map of days counts the
// slots of one month at a time (width a slot).
type mapWatch struct {
	c       *Crawler
	p       *progress
	targets []time.Time
	width   time.Duration
	base    int64
	show    bool
	mu      sync.Mutex
	dates   []time.Time // sorted
}

func (w *mapWatch) add(d time.Time) {
	i, _ := slices.BinarySearchFunc(w.dates, d, time.Time.Compare)
	w.dates = slices.Insert(w.dates, i, d)
}

func (w *mapWatch) count() {
	placed := 0
	for _, t := range w.targets {
		i, _ := slices.BinarySearchFunc(w.dates, t, time.Time.Compare) // dates[i] >= t
		for i < len(w.dates) && w.dates[i].Equal(t) {
			i++ // at the target: not after it
		}
		if i > 0 && i < len(w.dates) && w.dates[i].Sub(w.dates[i-1]) <= w.width {
			placed++
		}
	}
	if n := w.base + int64(placed); n > w.p.read.Load() {
		w.p.read.Store(n)
	}
}

func (w *mapWatch) DatesStart(group string, first, last int, targets []time.Time, cached []search.DatePoint) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, pt := range cached {
		if !pt.Date.IsZero() {
			w.add(pt.Date)
		}
	}
	w.count()
}
func (w *mapWatch) DateProbe(group string, n int) {}
func (w *mapWatch) DateAnswer(group string, n int, date time.Time) {
	if date.IsZero() {
		return
	}
	if w.show {
		w.c.mu.Lock()
		w.c.points[group] = append(w.c.points[group], search.DatePoint{Article: n, Date: date})
		w.c.mu.Unlock()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.add(date)
	w.count()
}
func (w *mapWatch) DatesDone(group string, res []search.Bracket, err error) {
	if err == nil {
		w.p.read.Store(w.base + int64(len(w.targets)))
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

func (w *mapWatch) LoadQueued(group string, first, last int) {}
func (w *mapWatch) LoadRead(group string, first, last int)   {}
