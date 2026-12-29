package tiles

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/testkit"
)

func waitState(t *testing.T, cr *Crawler, id int, state string) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		for _, j := range cr.Jobs() {
			if j.ID == id && j.State == state {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("job %d not %s: %+v", id, state, cr.Jobs())
}

// TestHoldRelease: Hold pauses the running job and starts no other, also after a restart;
// Release runs them again. The counters move while a job reads.
func TestHoldRelease(t *testing.T) {
	var slow atomic.Bool
	slow.Store(true)
	cr, st, _ := crawlServer2(t, testkit.Faults{DelayFor: func(_, cmd string, first, last int) time.Duration {
		if slow.Load() && cmd == "XOVER" {
			return 100 * time.Millisecond
		}
		return 0
	}})
	queue := filepath.Join(t.TempDir(), "index-queue.json")
	cr.QueueFile = queue
	a, err := cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-08-03"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-08-04"})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { cr.Run(ctx); close(done) }()
	waitState(t, cr, a[0].ID, StateRunning)
	cr.Hold()
	waitState(t, cr, a[0].ID, StatePaused)
	time.Sleep(200 * time.Millisecond)
	for _, j := range cr.Jobs() {
		if j.State == StateRunning {
			t.Fatalf("a job runs while held: %+v", j)
		}
	}
	if s := cr.Stats(); !s.Held || s.Cores < 1 || s.Allowed < 1 {
		t.Fatalf("stats %+v", s)
	}
	cancel()
	<-done

	// a restart: still held, the job paused by Hold is held too
	n := NewCrawler(st, cr.NNTP, cr.Host, cr.MaxConns, cr.Dates)
	n.Now, n.QueueFile = cr.Now, queue
	if got := n.LoadQueue(); got != 2 || !n.Held() {
		t.Fatalf("%d jobs loaded, held %v", got, n.Held())
	}
	slow.Store(false)
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	go n.Run(ctx)
	time.Sleep(200 * time.Millisecond)
	for _, j := range n.Jobs() {
		if j.State == StateRunning || j.State == StateDone {
			t.Fatalf("a job ran while held after the restart: %+v", j)
		}
	}
	n.Release()
	if _, err := os.Stat(queue + ".hold"); !os.IsNotExist(err) {
		t.Fatal("the hold mark stays after Release")
	}
	for _, j := range waitJobs(t, n) {
		if j.State != StateDone {
			t.Fatalf("after Release: %+v", j)
		}
	}
	if s := n.Stats(); s.Bytes == 0 || s.Held { // (the lines may all have been read before the hold)
		t.Fatalf("stats after the reads %+v", s)
	}
	_ = b
}

// TestQueueOrder: MoveUp swaps with the waiting job ahead; ClearFinished and
// CancelWaiting.
func TestQueueOrder(t *testing.T) {
	cr, _ := crawlServer(t)
	var ids []int
	for _, d := range []string{"2016-08-03", "2016-08-04", "2016-08-05"} {
		js, err := cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: d})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, js[0].ID)
	}
	cr.Pause(ids[1])
	cr.MoveUp(ids[2])
	cr.MoveUp(ids[0]) // the first: stays
	order := func() (o []int) {
		for _, j := range cr.Jobs() {
			o = append(o, j.ID)
		}
		return
	}
	if o := order(); o[0] != ids[0] || o[1] != ids[2] || o[2] != ids[1] {
		t.Fatalf("order %v, want %v %v %v", o, ids[0], ids[2], ids[1])
	}
	cr.Cancel(ids[0])
	cr.ClearFinished()
	if o := order(); len(o) != 2 {
		t.Fatalf("after clearing: %v", o)
	}
	cr.CancelWaiting()
	for _, j := range cr.Jobs() {
		if j.State != StateCancelled {
			t.Fatalf("%+v", j)
		}
	}
}

// TestLargestGroups: the server's groups by size, kept for a day.
func TestLargestGroups(t *testing.T) {
	cr, _ := crawlServer(t)
	dir := t.TempDir()
	l := cr.LargestGroups(context.Background(), dir, 50)
	if l.Error != "" || len(l.Groups) != 1 || l.Groups[0].Name != "alt.binaries.test" || l.Groups[0].Articles != 100_000 {
		t.Fatalf("%+v", l)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "groups-*.json"))
	if len(files) != 1 {
		t.Fatalf("kept: %v", files)
	}
	cr.NNTP.Addr = "127.0.0.1:1" // the kept list, without asking
	for _, b := range cr.backends() {
		b.NNTP.Addr = "127.0.0.1:1"
	}
	if l := cr.LargestGroups(context.Background(), dir, 50); l.Error != "" || len(l.Groups) != 1 {
		t.Fatalf("from the file: %+v", l)
	}
}

// TestOverlap: when the parts of a read are all handed out, the next read starts while
// its last requests run; both end done.
func TestOverlap(t *testing.T) {
	cr, _, _ := crawlServer2(t, testkit.Faults{DelayFor: func(_, cmd string, first, last int) time.Duration {
		if cmd == "XOVER" {
			return 300 * time.Millisecond
		}
		return 0
	}})
	for _, d := range []string{"2016-08-03", "2016-08-04"} {
		if _, err := cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: d}); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runCrawler(t, ctx, cr)
	most := 0
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		running, over := 0, 0
		for _, j := range cr.Jobs() {
			switch j.State {
			case StateRunning:
				running++
			case StateDone, StateFailed, StateCancelled:
				over++
			}
		}
		most = max(most, running)
		if over == 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	for _, j := range cr.Jobs() {
		if j.State != StateDone {
			t.Fatalf("%+v", j)
		}
	}
	if most < 2 {
		t.Fatal("the second read did not start before the first ended")
	}
	if s := cr.Stats(); s.Lines == 0 || s.Bytes == 0 {
		t.Fatalf("stats after the reads %+v", s)
	}
}

// TestEmptyDays: days read where the server had nothing stay told apart from days with
// names, also after Compact.
func TestEmptyDays(t *testing.T) {
	st := NewStore(t.TempDir())
	g := "alt.binaries.test"
	st.Put(Shard{Header: Header{Group: g, Month: "2016-08", HashBits: MaxHashBits, Days: 1<<0 | 1<<1, Source: CrawlSource}})
	st.Put(Shard{Header: Header{Group: g, Month: "2016-08", HashBits: MaxHashBits, Days: 1 << 2, Articles: 500, Source: CrawlSource},
		Records: []Record{{Hash: 1, Minute: 2*1440 + 5}}})
	st.Put(Shard{Header: Header{Group: g, Month: "2016-08", HashBits: MaxHashBits, Days: 1 << 3, Articles: 400, Source: CrawlSource},
		Records: []Record{{Hash: 2, Minute: 3*1440 + 5}}})
	if err := st.Compact(g, "2016-08"); err != nil {
		t.Fatal(err)
	}
	ts, err := st.Tiles()
	if err != nil || len(ts) != 1 {
		t.Fatal(ts, err)
	}
	if ts[0].Days != 0b1111 || ts[0].EmptyDays != 0b11 || ts[0].Shards != 2 {
		t.Fatalf("%+v", ts[0])
	}
	// days copied from another index without a name kept are copied days, not empty ones
	st.Put(Shard{Header: Header{Group: g, Month: "2016-09", HashBits: MaxHashBits, Days: 0b11110000, Source: PeerSource}})
	st.Put(Shard{Header: Header{Group: g, Month: "2016-09", HashBits: MaxHashBits, Days: 0b1111, Source: PeerSource},
		Records: []Record{{Hash: 3, Minute: 5}}})
	ts, _ = st.Tiles()
	for _, ti := range ts {
		if ti.Month == "2016-09" && (ti.Days != 0b11111111 || ti.EmptyDays != 0 || ti.PeerDays != 0b11111111) {
			t.Fatalf("%+v", ti)
		}
	}
}

// TestLargestGroupsPool: with the jobs running, the groups are asked on a connection of
// their pool (one of its own could be refused when the jobs use all).
func TestLargestGroupsPool(t *testing.T) {
	cr, _ := crawlServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runCrawler(t, ctx, cr)
	deadline := time.Now().Add(10 * time.Second)
	for {
		cr.mu.Lock()
		n := len(cr.pools)
		cr.mu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if l := cr.LargestGroups(ctx, t.TempDir(), 50); l.Error != "" || len(l.Groups) != 1 {
		t.Fatalf("%+v", l)
	}
	dials := 0
	cr.mu.Lock()
	for p := range cr.pools {
		dials += p.Stats().Dials
	}
	cr.mu.Unlock()
	if dials != 1 {
		t.Fatalf("%d dials through the pools, want 1", dials)
	}
}

// TestIndexChunk: a read asks the server for at most Chunk articles a request (the
// server's index_chunk), and for 20,000 when none is set.
func TestIndexChunk(t *testing.T) {
	for _, chunk := range []int{0, 300} {
		var mu sync.Mutex
		most, n := 0, 0
		cr, _, _ := crawlServer2(t, testkit.Faults{DelayFor: func(_, cmd string, first, last int) time.Duration {
			if cmd == "XOVER" {
				mu.Lock()
				most, n = max(most, last-first+1), n+1
				mu.Unlock()
			}
			return 0
		}})
		cr.Chunk = chunk
		if _, err := cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-08-03"}); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		runCrawler(t, ctx, cr)
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) && cr.Jobs()[0].State != StateDone && cr.Jobs()[0].State != StateFailed {
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
		if j := cr.Jobs()[0]; j.State != StateDone {
			t.Fatalf("chunk %d: %+v", chunk, j)
		}
		mu.Lock()
		t.Logf("chunk %d: %d requests, the largest %d articles", chunk, n, most)
		switch {
		case chunk == 0 && (most <= 300 || most > DefaultChunk):
			t.Errorf("default: the largest request %d", most)
		case chunk > 0 && (most != chunk || n < 3):
			t.Errorf("chunk %d: the largest request %d, %d requests", chunk, most, n)
		}
		mu.Unlock()
	}
}

// TestQueuedReads: what this index will read: reads waiting (not run yet here), a day or
// a whole month (others are told, nzblnk-indexer).
func TestQueuedReads(t *testing.T) {
	cr, _, _ := crawlServer2(t, testkit.Faults{})
	if _, err := cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-08-03"}); err != nil {
		t.Fatal(err)
	}
	if _, err := cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Span: "2016-07"}); err != nil {
		t.Fatal(err)
	}
	q := cr.QueuedReads()
	if len(q) != 2 || q[0].Month != "2016-07" || q[0].Days != AllDays("2016-07") || q[1].Month != "2016-08" || q[1].Days != 1<<2 {
		t.Fatalf("%+v", q)
	}
}

// TestHoldLanes: the news servers and an extra's jobs pause apart, also after a restart;
// the hold file of an older version holds both.
func TestHoldLanes(t *testing.T) {
	queue := filepath.Join(t.TempDir(), "index-queue.json")
	mk := func() *Crawler {
		c := NewCrawler(nil, nntp.Config{}, "", 1, nil)
		c.QueueFile = queue
		return c
	}
	cr := mk()
	cr.Extras = []Extra{pageExtra{}}
	cr.jobs = []*Job{{ID: 1, Kind: "test", State: StateQueued}}
	cr.HoldLane("test")
	if !cr.LaneHeld("test") || cr.Held() || cr.nextExtra(pageExtra{}) != nil {
		t.Fatalf("test lane: held %v, news held %v", cr.LaneHeld("test"), cr.Held())
	}
	if s := cr.Stats(); len(s.Lanes) != 2 || len(s.HeldLanes) != 1 || s.HeldLanes[0] != "test" || s.Held {
		t.Fatalf("stats %+v", s)
	}
	cr.HoldLane(LaneNews)
	cr.ReleaseLane("test")
	if !cr.Held() || cr.LaneHeld("test") {
		t.Fatal("releasing the extra's lane released the news servers, or not itself")
	}
	if j := cr.nextExtra(pageExtra{}); j == nil || j.ID != 1 {
		t.Fatal("the extra's job does not start after its lane is released")
	}
	if b, _ := os.ReadFile(queue + ".hold"); string(b) != "news\n" {
		t.Fatalf("hold file %q", b)
	}

	// a restart: the news servers still held, the extra not
	n := mk()
	n.LoadQueue()
	n.Extras = []Extra{pageExtra{}}
	if !n.Held() || n.LaneHeld("test") {
		t.Fatalf("after a restart: news %v, test %v", n.Held(), n.LaneHeld("test"))
	}

	// the file of an older version: everything held until released
	os.WriteFile(queue+".hold", []byte("held\n"), 0o644)
	o := mk()
	o.LoadQueue()
	o.Extras = []Extra{pageExtra{}}
	o.jobs = []*Job{{ID: 2, Kind: "test", State: StateQueued}}
	if !o.Held() || !o.LaneHeld("test") || o.nextExtra(pageExtra{}) != nil {
		t.Fatal("an old hold file does not hold every lane")
	}
	o.Release()
	if o.Held() || o.LaneHeld("test") || o.nextExtra(pageExtra{}) == nil {
		t.Fatal("Release leaves a lane held")
	}
	if _, err := os.Stat(queue + ".hold"); !os.IsNotExist(err) {
		t.Fatal("the hold file stays after Release")
	}
}
