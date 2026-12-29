package p2p

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/search"
	"github.com/baunauhau/nzblnk-turbo/internal/tiles"
)

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("waited in vain: " + what)
}

// Two indexes: the server listens, home dials out; each learns what the other has, and
// each takes the other's days through the one connection (the server asks back).
func TestNodesBothWays(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srvStore, homeStore := tiles.NewStore(t.TempDir()), peerA(t) // home read 3 and 4 August
	if _, err := srvStore.Put(tiles.Shard{Header: tiles.Header{Group: group, Month: month, HashBits: tiles.MaxHashBits,
		Source: tiles.CrawlSource, Days: 1 << 9}, Records: names("Server.Read.2016", day(10, 30))}); err != nil {
		t.Fatal(err)
	}
	srv := &Node{Store: srvStore, Name: "server", Key: "0123456789abcdef", Listen: "127.0.0.1:0", HaveEvery: 100 * time.Millisecond}
	go srv.Run(ctx)
	waitFor(t, "listening", func() bool { return srv.Addr() != "" })
	home := &Node{Store: homeStore, Name: "home", Key: "0123456789abcdef", Dial: []string{srv.Addr()}, HaveEvery: 100 * time.Millisecond, Redial: 100 * time.Millisecond}
	go home.Run(ctx)
	k := TileKey{Group: group, Month: month}
	waitFor(t, "both know", func() bool { return srv.Have()[k].Days == 1<<2|1<<3 && home.Have()[k].Days == 1<<9 })
	// the traffic is counted both ways, on both sides: what one sent, the other received
	waitFor(t, "traffic counted", func() bool {
		si, so := srv.Traffic()
		hi, ho := home.Traffic()
		return si > 0 && so > 0 && hi > 0 && ho > 0
	})
	if ps := srv.Peers(); len(ps) != 1 || ps[0].Name != "home" || ps[0].Out || !ps[0].Up {
		t.Fatalf("%+v", ps)
	}
	// the server takes the 4th from home (home has no open port: through its connection)
	got, recs, from, err := srv.Fetch(ctx, group, month, 1<<3)
	if err != nil || got != 1<<3 || from != "home" || len(recs) == 0 {
		t.Fatalf("%b %d %q %v", got, len(recs), from, err)
	}
	if _, err := srvStore.PutPeer(group, month, got, recs); err != nil {
		t.Fatal(err)
	}
	if hits, _ := srvStore.Lookup("Garden.Photos.2016", group); len(hits) == 0 {
		t.Fatal("the name of the 4th is not on the server")
	}
	// days nobody has
	if got, _, _, err := srv.Fetch(ctx, group, month, 1<<20); got != 0 || err == nil {
		t.Fatalf("%b %v", got, err)
	}
	// a wrong key: refused, and said so
	bad := &Node{Store: tiles.NewStore(t.TempDir()), Name: "x", Key: "another-key-0000", Dial: []string{srv.Addr()}, Redial: time.Hour}
	go bad.Run(ctx)
	waitFor(t, "refusal", func() bool {
		ps := bad.Peers()
		return len(ps) == 1 && strings.Contains(ps[0].Err, "key")
	})
	if len(srv.Peers()) != 1 {
		t.Fatalf("%+v", srv.Peers())
	}
}

// Fetch asks for fewer days when an answer would be too large.
func TestGetDaysSplits(t *testing.T) {
	a := peerA(t)
	near, _ := connect(t, a)
	got, recs, err := getDays(context.Background(), near, group, month, 1<<2|1<<3, 1)
	if err != nil || got != 1<<2|1<<3 || len(recs) == 0 {
		t.Fatalf("%b %d %v", got, len(recs), err)
	}
}

// Date points go both ways too, only from a side that gives them.
func TestNodesDates(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srvDates := t.TempDir()
	at := time.Date(2016, 8, 1, 10, 0, 0, 0, time.UTC)
	index.NewDateCache(srvDates, "news.example.com").Add(group, []search.DatePoint{{Article: 5000, Date: at}, {Article: 9000, Date: at.Add(6 * time.Hour)}})
	srv := &Node{Store: tiles.NewStore(t.TempDir()), Dates: srvDates, Name: "server", Key: "0123456789abcdef", Listen: "127.0.0.1:0", HaveEvery: 100 * time.Millisecond}
	go srv.Run(ctx)
	waitFor(t, "listening", func() bool { return srv.Addr() != "" })
	home := &Node{Store: tiles.NewStore(t.TempDir()), Name: "home", Key: "0123456789abcdef", Dial: []string{srv.Addr()}, HaveEvery: 100 * time.Millisecond}
	go home.Run(ctx)
	waitFor(t, "dates known", func() bool { return len(home.DatesHave()[group]) == 1 })
	if d := home.DatesHave()[group][0]; d.Server != "news.example.com" || d.Points != 2 {
		t.Fatalf("%+v", d)
	}
	pts, from, err := home.FetchDates(ctx, "news.example.com", group)
	if err != nil || len(pts) != 2 || from != "server" || !pts[0].Date.Equal(at) {
		t.Fatalf("%+v %q %v", pts, from, err)
	}
	// home gives none (no date folder): the server sees none
	time.Sleep(300 * time.Millisecond)
	if len(srv.DatesHave()) != 0 {
		t.Fatalf("%+v", srv.DatesHave())
	}
}

// TestNodesQueue: what one node has queued shows on the other within its QueueEvery, and
// goes away when the queue empties.
func TestNodesQueue(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	queued := []tiles.Have{{Group: group, Month: month, Days: 1 << 5}}
	srv := &Node{Store: tiles.NewStore(t.TempDir()), Name: "server", Key: "0123456789abcdef", Listen: "127.0.0.1:0",
		HaveEvery: time.Hour, QueueEvery: 50 * time.Millisecond, Queue: func() []tiles.Have { mu.Lock(); defer mu.Unlock(); return queued }}
	go srv.Run(ctx)
	waitFor(t, "listening", func() bool { return srv.Addr() != "" })
	home := &Node{Store: tiles.NewStore(t.TempDir()), Name: "home", Key: "0123456789abcdef", Dial: []string{srv.Addr()},
		HaveEvery: time.Hour, QueueEvery: 50 * time.Millisecond, Redial: 100 * time.Millisecond}
	go home.Run(ctx)
	k := TileKey{Group: group, Month: month}
	waitFor(t, "home sees the queue", func() bool { return home.Queued()[k] == 1<<5 })
	if len(srv.Queued()) != 0 {
		t.Fatalf("home has nothing queued: %+v", srv.Queued())
	}
	mu.Lock()
	queued = nil
	mu.Unlock()
	waitFor(t, "the queue emptied", func() bool { return len(home.Queued()) == 0 })
}
