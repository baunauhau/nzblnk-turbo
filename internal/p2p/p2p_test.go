package p2p

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Tensai75/nzbparser"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/tiles"
)

const (
	group = "alt.binaries.test"
	month = "2016-08"
)

func day(d, minute int) uint16 { return uint16((d-1)*24*60 + minute) }

// names makes the records of a header at a minute.
func names(header string, minute uint16) []tiles.Record {
	var out []tiles.Record
	for _, h := range index.NameHashes(header) {
		out = append(out, tiles.Record{Hash: h, Minute: minute})
	}
	return out
}

// peerA has read 3 and 4 August; a search here found one post exactly and saw a window.
func peerA(t *testing.T) *tiles.Store {
	st := tiles.NewStore(t.TempDir())
	recs := append(names("Garden.Photos.2016", day(4, 600)), names("Lake.Pictures.2016", day(3, 100))...)
	for i := 0; i < 500; i++ { // other names of those days
		recs = append(recs, names(fmt.Sprintf("Other.Post.%d", i), day(3+i%2, i))...)
	}
	put := func(h tiles.Header, recs []tiles.Record) {
		t.Helper()
		h.Group, h.Month, h.HashBits = group, month, tiles.MaxHashBits
		if _, err := st.Put(tiles.Shard{Header: h, Records: recs}); err != nil {
			t.Fatal(err)
		}
	}
	put(tiles.Header{Source: tiles.CrawlSource, Days: 1<<2 | 1<<3}, recs)
	put(tiles.Header{Source: tiles.SearchSource, SlackHours: 2}, names("Window.Name.2016", day(10, 0)))
	at := time.Date(2016, 8, 12, 9, 30, 0, 0, time.UTC)
	st.Found("Secret.Download.2016", &nzbparser.Nzb{Files: nzbparser.NzbFiles{{Date: int(at.Unix()), Groups: []string{group}}}})
	return st
}

// connect opens both ends of a pipe: the far one answers from st; the near one (which
// answers from mine, may be nil) is returned, with every line it wrote.
func connect(t *testing.T, st *tiles.Store) (*Peer, *[]string) {
	return connectBoth(t, st, nil)
}

func connectBoth(t *testing.T, st, mine *tiles.Store) (*Peer, *[]string) {
	t.Helper()
	a, b := net.Pipe()
	var lines []string
	rec := &recorder{Conn: b, lines: &lines}
	var far *Peer
	var ferr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); far, ferr = Open(context.Background(), a, st, "test-peer", "k") }()
	near, err := Open(context.Background(), rec, mine, "near", "k")
	wg.Wait()
	if err != nil || ferr != nil {
		t.Fatal(err, ferr)
	}
	t.Cleanup(func() { near.Close(); far.Close() })
	return near, &lines
}

type recorder struct {
	net.Conn
	mu    sync.Mutex
	lines *[]string
}

func (r *recorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	*r.lines = append(*r.lines, strings.TrimSpace(string(p)))
	r.mu.Unlock()
	return r.Conn.Write(p)
}

// raw is the other end of a pipe spoken by hand: it answers hello, and sends what the
// test gives; answers to its lines come back from next.
type raw struct {
	t *testing.T
	c net.Conn
	r *bufio.Reader
}

func openRaw(t *testing.T, st *tiles.Store) (*raw, *Peer, chan error) {
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	res := make(chan error, 1)
	var p *Peer
	go func() {
		var err error
		p, err = Open(context.Background(), a, st, "x", "k")
		res <- err
	}()
	r := &raw{t: t, c: b, r: bufio.NewReader(b)}
	fmt.Fprintln(b, `{"id":1,"op":"hello","version":1,"name":"raw","key":"k"}`)
	for got := 0; got < 2; {
		l := r.line()
		var x line
		json.Unmarshal([]byte(l), &x)
		if x.Op == "hello" {
			fmt.Fprintf(b, `{"re":%d,"version":1,"name":"raw"}`+"\n", x.ID)
		} else if x.Re != 1 || x.Error != "" {
			t.Fatalf("hello: %s", l)
		}
		got++
	}
	if err := <-res; err != nil {
		t.Fatal(err)
	}
	return r, p, res
}

func (r *raw) line() string {
	l, err := r.r.ReadString('\n')
	if err != nil {
		r.t.Fatal(err)
	}
	return l
}

func TestHelloHave(t *testing.T) {
	c, _ := connect(t, peerA(t))
	if c.Name != "test-peer" || c.Version != Version {
		t.Fatalf("%q %d", c.Name, c.Version)
	}
	// only the days the index read: not the search's window, not the post found
	have, err := c.Have()
	if err != nil || len(have) != 1 || have[0] != (tiles.Have{Group: group, Month: month, Days: 1<<2 | 1<<3}) {
		t.Fatalf("%+v %v", have, err)
	}
	if have, err := c.Have("alt.binaries.other"); err != nil || len(have) != 0 {
		t.Fatalf("%+v %v", have, err)
	}
}

func TestFetch(t *testing.T) {
	a := peerA(t)
	b := tiles.NewStore(t.TempDir())
	// b read 3 August itself: only the 4th comes over
	if _, err := b.Put(tiles.Shard{Header: tiles.Header{Group: group, Month: month, HashBits: tiles.MaxHashBits,
		Source: tiles.CrawlSource, Days: 1 << 2}, Records: names("Lake.Pictures.2016", day(3, 100))}); err != nil {
		t.Fatal(err)
	}
	c, lines := connect(t, a)
	rep, err := Fetch(c, b)
	if err != nil || rep.Tiles != 1 || rep.Days != 1 || rep.Names == 0 {
		t.Fatalf("%+v %v", rep, err)
	}
	if !strings.Contains(strings.Join(*lines, "\n"), fmt.Sprintf(`"days":%d`, 1<<3)) {
		t.Fatalf("asked for more than the 4th: %q", *lines)
	}
	have, _ := b.Shared()
	if len(have) != 1 || have[0].Days != 1<<2|1<<3 {
		t.Fatalf("%+v", have)
	}
	hits, _ := b.Lookup("Garden.Photos.2016", group)
	if len(hits) == 0 || !hits[0].Time.Equal(time.Date(2016, 8, 4, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("%+v", hits)
	}
	for _, h := range []string{"Secret.Download.2016", "Window.Name.2016"} {
		if hits, _ := b.Lookup(h); len(hits) != 0 {
			t.Fatalf("%s came over: %+v", h, hits)
		}
	}
	// again: nothing new; and what b got from a, b can pass on
	if rep, err := Fetch(c, b); err != nil || rep.Tiles != 0 {
		t.Fatalf("%+v %v", rep, err)
	}
	c2, _ := connect(t, b)
	if have, err := c2.Have(); err != nil || len(have) != 1 || have[0].Days != 1<<2|1<<3 {
		t.Fatalf("%+v %v", have, err)
	}
}

// Several questions for names at once over one connection: each gets its own answer (the
// other side answers up to maxServe of them at the same time).
func TestFetchAtOnce(t *testing.T) {
	c, _ := connect(t, peerA(t))
	var wg sync.WaitGroup
	errs := make(chan error, 3*maxServe)
	for i := 0; i < 3*maxServe; i++ {
		wg.Add(1)
		go func(day uint64) {
			defer wg.Done()
			got, recs, err := c.GetContext(context.Background(), group, month, day)
			if err == nil && (got != day || len(recs) == 0) {
				err = fmt.Errorf("day %b: got %b, %d names", day, got, len(recs))
			}
			errs <- err
		}(uint64(1) << (2 + i%2))
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestSearch(t *testing.T) {
	c, lines := connect(t, peerA(t))
	// no date needed: every month is searched
	hits, err := Search(c, "Garden.Photos.2016", []string{"Alt.Binaries.Test"})
	if err != nil || len(hits) == 0 || !hits[0].Time.Equal(time.Date(2016, 8, 4, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("%+v %v", hits, err)
	}
	if c := tiles.Candidates(hits); len(c) != 1 || c[0].Groups[0] != group {
		t.Fatalf("%+v", c)
	}
	// a search's window is found (with its slack), the exact time of a post found is not
	if hits, _ := Search(c, "Window.Name.2016", []string{group}); len(hits) == 0 || hits[0].SlackHours != 2 {
		t.Fatalf("%+v", hits)
	}
	if hits, _ := Search(c, "Secret.Download.2016", []string{group}); len(hits) != 0 {
		t.Fatalf("%+v", hits)
	}
	// the requests carry 16-bit prefixes only, never the header or a whole hash
	for _, l := range *lines {
		var q request
		json.Unmarshal([]byte(l), &q)
		if q.Op == "find" && (strings.Contains(strings.ToLower(l), "garden") || strings.Contains(l, "hash")) {
			t.Fatalf("too much in the request: %s", l)
		}
	}
}

// Bad requests get an error answer; the connection stays usable; a line too long ends it.
func TestBadRequests(t *testing.T) {
	r, p, _ := openRaw(t, peerA(t))
	for i, l := range []string{`{"op":"steal"}`, `{"op":"get","group":"../etc","month":"2016-08","days":1}`,
		`{"op":"get","group":"alt.binaries.test","month":"2016-13","days":1}`, `{"op":"find","prefix":1}`,
		`{"op":"have","groups":["UPPER CASE"]}`, `{"op":"have"}`} {
		fmt.Fprintf(r.c, `{"id":%d,%s`+"\n", 10+i, l[1:])
		got := r.line()
		var ans answer
		json.Unmarshal([]byte(got), &ans)
		if ans.Re != 10+i || (ans.Error == "") != (l == `{"op":"have"}`) {
			t.Fatalf("%s -> %s", l, got)
		}
	}
	go r.c.Write(append(bytes.Repeat([]byte("x"), maxAnswer+10), '\n'))
	select {
	case <-p.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("a line too long was read")
	}
}

// A wrong key ends the connection on both sides, before anything is answered.
func TestWrongKey(t *testing.T) {
	a, b := net.Pipe()
	res := make(chan error, 1)
	go func() { _, err := Open(context.Background(), a, peerA(t), "x", "right"); res <- err }()
	_, err := Open(context.Background(), b, nil, "y", "wrong")
	if !errors.Is(err, ErrKey) {
		t.Fatalf("%v", err)
	}
	if err := <-res; err == nil {
		t.Fatal("the side with the right key took the other")
	}
}

// Both sides ask over one connection: the one that dialed answers too.
func TestBothWays(t *testing.T) {
	near, _ := connectBoth(t, tiles.NewStore(t.TempDir()), peerA(t))
	_ = near
	// the far side (dialed to) asks the near one (which dialed out) what it has
	a, b := net.Pipe()
	var far *Peer
	done := make(chan struct{})
	go func() {
		far, _ = Open(context.Background(), a, tiles.NewStore(t.TempDir()), "server", "k")
		close(done)
	}()
	dialer, err := Open(context.Background(), b, peerA(t), "behind-a-router", "k")
	<-done
	if err != nil || far == nil {
		t.Fatal(err)
	}
	defer dialer.Close()
	have, err := far.Have()
	if err != nil || len(have) != 1 || far.Name != "behind-a-router" {
		t.Fatalf("%+v %v %q", have, err, far.Name)
	}
	// many questions at once, both ways
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(2)
		go func() { defer wg.Done(); far.Get(group, month, 1<<3) }()
		go func() { defer wg.Done(); dialer.Have() }()
	}
	wg.Wait()
	if _, recs, err := far.Get(group, month, 1<<3); err != nil || len(recs) == 0 {
		t.Fatalf("%d %v", len(recs), err)
	}
}

// A client takes from an answer only what can be right.
func TestClientChecksAnswers(t *testing.T) {
	r, p, _ := openRaw(t, nil)
	go func() {
		var q line
		json.Unmarshal([]byte(r.line()), &q)
		b, _ := json.Marshal(answer{Re: q.ID, Hits: []tiles.PrefixHit{
			{Group: group, Month: month, Hash: 7 << 48, HashBits: 64, Minute: 10},    // right
			{Group: "alt.binaries.other", Month: month, Hash: 7 << 48, HashBits: 64}, // not asked for
			{Group: group, Month: month, Hash: 8 << 48, HashBits: 64},                // other prefix
			{Group: group, Month: month, Hash: 7 << 48, HashBits: 64, Minute: 60000}, // after the month
			{Group: group, Month: "2016-8", Hash: 7 << 48, HashBits: 64},             // bad month
			{Group: group, Month: month, Hash: 7 << 48, HashBits: 99},                // bad bits
		}})
		r.c.Write(append(b, '\n'))
	}()
	hits, err := p.Find([]string{group}, 7)
	if err != nil || len(hits) != 1 || hits[0].Minute != 10 {
		t.Fatalf("%+v %v", hits, err)
	}
}

// TestBusyDayInParts: a single day whose names do not fit one answer comes in parts by
// hash, all of its names, and counts as had only then.
func TestBusyDayInParts(t *testing.T) {
	a := tiles.NewStore(t.TempDir())
	var recs []tiles.Record
	for i := 0; i < 3000; i++ { // different names (letters: digits would be cut off)
		w := ""
		for n := i + 1; n > 0; n /= 26 {
			w += string(rune('a' + n%26))
		}
		recs = append(recs, names("Busy."+w+".Post", day(4, i%1440))...)
	}
	if _, err := a.Put(tiles.Shard{Header: tiles.Header{Group: group, Month: month, HashBits: tiles.MaxHashBits,
		Source: tiles.CrawlSource, Days: 1 << 3}, Records: recs}); err != nil {
		t.Fatal(err)
	}
	_, want, err := a.DayRecords(group, month, 1<<3)
	if err != nil || len(want) < 3000 {
		t.Fatalf("%d %v", len(want), err)
	}
	old := maxAnswer
	t.Cleanup(func() { maxAnswer = old })
	maxAnswer = len(want) * recordLen * 4 / 3 / 3 // a third of the day fits
	c, lines := connect(t, a)
	got, recs, err := getDays(context.Background(), c, group, month, 1<<3, 8)
	if err != nil || got != 1<<3 {
		t.Fatalf("days %b, %v\n%s", got, err, strings.Join(*lines, "\n"))
	}
	if len(recs) != len(want) {
		t.Fatalf("%d names, want %d", len(recs), len(want))
	}
	seen := map[tiles.Record]bool{}
	for _, r := range recs {
		seen[r] = true
	}
	for _, r := range want {
		if !seen[r] {
			t.Fatalf("missing %+v", r)
		}
	}
	if !strings.Contains(strings.Join(*lines, "\n"), `"parts":4`) {
		t.Fatalf("not asked in 4 parts: %q", *lines)
	}
	// a bad part is refused
	if _, err := c.askCtx(context.Background(), request{Op: "get", Group: group, Month: month, Days: 1 << 3, Part: 0, Parts: 3}); err == nil {
		t.Fatal("3 parts accepted")
	}
}

// TestQueueShared: a node tells the others what it has queued, and asks theirs.
func TestQueueShared(t *testing.T) {
	mine := []tiles.Have{{Group: group, Month: month, Days: 1 << 4}, {Group: "bad group", Month: month, Days: 1}}
	a, b := net.Pipe()
	far := make(chan *Peer, 1)
	go func() {
		p, _ := Open(context.Background(), a, tiles.NewStore(t.TempDir()), "far", "k", WithQueue(func() []tiles.Have { return mine }))
		far <- p
	}()
	near, err := Open(context.Background(), b, tiles.NewStore(t.TempDir()), "near", "k")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { near.Close(); (<-far).Close() })
	q, err := near.Queue()
	if err != nil || len(q) != 1 || q[0].Days != 1<<4 {
		t.Fatalf("%+v %v", q, err)
	}
	// a side without a queue answers none
	if f := <-far; true {
		far <- f
		if q, err := f.Queue(); err != nil || len(q) != 0 {
			t.Fatalf("%+v %v", q, err)
		}
	}
}

// TestPausedHandsOutNothing: a side whose network is paused says what it has, but gives
// no days until it runs again.
func TestPausedHandsOutNothing(t *testing.T) {
	var paused atomic.Bool
	paused.Store(true)
	a, b := net.Pipe()
	var far *Peer
	var ferr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		far, ferr = Open(context.Background(), a, peerA(t), "test-peer", "k", WithPaused(paused.Load))
	}()
	near, err := Open(context.Background(), b, nil, "near", "k")
	wg.Wait()
	if err != nil || ferr != nil {
		t.Fatal(err, ferr)
	}
	t.Cleanup(func() { near.Close(); far.Close() })
	if have, err := near.Have(); err != nil || len(have) == 0 {
		t.Fatalf("have %v, %v", have, err)
	}
	if got, _, err := getDays(context.Background(), near, group, month, 1<<3, 8); got != 0 || err == nil || !strings.Contains(err.Error(), "paused") {
		t.Fatalf("paused: days %b, %v", got, err)
	}
	paused.Store(false)
	if got, recs, err := getDays(context.Background(), near, group, month, 1<<3, 8); got != 1<<3 || err != nil || len(recs) == 0 {
		t.Fatalf("running again: days %b, %d names, %v", got, len(recs), err)
	}
}
