package p2p

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/search"
	"github.com/baunauhau/nzblnk-turbo/internal/tiles"
)

// storeNet is a network of one other index (a store here), with its questions counted.
type storeNet struct {
	st     *tiles.Store
	mu     sync.Mutex
	asks   int
	slow   time.Duration                 // each answer takes this long
	now    int                           // questions open now ...
	most   int                           // ... and the most at once
	points map[string][]search.DatePoint // date points of server "srv", per group
	also   string                        // a second server with the same points ("": none)
	queued map[TileKey]uint64
}

func (n *storeNet) Have() map[TileKey]NetDays {
	out := map[TileKey]NetDays{}
	hs, _ := n.st.Shared()
	for _, h := range hs {
		out[TileKey{h.Group, h.Month}] = NetDays{Days: h.Days, Peers: 1}
	}
	return out
}

func (n *storeNet) Fetch(_ context.Context, group, month string, days uint64) (uint64, []tiles.Record, string, error) {
	n.mu.Lock()
	n.asks++
	n.now++
	n.most = max(n.most, n.now)
	n.mu.Unlock()
	time.Sleep(n.slow)
	got, recs, err := n.st.DayRecords(group, month, days)
	n.mu.Lock()
	n.now--
	n.mu.Unlock()
	return got, recs, "other", err
}

func (n *storeNet) Peers() []PeerView { return []PeerView{{Name: "other", Addr: "x:1", Up: true}} }

func (n *storeNet) DatesHave() map[string][]NetDates {
	out := map[string][]NetDates{}
	for g, pts := range n.points {
		out[g] = []NetDates{{Server: "srv", Points: len(pts), Peers: 1}}
		if n.also != "" {
			out[g] = append(out[g], NetDates{Server: n.also, Points: len(pts), Peers: 1})
		}
	}
	return out
}

func (n *storeNet) FetchDates(_ context.Context, server, group string) ([]search.DatePoint, string, error) {
	return n.points[group], "other", nil
}

func (n *storeNet) Queued() map[TileKey]uint64 { return n.queued }

func nameRecs(header string, minute uint16) []tiles.Record {
	var out []tiles.Record
	for _, h := range index.NameHashes(header) {
		out = append(out, tiles.Record{Hash: h, Minute: minute})
	}
	return out
}

func dayMinute(d, m int) uint16 { return uint16((d-1)*24*60 + m) }

// crawler: a crawler of the store here with the network's jobs (no news server needed).
func crawler(here *tiles.Store, net Source, dc func(string) search.DateCache) (*tiles.Crawler, *Jobs) {
	cr := tiles.NewCrawler(here, nntp.Config{}, "test", 4, dc)
	x := &Jobs{C: cr, Net: net}
	cr.Extras = []tiles.Extra{x}
	return cr, x
}

func run(t *testing.T, cr *tiles.Crawler) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { cr.Run(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Error("the crawler did not stop")
		}
	})
}

func waitJobs(t *testing.T, cr *tiles.Crawler) []tiles.Job {
	t.Helper()
	deadline := time.Now().Add(120 * time.Second)
	for time.Now().Before(deadline) {
		jobs := cr.Jobs()
		busy := false
		for _, j := range jobs {
			busy = busy || j.State == tiles.StateQueued || j.State == tiles.StateRunning
		}
		if !busy {
			return jobs
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("jobs did not finish")
	return nil
}

func put(t *testing.T, st *tiles.Store, g, m string, days uint64, recs []tiles.Record) {
	t.Helper()
	if _, err := st.Put(tiles.Shard{Header: tiles.Header{Group: g, Month: m, HashBits: tiles.MaxHashBits, Source: tiles.CrawlSource, Days: days}, Records: recs}); err != nil {
		t.Fatal(err)
	}
}

// A fetch job takes the days the other index has and this one not, merges them, and they
// count as read: a read of the month afterwards leaves them out.
func TestFetchJobMerges(t *testing.T) {
	const g, m = "alt.binaries.test", "2016-08"
	hereDir := t.TempDir()
	here, there := tiles.NewStore(hereDir), tiles.NewStore(t.TempDir())
	var mine, theirs []tiles.Record
	for d := 1; d <= 3; d++ {
		mine = append(mine, nameRecs(fmt.Sprintf("Here.Day.%d", d), dayMinute(d, 600))...)
	}
	for d := 2; d <= 12; d++ {
		theirs = append(theirs, nameRecs(fmt.Sprintf("There.Day.%d", d), dayMinute(d, 600))...)
		theirs = append(theirs, nameRecs(fmt.Sprintf("Edge.Day.%d", d), dayMinute(d, 5))...) // near the day before
	}
	put(t, here, g, m, 0b111, mine)
	put(t, there, g, m, (1<<12-1)&^1, theirs) // days 2-12
	net := &storeNet{st: there}
	cr, _ := crawler(here, net, nil)
	run(t, cr)
	if _, err := cr.Add(tiles.JobSpec{Kind: KindFetch, Group: g, Span: "2016"}); err != nil {
		t.Fatal(err)
	}
	jobs := waitJobs(t, cr)
	if len(jobs) != 1 || jobs[0].State != tiles.StateDone || jobs[0].Read != 9 || !strings.Contains(jobs[0].Note, "from other") {
		t.Fatalf("%+v", jobs)
	}
	if net.asks != 3 { // 9 days, 4 a question
		t.Fatalf("%d questions", net.asks)
	}
	if d := tiles.DaysRead(here, g, m); d != 1<<12-1 {
		t.Fatalf("days read %b", d)
	}
	for _, h := range []string{"Here.Day.1", "There.Day.2", "There.Day.4", "There.Day.12", "Edge.Day.4"} {
		if hits, _ := here.Lookup(h, g); len(hits) == 0 {
			t.Fatalf("%s not found after the merge", h)
		}
	}
	// the peer days are in one shard after the merge, the local read stays apart
	files, _ := filepath.Glob(filepath.Join(hereDir, g, m, "*.tile"))
	if len(files) != 2 {
		t.Fatalf("%d shards", len(files))
	}
	// nothing new now: a month queues no job, a fetch of the month says so
	if _, err := cr.Add(tiles.JobSpec{Kind: KindFetch, Group: g, Span: "2016"}); err == nil {
		t.Fatal("a year with nothing new was queued")
	}
	if _, err := cr.Add(tiles.JobSpec{Kind: KindFetch, Group: g}); err == nil {
		t.Fatal("a group with nothing new was queued")
	}
	cr.Add(tiles.JobSpec{Kind: KindFetch, Group: g, Span: m})
	jobs = waitJobs(t, cr)
	if j := jobs[len(jobs)-1]; j.State != tiles.StateDone || j.Note != "nothing new on the network" {
		t.Fatalf("%+v", j)
	}
	// the days taken can be passed on (they are shared like days read)
	if hs, _ := here.Shared(g); len(hs) != 1 || hs[0].Days != 1<<12-1 {
		t.Fatalf("%+v", hs)
	}
	// a fetch running writes the month (a forget waits for it)
	if !(&Jobs{}).Writes(KindFetch) || (&Jobs{}).Writes(KindNetDates) {
		t.Fatal("Writes")
	}
}

// A fetch asks for Parallel batches at a time and writes each as it comes; the month's
// batches are one shard at the end.
func TestFetchParallel(t *testing.T) {
	const g, m = "alt.binaries.test", "2016-08"
	hereDir := t.TempDir()
	here, there := tiles.NewStore(hereDir), tiles.NewStore(t.TempDir())
	var theirs []tiles.Record
	for d := 1; d <= 31; d++ {
		theirs = append(theirs, nameRecs(fmt.Sprintf("There.Day.%d", d), dayMinute(d, 600))...)
	}
	put(t, there, g, m, 1<<31-1, theirs)
	for _, par := range []int{1, 3} {
		os.RemoveAll(filepath.Join(hereDir, g))
		net := &storeNet{st: there, slow: 30 * time.Millisecond}
		cr, x := crawler(here, net, nil)
		x.Parallel = par
		run(t, cr)
		if _, err := cr.Add(tiles.JobSpec{Kind: KindFetch, Group: g, Span: m}); err != nil {
			t.Fatal(err)
		}
		jobs := waitJobs(t, cr)
		if len(jobs) != 1 || jobs[0].State != tiles.StateDone || jobs[0].Read != 31 {
			t.Fatalf("parallel %d: %+v", par, jobs)
		}
		if net.asks != 8 || net.most != par { // 31 days, 4 a question
			t.Fatalf("parallel %d: %d questions, %d at once", par, net.asks, net.most)
		}
		if d := tiles.DaysRead(here, g, m); d != 1<<31-1 {
			t.Fatalf("days read %b", d)
		}
		if hits, _ := here.Lookup("There.Day.29", g); len(hits) == 0 {
			t.Fatal("a day of the last batch is missing")
		}
		if files, _ := filepath.Glob(filepath.Join(hereDir, g, m, "*.tile")); len(files) != 1 {
			t.Fatalf("parallel %d: %d shards", par, len(files))
		}
	}
}

// A fetch waiting is kept in the queue file and comes back at the next start with the
// network; an index without it leaves it out.
func TestFetchQueued(t *testing.T) {
	const g, m = "alt.binaries.test", "2016-08"
	there := tiles.NewStore(t.TempDir())
	put(t, there, g, m, 0b110, nameRecs("There.Day.2", dayMinute(2, 600)))
	qf := filepath.Join(t.TempDir(), "q.json")
	cr, _ := crawler(tiles.NewStore(t.TempDir()), &storeNet{st: there}, nil)
	cr.QueueFile = qf
	if _, err := cr.Add(tiles.JobSpec{Kind: KindFetch, Group: g, Span: m}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(qf); !strings.Contains(string(b), `"fetch"`) {
		t.Fatalf("%s", b)
	}
	again, _ := crawler(tiles.NewStore(t.TempDir()), &storeNet{st: there}, nil)
	again.QueueFile = qf
	if n := again.LoadQueue(); n != 1 {
		t.Fatalf("%d jobs again", n)
	}
	plain := tiles.NewCrawler(tiles.NewStore(t.TempDir()), nntp.Config{}, "test", 4, nil)
	plain.QueueFile = qf
	if n := plain.LoadQueue(); n != 0 {
		t.Fatalf("%d jobs without the network", n)
	}
	if _, err := plain.Add(tiles.JobSpec{Kind: KindFetch, Group: g, Span: m}); err == nil {
		t.Fatal("a fetch without the network was queued")
	}
}

// One day: only that day is taken.
func TestFetchJobDay(t *testing.T) {
	const g, m = "alt.binaries.test", "2016-08"
	here, there := tiles.NewStore(t.TempDir()), tiles.NewStore(t.TempDir())
	put(t, there, g, m, 0b1110, append(nameRecs("A.2", dayMinute(2, 60)), nameRecs("A.3", dayMinute(3, 60))...))
	cr, _ := crawler(here, &storeNet{st: there}, nil)
	run(t, cr)
	if _, err := cr.Add(tiles.JobSpec{Kind: KindFetch, Group: g, Span: "2016-08-03"}); err != nil {
		t.Fatal(err)
	}
	waitJobs(t, cr)
	if d := tiles.DaysRead(here, g, m); d != 1<<2 {
		t.Fatalf("%b", d)
	}
	if hits, _ := here.Lookup("A.2", g); len(hits) != 0 {
		t.Fatal("a day not asked for came")
	}
}

// The page's model gets the network's days, a group only the others have, the date
// points and what the others have queued.
func TestJobsView(t *testing.T) {
	st := tiles.NewStore(t.TempDir())
	put(t, st, "alt.binaries.here", "2016-08", 1, nameRecs("Here.1", dayMinute(1, 60)))
	v, err := tiles.BuildView(st, t.TempDir(), 4, time.Date(2017, 1, 5, 0, 0, 0, 0, time.UTC), nil)
	if err != nil {
		t.Fatal(err)
	}
	there := tiles.NewStore(t.TempDir())
	put(t, there, "alt.binaries.only.there", "2016-08", 0b11, nameRecs("There.1", dayMinute(1, 60)))
	dir := t.TempDir()
	index.NewDateCache(dir, "srv").Add("alt.binaries.dates.only", []search.DatePoint{{Article: 1, Date: time.Date(2016, 8, 1, 1, 0, 0, 0, time.UTC)}})
	net := &storeNet{st: there, points: map[string][]search.DatePoint{"alt.binaries.dates.only": make([]search.DatePoint, 50)},
		queued: map[TileKey]uint64{{"alt.binaries.here", "2016-08"}: 1 << 2, {"alt.binaries.elsewhere", "2016-08"}: 1}}
	cr, x := crawler(st, net, nil)
	x.DatesDir = dir
	cr.MyServers = func() map[string]bool { return map[string]bool{"srv": true} }
	x.View(&v)
	v.SortGroups()
	nv := v.Ext["network"].(*netView)
	if len(v.Groups) != 3 || v.Groups[0].Name != "alt.binaries.dates.only" || len(nv.Peers) != 1 {
		t.Fatalf("%+v", v.Groups)
	}
	i, _ := v.MonthAt("2016-08")
	if g := nv.Groups["alt.binaries.only.there"]; g == nil || g.Net[i] != 0b11 || g.NetPeers[i] != 1 {
		t.Fatalf("%+v", g)
	}
	if g := nv.Groups["alt.binaries.dates.only"]; g == nil || len(g.Dates) != 1 || g.Dates[0].Here != 1 || !g.Dates[0].Mine || g.Dates[0].Points != 50 {
		t.Fatalf("%+v", g)
	}
	if g := nv.Groups["alt.binaries.here"]; g == nil || g.Queued[i] != 1<<2 || nv.Groups["alt.binaries.elsewhere"] != nil {
		t.Fatalf("%+v", nv.Groups)
	}
}

// Date points from the network fill only the slots empty here.
func TestNetDatesJob(t *testing.T) {
	dir := t.TempDir()
	dc := func(server string) search.DateCache { return index.NewDateCache(dir, server) }
	at := func(h int) time.Time { return time.Date(2016, 8, 1, h, 30, 0, 0, time.UTC) }
	dc("srv").Add("alt.binaries.test", []search.DatePoint{{Article: 100, Date: at(0)}}) // checked here
	net := &storeNet{st: tiles.NewStore(t.TempDir()), points: map[string][]search.DatePoint{
		"alt.binaries.test": {{Article: 999, Date: at(1)}, {Article: 400, Date: at(4)}, {Article: 700, Date: at(7)}}}}
	cr, _ := crawler(tiles.NewStore(t.TempDir()), net, dc)
	run(t, cr)
	if _, err := cr.Add(tiles.JobSpec{Kind: KindNetDates, Group: "alt.binaries.other"}); err == nil {
		t.Fatal("a group without points there was queued")
	}
	if _, err := cr.Add(tiles.JobSpec{Kind: KindNetDates, Group: "alt.binaries.test", Server: "srv"}); err != nil {
		t.Fatal(err)
	}
	jobs := waitJobs(t, cr)
	if j := jobs[0]; j.State != tiles.StateDone || !strings.HasPrefix(j.Note, "2 new date points of 1 server") || j.Server != "srv" {
		t.Fatalf("%+v", j)
	}
	got := map[int]bool{}
	for _, p := range index.NewDateCache(dir, "srv").Points("alt.binaries.test") {
		got[p.Article] = true
	}
	if !got[100] || got[999] || !got[400] || !got[700] {
		t.Fatalf("%v (the point checked here must stay)", got)
	}
}

// Without a server named, date points come only of the servers configured here (other
// servers number their articles differently); a fetch takes them along (TakeDates).
func TestNetDatesOnlyMine(t *testing.T) {
	const g, m = "alt.binaries.test", "2016-08"
	dir := t.TempDir()
	dc := func(server string) search.DateCache { return index.NewDateCache(dir, server) }
	at := func(h int) time.Time { return time.Date(2016, 8, 1, h, 30, 0, 0, time.UTC) }
	there := tiles.NewStore(t.TempDir())
	put(t, there, g, m, 0b110, nameRecs("There.Day.2", dayMinute(2, 600)))
	net := &storeNet{st: there, also: "far.example", points: map[string][]search.DatePoint{
		g: {{Article: 100, Date: at(1)}, {Article: 400, Date: at(4)}, {Article: 700, Date: at(7)}}}}
	cr, x := crawler(tiles.NewStore(t.TempDir()), net, dc)
	mine := map[string]bool{"srv": true}
	cr.MyServers = func() map[string]bool { return mine }
	x.TakeDates = true
	run(t, cr)
	// a fetch of days takes the points of the own server along, not those of the other
	if _, err := cr.Add(tiles.JobSpec{Kind: KindFetch, Group: g, Span: m}); err != nil {
		t.Fatal(err)
	}
	jobs := waitJobs(t, cr)
	if j := jobs[0]; j.State != tiles.StateDone || !strings.Contains(j.Note, "; 3 date points of 1 server(s) taken too") {
		t.Fatalf("%+v", j)
	}
	if n := len(dc("srv").Points(g)); n != 3 {
		t.Fatalf("%d points of srv", n)
	}
	if n := len(dc("far.example").Points(g)); n != 0 {
		t.Fatalf("%d points of the server not configured here", n)
	}
	// only points of servers not configured here: refused, unless the server is named
	mine = map[string]bool{}
	if _, err := cr.Add(tiles.JobSpec{Kind: KindNetDates, Group: g}); err == nil || !strings.Contains(err.Error(), "not configured here") {
		t.Fatalf("%v", err)
	}
	if _, err := cr.Add(tiles.JobSpec{Kind: KindNetDates, Group: g, Server: "far.example"}); err != nil {
		t.Fatal(err)
	}
	jobs = waitJobs(t, cr)
	if j := jobs[len(jobs)-1]; j.State != tiles.StateDone || !strings.HasPrefix(j.Note, "3 new date points of 1 server") {
		t.Fatalf("%+v", j)
	}
}

// Without TakeDates a fetch takes only the days.
func TestFetchWithoutDates(t *testing.T) {
	const g, m = "alt.binaries.test", "2016-08"
	dir := t.TempDir()
	dc := func(server string) search.DateCache { return index.NewDateCache(dir, server) }
	there := tiles.NewStore(t.TempDir())
	put(t, there, g, m, 0b10, nameRecs("There.Day.2", dayMinute(2, 600)))
	net := &storeNet{st: there, points: map[string][]search.DatePoint{g: {{Article: 100, Date: time.Date(2016, 8, 1, 1, 0, 0, 0, time.UTC)}}}}
	cr, _ := crawler(tiles.NewStore(t.TempDir()), net, dc)
	run(t, cr)
	cr.Add(tiles.JobSpec{Kind: KindFetch, Group: g, Span: m})
	if j := waitJobs(t, cr)[0]; j.State != tiles.StateDone || strings.Contains(j.Note, "date points") {
		t.Fatalf("%+v", j)
	}
	if n := len(dc("srv").Points(g)); n != 0 {
		t.Fatalf("%d points taken", n)
	}
}
