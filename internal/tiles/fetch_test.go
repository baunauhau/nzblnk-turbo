package tiles

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/search"
)

// storeNet is a network of one other index (a store here), with its questions counted.
type storeNet struct {
	st     *Store
	asks   int
	points map[string][]search.DatePoint // date points of server "srv", per group
	also   string                        // a second server with the same points ("": none)
}

func (n *storeNet) Have() map[TileKey]NetDays {
	out := map[TileKey]NetDays{}
	hs, _ := n.st.Shared()
	for _, h := range hs {
		out[TileKey{h.Group, h.Month}] = NetDays{Days: h.Days, Peers: 1}
	}
	return out
}

func (n *storeNet) Fetch(_ context.Context, group, month string, days uint64) (uint64, []Record, string, error) {
	n.asks++
	got, recs, err := n.st.DayRecords(group, month, days)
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

func nameRecs(header string, minute uint16) []Record {
	var out []Record
	for _, h := range index.NameHashes(header) {
		out = append(out, Record{Hash: h, Minute: minute})
	}
	return out
}

func dayMinute(d, m int) uint16 { return uint16((d-1)*24*60 + m) }

// A fetch job takes the days the other index has and this one not, merges them, and they
// count as read: a read of the month afterwards leaves them out.
func TestFetchJobMerges(t *testing.T) {
	const g, m = "alt.binaries.test", "2016-08"
	here, there := NewStore(t.TempDir()), NewStore(t.TempDir())
	put := func(st *Store, days uint64, recs []Record) {
		t.Helper()
		if _, err := st.Put(Shard{Header: Header{Group: g, Month: m, HashBits: MaxHashBits, Source: CrawlSource, Days: days}, Records: recs}); err != nil {
			t.Fatal(err)
		}
	}
	var mine, theirs []Record
	for d := 1; d <= 3; d++ {
		mine = append(mine, nameRecs(fmt.Sprintf("Here.Day.%d", d), dayMinute(d, 600))...)
	}
	for d := 2; d <= 12; d++ {
		theirs = append(theirs, nameRecs(fmt.Sprintf("There.Day.%d", d), dayMinute(d, 600))...)
		theirs = append(theirs, nameRecs(fmt.Sprintf("Edge.Day.%d", d), dayMinute(d, 5))...) // near the day before
	}
	put(here, 0b111, mine)
	put(there, (1<<12-1)&^1, theirs) // days 2-12
	net := &storeNet{st: there}
	cr := NewCrawler(here, nntp.Config{}, "test", 4, nil)
	cr.Net = net
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runCrawler(t, ctx, cr)
	if _, err := cr.Add(JobSpec{Kind: KindFetch, Group: g, Span: "2016"}); err != nil {
		t.Fatal(err)
	}
	jobs := waitJobs(t, cr)
	if len(jobs) != 1 || jobs[0].State != StateDone || jobs[0].Read != 9 || !strings.Contains(jobs[0].Note, "from other") {
		t.Fatalf("%+v", jobs)
	}
	if net.asks != 3 { // 9 days, 4 a question
		t.Fatalf("%d questions", net.asks)
	}
	if d := DaysRead(here, g, m); d != 1<<12-1 {
		t.Fatalf("days read %b", d)
	}
	for _, h := range []string{"Here.Day.1", "There.Day.2", "There.Day.4", "There.Day.12", "Edge.Day.4"} {
		if hits, _ := here.Lookup(h, g); len(hits) == 0 {
			t.Fatalf("%s not found after the merge", h)
		}
	}
	// the peer days are in one shard after the merge, the local read stays apart
	files, _ := filepath.Glob(filepath.Join(here.dir, g, m, "*"+ext))
	if len(files) != 2 {
		t.Fatalf("%d shards", len(files))
	}
	// nothing new now: a month queues no job, a fetch of the month says so
	if _, err := cr.Add(JobSpec{Kind: KindFetch, Group: g, Span: "2016"}); err == nil {
		t.Fatal("a year with nothing new was queued")
	}
	if _, err := cr.Add(JobSpec{Kind: KindFetch, Group: g}); err == nil {
		t.Fatal("a group with nothing new was queued")
	}
	cr.Add(JobSpec{Kind: KindFetch, Group: g, Span: m})
	jobs = waitJobs(t, cr)
	if j := jobs[len(jobs)-1]; j.State != StateDone || j.Note != "nothing new on the network" {
		t.Fatalf("%+v", j)
	}
	// the days taken can be passed on (they are shared like days read)
	if hs, _ := here.Shared(g); len(hs) != 1 || hs[0].Days != 1<<12-1 {
		t.Fatalf("%+v", hs)
	}
	// a fetch is kept in the queue file
	cr.QueueFile = filepath.Join(t.TempDir(), "q.json")
	cr.mu.Lock()
	cr.jobs = append(cr.jobs, &Job{ID: 99, Kind: KindFetch, Group: g, Month: "2016-09", State: StatePaused})
	cr.saveQueue()
	cr.mu.Unlock()
	b, _ := os.ReadFile(cr.QueueFile)
	if !strings.Contains(string(b), `"fetch"`) {
		t.Fatalf("%s", b)
	}
}

// One day: only that day is taken.
func TestFetchJobDay(t *testing.T) {
	const g, m = "alt.binaries.test", "2016-08"
	here, there := NewStore(t.TempDir()), NewStore(t.TempDir())
	there.Put(Shard{Header: Header{Group: g, Month: m, HashBits: MaxHashBits, Source: CrawlSource, Days: 0b1110},
		Records: append(nameRecs("A.2", dayMinute(2, 60)), nameRecs("A.3", dayMinute(3, 60))...)})
	cr := NewCrawler(here, nntp.Config{}, "test", 4, nil)
	cr.Net = &storeNet{st: there}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runCrawler(t, ctx, cr)
	if _, err := cr.Add(JobSpec{Kind: KindFetch, Group: g, Span: "2016-08-03"}); err != nil {
		t.Fatal(err)
	}
	waitJobs(t, cr)
	if d := DaysRead(here, g, m); d != 1<<2 {
		t.Fatalf("%b", d)
	}
	if hits, _ := here.Lookup("A.2", g); len(hits) != 0 {
		t.Fatal("a day not asked for came")
	}
	// no network: refused
	cr2 := NewCrawler(here, nntp.Config{}, "test", 4, nil)
	if _, err := cr2.Add(JobSpec{Kind: KindFetch, Group: g, Span: m}); err == nil {
		t.Fatal("a fetch without a network was queued")
	}
	_ = time.Second
}

// The view shows the network's days, and a group only the others have.
func TestViewNetwork(t *testing.T) {
	st := NewStore(t.TempDir())
	v, err := BuildView(st, t.TempDir(), 4, time.Date(2017, 1, 5, 0, 0, 0, 0, time.UTC), nil)
	if err != nil {
		t.Fatal(err)
	}
	v.AddNetwork(map[TileKey]NetDays{{"alt.binaries.only.there", "2016-08"}: {Days: 0b11, Peers: 2}})
	if len(v.Groups) != 1 || v.Groups[0].Name != "alt.binaries.only.there" {
		t.Fatalf("%+v", v.Groups)
	}
	first, _ := MonthStart(FirstMonth)
	aug, _ := MonthStart("2016-08")
	if i := monthIndex(first, aug); v.Groups[0].Net[i] != 0b11 || v.Groups[0].NetPeers[i] != 2 {
		t.Fatalf("%v", v.Groups[0].Net[i])
	}
}

// Date points from the network fill only the slots empty here; a group with only date
// points there gets a row.
func TestNetDatesJob(t *testing.T) {
	dir := t.TempDir()
	here := NewStore(t.TempDir())
	dc := func(server string) search.DateCache { return index.NewDateCache(dir, server) }
	at := func(h int) time.Time { return time.Date(2016, 8, 1, h, 30, 0, 0, time.UTC) }
	dc("srv").Add("alt.binaries.test", []search.DatePoint{{Article: 100, Date: at(0)}}) // checked here
	net := &storeNet{st: NewStore(t.TempDir()), points: map[string][]search.DatePoint{
		"alt.binaries.test": {{Article: 999, Date: at(1)}, {Article: 400, Date: at(4)}, {Article: 700, Date: at(7)}}}}
	cr := NewCrawler(here, nntp.Config{}, "test", 4, dc)
	cr.Net = net
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runCrawler(t, ctx, cr)
	if _, err := cr.Add(JobSpec{Kind: KindNetDates, Group: "alt.binaries.other"}); err == nil {
		t.Fatal("a group without points there was queued")
	}
	if _, err := cr.Add(JobSpec{Kind: KindNetDates, Group: "alt.binaries.test", Server: "srv"}); err != nil {
		t.Fatal(err)
	}
	jobs := waitJobs(t, cr)
	if j := jobs[0]; j.State != StateDone || !strings.HasPrefix(j.Note, "2 new date points of 1 server") {
		t.Fatalf("%+v", j)
	}
	got := map[int]bool{}
	for _, p := range index.NewDateCache(dir, "srv").Points("alt.binaries.test") {
		got[p.Article] = true
	}
	if !got[100] || got[999] || !got[400] || !got[700] {
		t.Fatalf("%v (the point checked here must stay)", got)
	}
	v, _ := BuildView(here, t.TempDir(), 4, time.Date(2017, 1, 5, 0, 0, 0, 0, time.UTC), nil)
	v.AddNetworkAll(nil, map[string][]NetDates{"alt.binaries.dates.only": {{Server: "srv", Points: 50, Peers: 1}}},
		map[string]map[string]int{"srv": {"alt.binaries.dates.only": 3}})
	if len(v.Groups) != 1 || len(v.Groups[0].NetDates) != 1 || v.Groups[0].NetDates[0].Here != 3 {
		t.Fatalf("%+v", v.Groups)
	}
}

// The view shows the date points of the server the index works with, even when another
// server (e.g. points taken from the network) has more of them.
func TestViewPrefersOwnDates(t *testing.T) {
	cache := t.TempDir()
	at := func(d int) time.Time { return time.Date(2016, 8, d, 12, 0, 0, 0, time.UTC) }
	var few, many []search.DatePoint
	for d := 1; d <= 3; d++ {
		few = append(few, search.DatePoint{Article: d * 100, Date: at(d)})
	}
	for d := 1; d <= 20; d++ {
		many = append(many, search.DatePoint{Article: d * 1000, Date: at(d)})
	}
	index.NewDateCache(filepath.Join(cache, "dates"), "News.Own.Example").Add("alt.binaries.test", few)
	index.NewDateCache(filepath.Join(cache, "dates"), "news.other.example").Add("alt.binaries.test", many)
	now := time.Date(2017, 1, 5, 0, 0, 0, 0, time.UTC)
	v, _ := BuildView(NewStore(t.TempDir()), cache, 4, now, nil, "News.Own.Example")
	if g := v.Groups[0]; g.DatesFrom != "news.own.example" {
		t.Fatalf("%q", g.DatesFrom)
	}
	v, _ = BuildView(NewStore(t.TempDir()), cache, 4, now, nil, "news.none.example")
	if g := v.Groups[0]; g.DatesFrom != "news.other.example" {
		t.Fatalf("without points of its own: %q", g.DatesFrom)
	}
}

// Without points of its own server, the view takes those of a server with the same
// numbering before the one with the most.
func TestViewPrefersTwinDates(t *testing.T) {
	cache := t.TempDir()
	dates := filepath.Join(cache, "dates")
	at := func(d int) time.Time { return time.Date(2016, 8, d, 12, 0, 0, 0, time.UTC) }
	var few, many []search.DatePoint
	for d := 1; d <= 3; d++ {
		few = append(few, search.DatePoint{Article: d * 100, Date: at(d)})
	}
	for d := 1; d <= 20; d++ {
		many = append(many, search.DatePoint{Article: d * 1000, Date: at(d)})
	}
	index.NewDateCache(dates, "news-eu.example").Add("alt.binaries.test", few)
	index.NewDateCache(dates, "news.other.example").Add("alt.binaries.test", many)
	index.AddSame(dates, "news-us.example", "news-eu.example", "test")
	v, _ := BuildView(NewStore(t.TempDir()), cache, 4, time.Date(2017, 1, 5, 0, 0, 0, 0, time.UTC), nil, "news-us.example")
	if g := v.Groups[0]; g.DatesFrom != "news-eu.example" {
		t.Fatalf("%q", g.DatesFrom)
	}
}

// Without a server named, date points come only of the servers configured here (other
// servers number their articles differently); a fetch takes them along (TakeDates).
func TestNetDatesOnlyMine(t *testing.T) {
	const g, m = "alt.binaries.test", "2016-08"
	dir := t.TempDir()
	dc := func(server string) search.DateCache { return index.NewDateCache(dir, server) }
	at := func(h int) time.Time { return time.Date(2016, 8, 1, h, 30, 0, 0, time.UTC) }
	there := NewStore(t.TempDir())
	if _, err := there.Put(Shard{Header: Header{Group: g, Month: m, HashBits: MaxHashBits, Source: CrawlSource, Days: 0b110},
		Records: nameRecs("There.Day.2", dayMinute(2, 600))}); err != nil {
		t.Fatal(err)
	}
	net := &storeNet{st: there, also: "far.example", points: map[string][]search.DatePoint{
		g: {{Article: 100, Date: at(1)}, {Article: 400, Date: at(4)}, {Article: 700, Date: at(7)}}}}
	cr := NewCrawler(NewStore(t.TempDir()), nntp.Config{}, "test", 4, dc)
	cr.Net = net
	mine := map[string]bool{"srv": true}
	cr.MyServers = func() map[string]bool { return mine }
	cr.TakeDates = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runCrawler(t, ctx, cr)
	// a fetch of days takes the points of the own server along, not those of the other
	if _, err := cr.Add(JobSpec{Kind: KindFetch, Group: g, Span: m}); err != nil {
		t.Fatal(err)
	}
	jobs := waitJobs(t, cr)
	if j := jobs[0]; j.State != StateDone || !strings.Contains(j.Note, "; 3 date points of 1 server(s) taken too") {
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
	if _, err := cr.Add(JobSpec{Kind: KindNetDates, Group: g}); err == nil || !strings.Contains(err.Error(), "not configured here") {
		t.Fatalf("%v", err)
	}
	if _, err := cr.Add(JobSpec{Kind: KindNetDates, Group: g, Server: "far.example"}); err != nil {
		t.Fatal(err)
	}
	jobs = waitJobs(t, cr)
	if j := jobs[len(jobs)-1]; j.State != StateDone || !strings.HasPrefix(j.Note, "3 new date points of 1 server") {
		t.Fatalf("%+v", j)
	}
	if cr.MyServer("srv") {
		t.Fatal("srv still counted as configured here")
	}
}

// Without TakeDates a fetch takes only the days.
func TestFetchWithoutDates(t *testing.T) {
	const g, m = "alt.binaries.test", "2016-08"
	dir := t.TempDir()
	dc := func(server string) search.DateCache { return index.NewDateCache(dir, server) }
	there := NewStore(t.TempDir())
	if _, err := there.Put(Shard{Header: Header{Group: g, Month: m, HashBits: MaxHashBits, Source: CrawlSource, Days: 0b10},
		Records: nameRecs("There.Day.2", dayMinute(2, 600))}); err != nil {
		t.Fatal(err)
	}
	net := &storeNet{st: there, points: map[string][]search.DatePoint{g: {{Article: 100, Date: time.Date(2016, 8, 1, 1, 0, 0, 0, time.UTC)}}}}
	cr := NewCrawler(NewStore(t.TempDir()), nntp.Config{}, "test", 4, dc)
	cr.Net = net
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runCrawler(t, ctx, cr)
	cr.Add(JobSpec{Kind: KindFetch, Group: g, Span: m})
	if j := waitJobs(t, cr)[0]; j.State != StateDone || strings.Contains(j.Note, "date points") {
		t.Fatalf("%+v", j)
	}
	if n := len(dc("srv").Points(g)); n != 0 {
		t.Fatalf("%d points taken", n)
	}
}
