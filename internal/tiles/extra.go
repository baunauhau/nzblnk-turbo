package tiles

import (
	"context"
	"errors"
	"time"
)

// Extra brings job kinds of its own to the crawler (nzblnk-indexer adds them): its jobs
// need no news server; they run one after another in a lane of their own, beside the reads.
type Extra interface {
	// Name names its lane (the log)
	Name() string
	// Kinds: the job kinds it runs
	Kinds() []string
	// Plan checks a request of one of its kinds (the group checked and in lower case) and
	// returns the jobs to queue: Kind, Group, Month, Day and Server set
	Plan(s JobSpec) ([]Job, error)
	// Run runs one of its jobs; p counts for the page what it did
	Run(ctx context.Context, j Job, p Progress) (note string, err error)
	// Writes: a running job of this kind may write days of the tiles of its month
	Writes(kind string) bool
	// View adds its part to the page's model (View.Ext, rows of groups only it knows)
	View(v *View)
	// Page: HTML put into the page before its script (styles, and a script that sets the
	// page's hooks, window.X)
	Page() string
}

// Progress is what a job of an Extra counts for the page.
type Progress interface {
	SetTotal(n int64)
	Add(done, names int64)
	Done() int64
	Names() int64
}

func (p *progress) SetTotal(n int64)      { p.total.Store(n) }
func (p *progress) Add(done, names int64) { p.read.Add(done); p.names.Add(names) }
func (p *progress) Done() int64           { return p.read.Load() }
func (p *progress) Names() int64          { return p.names.Load() }

// extraOf is the Extra that runs a kind (nil = a kind of the crawler's own, or none).
func (c *Crawler) extraOf(kind string) Extra {
	for _, x := range c.Extras {
		for _, k := range x.Kinds() {
			if k == kind {
				return x
			}
		}
	}
	return nil
}

// runExtra runs the jobs of x one after another until ctx ends.
func (c *Crawler) runExtra(ctx context.Context, x Extra) {
	for {
		j := c.nextExtra(x)
		if j == nil {
			select {
			case <-ctx.Done():
				return
			case <-c.extraWake():
				continue
			case <-time.After(5 * time.Second):
				continue
			}
		}
		jctx, cancel := context.WithCancel(ctx)
		p := &progress{}
		c.mu.Lock()
		c.cancels[j.ID] = cancel
		c.live[j.ID] = p
		run := *j
		c.mu.Unlock()
		c.log().Info("job start", "id", j.ID, "kind", j.Kind, "group", j.Group, "month", j.Month, "day", j.Day, "lane", x.Name())
		note, err := x.Run(jctx, run, p)
		if err != nil && jctx.Err() != nil {
			err = context.Canceled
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
			j.Note = "paused: what it did is kept"
		case err == nil:
			j.State = StateDone
		case errors.Is(err, context.Canceled):
			j.State = StateCancelled
		default:
			j.State, j.Error = StateFailed, err.Error()
		}
		c.log().Info("job end", "id", j.ID, "state", j.State, "read", j.Read, "total", j.Total, "names", j.Names,
			"took", c.now().Sub(j.Started).Round(time.Second), "note", note, "err", err, "lane", x.Name())
		if ctx.Err() == nil {
			c.saveQueue()
		}
		c.mu.Unlock()
		c.signal()
		if ctx.Err() != nil {
			return
		}
	}
}

// extraWake: the queue changed (nil for a Crawler not made by NewCrawler: it then looks
// every 5 s).
func (c *Crawler) extraWake() <-chan struct{} { return c.extraCh }

func (c *Crawler) nextExtra(x Extra) *Job {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.oldHold()
	if c.laneHeld(x.Name()) {
		return nil
	}
	for _, forced := range []bool{true, false} {
		for _, j := range c.jobs {
			if j.State == StateQueued && (j.forced || !forced) && c.extraOf(j.Kind) == x {
				j.State, j.Started, j.forced = StateRunning, c.now(), false
				return j
			}
		}
	}
	return nil
}
