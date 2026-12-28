package tiles

import (
	"context"
	"errors"
	"fmt"
	"math/bits"
	"sort"
	"strings"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/search"
)

// fetchBatch: the days of one question to the network (a busy day can have a million
// names; the network side asks for fewer when an answer is too large).
const fetchBatch = 4

// runNet runs the fetch jobs one after another until ctx ends.
func (c *Crawler) runNet(ctx context.Context) {
	for {
		j := c.nextNet()
		if j == nil {
			select {
			case <-ctx.Done():
				return
			case <-c.netWake():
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
		c.mu.Unlock()
		c.log().Info("job start", "id", j.ID, "kind", j.Kind, "group", j.Group, "month", j.Month, "day", j.Day, "lane", laneName(laneNet))
		var note string
		var err error
		if j.Kind == KindNetDates {
			note, err = c.fetchDates(jctx, j, p)
		} else {
			note, err = c.fetch(jctx, j, p)
			if err == nil {
				note += c.takeDates(jctx, j.Group)
			}
		}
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
			j.Note = "paused: the days taken are in the index"
		case err == nil:
			j.State = StateDone
		case errors.Is(err, context.Canceled):
			j.State = StateCancelled
		default:
			j.State, j.Error = StateFailed, err.Error()
		}
		c.log().Info("job end", "id", j.ID, "state", j.State, "read", j.Read, "total", j.Total, "names", j.Names,
			"took", c.now().Sub(j.Started).Round(time.Second), "note", note, "err", err, "lane", laneName(laneNet))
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

// netWake: the queue changed (nil for a Crawler not made by NewCrawler: it then looks every
// 5 s).
func (c *Crawler) netWake() <-chan struct{} { return c.netCh }

func (c *Crawler) nextNet() *Job {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.hold.Load() {
		return nil
	}
	for _, forced := range []bool{true, false} {
		for _, j := range c.jobs {
			if j.State == StateQueued && (j.forced || !forced) && laneOf(j) == laneNet {
				j.State, j.Started, j.forced = StateRunning, c.now(), false
				return j
			}
		}
	}
	return nil
}

// fetch takes the days of the job's month the network has and this index does not, a
// few at a time: each batch is in the index as soon as it came (a pause keeps them).
func (c *Crawler) fetch(ctx context.Context, j *Job, p *progress) (string, error) {
	nd := c.Net.Have()[TileKey{j.Group, j.Month}]
	want := nd.Days &^ DaysRead(c.Store, j.Group, j.Month) & AllDays(j.Month)
	if j.Day > 0 {
		want &= 1 << (j.Day - 1)
	}
	if want == 0 {
		if nd.Peers == 0 {
			return "no other computer has days of it now", nil
		}
		return "nothing new on the network", nil
	}
	p.total.Store(int64(bits.OnesCount64(want)))
	var got uint64
	from := map[string]bool{}
	var last error
	for left := want; left != 0; {
		var batch uint64
		for d := left; d != 0 && bits.OnesCount64(batch) < fetchBatch; d &= d - 1 {
			batch |= d & -d
		}
		left &^= batch
		g, recs, who, err := c.Net.Fetch(ctx, j.Group, j.Month, batch)
		if g &= batch; g != 0 {
			n, perr := c.Store.PutPeer(j.Group, j.Month, g, recs)
			if perr != nil {
				return "", perr
			}
			got |= g
			p.read.Add(int64(bits.OnesCount64(g)))
			p.names.Add(int64(n))
			if who != "" {
				from[who] = true
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			last = err
		}
	}
	var names []string
	for w := range from {
		names = append(names, w)
	}
	note := "nothing taken"
	if got != 0 {
		note = fmt.Sprintf("%s taken (%d names)", dayList(got), p.names.Load())
	}
	if len(names) > 0 {
		note += " from " + joinSorted(names)
	}
	if missed := want &^ got; missed != 0 {
		note += fmt.Sprintf("; not given: %s", dayList(missed))
		if got == 0 && last != nil {
			return note, last
		}
	}
	return note, nil
}

// keys: the keys of a set.
func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func joinSorted(s []string) string {
	sort.Strings(s)
	return strings.Join(s, ", ")
}

// MyServer: the date points of this server (its folder or host) are of use here.
func (c *Crawler) MyServer(server string) bool {
	return c.MyServers == nil || c.MyServers()[index.Folder(server)]
}

// fetchDates takes the date points of the job's group from the network: per server they
// fill only the slots that have none here. Without Job.Server only those of MyServers.
func (c *Crawler) fetchDates(ctx context.Context, j *Job, p *progress) (string, error) {
	offers, others := c.dateOffers(j.Group, j.Server)
	if len(offers) == 0 {
		if others > 0 {
			return fmt.Sprintf("the network has date points of it only of %d server(s) not configured here", others), nil
		}
		return "no date points of it on the network now", nil
	}
	if c.Dates == nil {
		return "", errors.New("no date cache here")
	}
	p.total.Store(int64(len(offers)))
	added, servers, names, last := c.copyDates(ctx, j.Group, offers, p)
	note := fmt.Sprintf("%d new date points of %d server(s)", added, servers)
	if names != "" {
		note += " from " + names
	}
	if added == 0 && last != nil {
		return note, last
	}
	return note, nil
}

// dateOffers: the servers the network has date points of the group of (only server, if
// set; else those of MyServers), and how many other servers were left out.
func (c *Crawler) dateOffers(group, server string) (offers []NetDates, others int) {
	for _, d := range c.Net.DatesHave()[group] {
		switch {
		case server != "" && d.Server != server:
		case server == "" && !c.MyServer(d.Server):
			others++
		default:
			offers = append(offers, d)
		}
	}
	return offers, others
}

// copyDates takes the date points of the offers into the date cache here (only into slots
// without one). p (optional) counts the servers done and the points added.
func (c *Crawler) copyDates(ctx context.Context, group string, offers []NetDates, p *progress) (added, servers int, from string, last error) {
	who := map[string]bool{}
	for _, o := range offers {
		pts, by, err := c.Net.FetchDates(ctx, o.Server, group)
		if err != nil {
			if ctx.Err() != nil {
				return added, servers, joinSorted(keys(who)), ctx.Err()
			}
			last = err
			continue
		}
		dc := c.Dates(o.Server)
		n := len(pts)
		if am, ok := dc.(interface {
			AddMissing(string, []search.DatePoint) int
		}); ok {
			n = am.AddMissing(group, pts)
		} else {
			dc.Add(group, pts)
		}
		added += n
		if n > 0 {
			servers++
		}
		who[by] = true
		if p != nil {
			p.read.Add(1)
			p.names.Add(int64(n))
		}
	}
	return added, servers, joinSorted(keys(who)), last
}

// takeDates (after a fetch, with TakeDates): the group's date points of MyServers where
// the network has more than here; "" when nothing was taken.
func (c *Crawler) takeDates(ctx context.Context, group string) string {
	if !c.TakeDates || c.Net == nil || c.Dates == nil {
		return ""
	}
	offers, _ := c.dateOffers(group, "")
	var more []NetDates
	for _, o := range offers {
		if o.Points > len(c.Dates(o.Server).Points(group)) {
			more = append(more, o)
		}
	}
	if len(more) == 0 {
		return ""
	}
	added, servers, _, _ := c.copyDates(ctx, group, more, nil)
	if added == 0 {
		return ""
	}
	return fmt.Sprintf("; %d date points of %d server(s) taken too", added, servers)
}
