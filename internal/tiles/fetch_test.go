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
)

// storeNet is a network of one other index (a store here), with its questions counted.
type storeNet struct {
	st   *Store
	asks int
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
	go cr.Run(ctx)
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
	go cr.Run(ctx)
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
