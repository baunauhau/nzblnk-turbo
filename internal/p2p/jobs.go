package p2p

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"math/bits"
	"sort"
	"strings"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/search"
	"github.com/baunauhau/nzblnk-turbo/internal/tiles"
)

// The job kinds of the network.
const (
	// KindFetch: take the days of a year, a month, a day or ("") every month from the other
	// computers of the network that have them and this index does not
	KindFetch = "fetch"
	// KindNetDates: take the date points of a group from the other computers (Job.Server:
	// of that server only, "" = of the servers configured here); they only fill slots empty
	// here
	KindNetDates = "netdates"
)

// fetchBatch: the days of one question to the network (a busy day can have a million
// names; the network side asks for fewer when an answer is too large).
const fetchBatch = 4

//go:embed page.html
var page string

// Jobs are the network's jobs for the crawler (a tiles.Extra): days and date points taken
// from the other computers, and the network's part of the page.
type Jobs struct {
	C   *tiles.Crawler
	Net Source
	// TakeDates: a fetch takes the group's date points of the servers configured here too,
	// when the network has more of them than here
	TakeDates bool
	// DatesDir: the date cache folder (the page shows how many points are here)
	DatesDir string
	// Parallel: the batches of days a fetch asks for at the same time (0 = DefaultParallel)
	Parallel int
}

// DefaultParallel: the batches a fetch asks for at once when [network] sets none.
const DefaultParallel = 4

var _ tiles.Extra = (*Jobs)(nil)

func (x *Jobs) Name() string            { return "network" }
func (x *Jobs) Kinds() []string         { return []string{KindFetch, KindNetDates} }
func (x *Jobs) Writes(kind string) bool { return kind == KindFetch }
func (x *Jobs) Page() string            { return page }
func (x *Jobs) store() *tiles.Store     { return x.C.Store }
func (x *Jobs) read(g, m string) uint64 { return tiles.DaysRead(x.store(), g, m) }
func (x *Jobs) newDays(k TileKey, have map[TileKey]NetDays) bool {
	return have[k].Days&^x.read(k.Group, k.Month) != 0
}

func (x *Jobs) now() time.Time {
	if x.C.Now != nil {
		return x.C.Now()
	}
	return time.Now()
}

// Plan checks a request and returns its jobs: a fetch per month with days new on the
// network, a date job per group.
func (x *Jobs) Plan(s tiles.JobSpec) ([]tiles.Job, error) {
	if s.Kind == KindNetDates {
		ok, any := false, false
		for _, d := range x.Net.DatesHave()[s.Group] {
			any = true
			ok = ok || (s.Server == "" && x.C.MyServer(d.Server)) || d.Server == s.Server
		}
		if !ok && any && s.Server == "" {
			return nil, errors.New("the network has date points of this group only of servers not configured here")
		}
		if !ok {
			return nil, errors.New("no date points of this group on the network")
		}
		return []tiles.Job{{Server: s.Server}}, nil
	}
	cur := tiles.MonthOf(x.now())
	var out []tiles.Job
	switch len(s.Span) {
	case 0: // every month with days new on the network
		var ms []string
		have := x.Net.Have()
		for k := range have {
			if k.Group == s.Group && x.newDays(k, have) {
				ms = append(ms, k.Month)
			}
		}
		sort.Strings(ms)
		for _, m := range ms {
			out = append(out, tiles.Job{Month: m})
		}
		if len(out) == 0 {
			return nil, errors.New("nothing new on the network for this group")
		}
		return out, nil
	case 4:
		for m := 1; m <= 12; m++ {
			if mm := fmt.Sprintf("%s-%02d", s.Span, m); mm <= cur && tiles.Days(mm) > 0 {
				out = append(out, tiles.Job{Month: mm})
			}
		}
	case 7:
		if tiles.Days(s.Span) > 0 && s.Span <= cur {
			out = []tiles.Job{{Month: s.Span}}
		}
	case 10:
		if d, err := time.Parse(time.DateOnly, s.Span); err == nil {
			if d.AddDate(0, 0, 1).After(x.now()) {
				return nil, errors.New("this day is not over yet (UTC)")
			}
			out = []tiles.Job{{Month: tiles.MonthOf(d), Day: d.Day()}}
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no such day, month or year")
	}
	if len(s.Span) == 4 { // only the months with days new there
		have := x.Net.Have()
		var keep []tiles.Job
		for _, j := range out {
			if x.newDays(TileKey{s.Group, j.Month}, have) {
				keep = append(keep, j)
			}
		}
		if out = keep; len(out) == 0 {
			return nil, errors.New("nothing new on the network for this year")
		}
	}
	return out, nil
}

// Run runs a fetch (and takes the date points along, with TakeDates) or a date job.
func (x *Jobs) Run(ctx context.Context, j tiles.Job, p tiles.Progress) (string, error) {
	if j.Kind == KindNetDates {
		return x.fetchDates(ctx, j, p)
	}
	note, err := x.fetch(ctx, j, p)
	if err == nil {
		note += x.takeDates(ctx, j.Group)
	}
	return note, err
}

// fetch takes the days of the job's month the network has and this index does not, a
// few at a time: each batch is in the index as soon as it came (a pause keeps them).
func (x *Jobs) fetch(ctx context.Context, j tiles.Job, p tiles.Progress) (string, error) {
	nd := x.Net.Have()[TileKey{j.Group, j.Month}]
	want := nd.Days &^ x.read(j.Group, j.Month) & tiles.AllDays(j.Month)
	if j.Day > 0 {
		want &= 1 << (j.Day - 1)
	}
	if want == 0 {
		if nd.Peers == 0 {
			return "no other computer has days of it now", nil
		}
		return "nothing new on the network", nil
	}
	p.SetTotal(int64(bits.OnesCount64(want)))
	var got uint64
	defer func() {
		if got != 0 {
			x.store().Compact(j.Group, j.Month) // once, also when paused: the batches as one
		}
	}()
	// the batches, asked for Parallel at a time; each is written here as it comes
	var batches []uint64
	for left := want; left != 0; {
		var batch uint64
		for d := left; d != 0 && bits.OnesCount64(batch) < fetchBatch; d &= d - 1 {
			batch |= d & -d
		}
		left &^= batch
		batches = append(batches, batch)
	}
	type result struct {
		batch, got uint64
		recs       []tiles.Record
		who        string
		err        error
	}
	par := x.Parallel
	if par <= 0 {
		par = DefaultParallel
	}
	fctx, stop := context.WithCancel(ctx)
	defer stop()
	todo, results := make(chan uint64), make(chan result)
	for i := 0; i < min(par, len(batches)); i++ {
		go func() {
			for b := range todo {
				g, recs, who, err := x.Net.Fetch(fctx, j.Group, j.Month, b)
				select {
				case results <- result{b, g, recs, who, err}:
				case <-fctx.Done():
					return
				}
			}
		}()
	}
	go func() {
		defer close(todo)
		for _, b := range batches {
			select {
			case todo <- b:
			case <-fctx.Done():
				return
			}
		}
	}()
	from := map[string]bool{}
	var last error
	for range batches {
		var r result
		select {
		case r = <-results:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		batch, g, recs, who, err := r.batch, r.got, r.recs, r.who, r.err
		if g &= batch; g != 0 {
			n, perr := x.store().AddPeer(j.Group, j.Month, g, recs)
			if perr != nil {
				return "", perr
			}
			got |= g
			p.Add(int64(bits.OnesCount64(g)), int64(n))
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
	note := "nothing taken"
	if got != 0 {
		note = fmt.Sprintf("%s taken (%d names)", tiles.DayList(got), p.Names())
	}
	if len(from) > 0 {
		note += " from " + joinSorted(keys(from))
	}
	if missed := want &^ got; missed != 0 {
		note += fmt.Sprintf("; not given: %s", tiles.DayList(missed))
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

// fetchDates takes the date points of the job's group from the network: per server they
// fill only the slots that have none here. Without Job.Server only those of the servers
// configured here.
func (x *Jobs) fetchDates(ctx context.Context, j tiles.Job, p tiles.Progress) (string, error) {
	offers, others := x.dateOffers(j.Group, j.Server)
	if len(offers) == 0 {
		if others > 0 {
			return fmt.Sprintf("the network has date points of it only of %d server(s) not configured here", others), nil
		}
		return "no date points of it on the network now", nil
	}
	if x.C.Dates == nil {
		return "", errors.New("no date cache here")
	}
	p.SetTotal(int64(len(offers)))
	added, servers, names, last := x.copyDates(ctx, j.Group, offers, p)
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
// set; else those configured here), and how many other servers were left out.
func (x *Jobs) dateOffers(group, server string) (offers []NetDates, others int) {
	for _, d := range x.Net.DatesHave()[group] {
		switch {
		case server != "" && d.Server != server:
		case server == "" && !x.C.MyServer(d.Server):
			others++
		default:
			offers = append(offers, d)
		}
	}
	return offers, others
}

// copyDates takes the date points of the offers into the date cache here (only into slots
// without one). p (optional) counts the servers done and the points added.
func (x *Jobs) copyDates(ctx context.Context, group string, offers []NetDates, p tiles.Progress) (added, servers int, from string, last error) {
	who := map[string]bool{}
	for _, o := range offers {
		pts, by, err := x.Net.FetchDates(ctx, o.Server, group)
		if err != nil {
			if ctx.Err() != nil {
				return added, servers, joinSorted(keys(who)), ctx.Err()
			}
			last = err
			continue
		}
		dc := x.C.Dates(o.Server)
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
			p.Add(1, int64(n))
		}
	}
	return added, servers, joinSorted(keys(who)), last
}

// takeDates (after a fetch, with TakeDates): the group's date points of the servers
// configured here where the network has more than here; "" when nothing was taken.
func (x *Jobs) takeDates(ctx context.Context, group string) string {
	if !x.TakeDates || x.C.Dates == nil {
		return ""
	}
	offers, _ := x.dateOffers(group, "")
	var more []NetDates
	for _, o := range offers {
		if o.Points > len(x.C.Dates(o.Server).Points(group)) {
			more = append(more, o)
		}
	}
	if len(more) == 0 {
		return ""
	}
	added, servers, _, _ := x.copyDates(ctx, group, more, nil)
	if added == 0 {
		return ""
	}
	return fmt.Sprintf("; %d date points of %d server(s) taken too", added, servers)
}

// netGroup is the network's part of a group's row (View.Ext["network"]).
type netGroup struct {
	Net      []uint64   `json:"net"`                  // per month, the days the others have (bit d-1 = day d)
	NetPeers []int      `json:"net_peers"`            // per month, how many of them have some
	Queued   []uint64   `json:"net_queued,omitempty"` // per month, the days the others have queued to read
	Dates    []NetDates `json:"net_dates,omitempty"`  // the date points the network has of it, per server
}

type netView struct {
	Peers  []PeerView           `json:"peers"`
	Groups map[string]*netGroup `json:"groups"`
}

// View puts what the network has into the page's model: a group only the others have gets
// a row of its own.
func (x *Jobs) View(v *tiles.View) {
	var here map[string]map[string]int
	if x.DatesDir != "" {
		here = index.Servers(x.DatesDir)
	}
	nv := buildView(v, x.Net.Have(), x.Net.DatesHave(), here)
	nv.Peers = x.Net.Peers()
	for _, g := range nv.Groups {
		for k := range g.Dates {
			g.Dates[k].Mine = x.C.MyServer(g.Dates[k].Server)
		}
	}
	if q, ok := x.Net.(Queuer); ok {
		addQueued(v, nv, q.Queued())
	}
	if v.Ext == nil {
		v.Ext = map[string]any{}
	}
	v.Ext["network"] = nv
}

// buildView: the days and date points of the network, per group of the view (here: the
// points per server and group in the date cache here, from index.Servers).
func buildView(v *tiles.View, have map[TileKey]NetDays, dates map[string][]NetDates, here map[string]map[string]int) *netView {
	nv := &netView{Groups: map[string]*netGroup{}}
	row := func(name string) *netGroup {
		v.AddGroup(name)
		g := nv.Groups[name]
		if g == nil {
			g = &netGroup{Net: make([]uint64, v.Months), NetPeers: make([]int, v.Months)}
			nv.Groups[name] = g
		}
		return g
	}
	for g, ds := range dates {
		if !tiles.SafeGroup(g) {
			continue
		}
		r := row(g)
		for _, d := range ds {
			d.Here = here[d.Server][g]
			r.Dates = append(r.Dates, d)
		}
	}
	for k, nd := range have {
		i, ok := v.MonthAt(k.Month)
		if !ok || !tiles.SafeGroup(k.Group) {
			continue
		}
		g := row(k.Group)
		g.Net[i] |= nd.Days & tiles.AllDays(k.Month)
		g.NetPeers[i] = max(g.NetPeers[i], nd.Peers)
	}
	return nv
}

// addQueued marks the days the others have queued, in the groups shown here (a group only
// queued elsewhere is not added).
func addQueued(v *tiles.View, nv *netView, q map[TileKey]uint64) {
	shown := map[string]bool{}
	for _, g := range v.Groups {
		shown[g.Name] = true
	}
	for k, d := range q {
		i, ok := v.MonthAt(k.Month)
		if !ok || !shown[k.Group] {
			continue
		}
		g := nv.Groups[k.Group]
		if g == nil {
			g = &netGroup{Net: make([]uint64, v.Months), NetPeers: make([]int, v.Months)}
			nv.Groups[k.Group] = g
		}
		if g.Queued == nil {
			g.Queued = make([]uint64, v.Months)
		}
		g.Queued[i] |= d & tiles.AllDays(k.Month)
	}
}
