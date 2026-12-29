package nntp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/testkit"
)

const group = "alt.binaries.test"

func kitGroup() testkit.Group { return testkit.Group{Name: group, First: 1000, Last: 60000} }

func start(t *testing.T, f testkit.Faults) *testkit.Server {
	return testkit.Start(t, testkit.Options{User: "u", Pass: "p", MaxConns: 4, Groups: []testkit.Group{kitGroup()}, Faults: f})
}

func dial(t *testing.T, s *testkit.Server, compress bool) *Conn {
	t.Helper()
	c, err := Dial(context.Background(), Config{Addr: s.Addr(), User: "u", Pass: "p", Compress: compress})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if _, err := c.Group(group); err != nil {
		t.Fatal(err)
	}
	return c
}

// collect reads a range and checks that every article came exactly once, in order.
func collect(t *testing.T, c *Conn, overview bool, a, b int) []string {
	t.Helper()
	var got []string
	next := a
	fn := func(n int, v []byte) error {
		if n != next {
			return fmt.Errorf("got article %d, want %d", n, next)
		}
		next++
		got = append(got, string(v))
		return nil
	}
	var err error
	if overview {
		err = c.Overview(context.Background(), a, b, fn)
	} else {
		err = c.Headers(context.Background(), a, b, fn)
	}
	if err != nil {
		t.Fatalf("%d-%d: %v", a, b, err)
	}
	if next != b+1 {
		t.Fatalf("%d-%d: stopped before %d", a, b, next)
	}
	return got
}

func TestDialErrors(t *testing.T) {
	s := start(t, testkit.Faults{})
	if _, err := Dial(context.Background(), Config{Addr: s.Addr(), User: "u", Pass: "x"}); !errors.Is(err, ErrAuth) {
		t.Fatalf("wrong password: %v", err)
	}
	// the refused login's connection is freed on the server a moment later
	for deadline := time.Now().Add(5 * time.Second); s.Active() > 0 && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	c := dial(t, s, false)
	if _, err := c.Group("alt.binaries.none"); !errors.Is(err, ErrNoGroup) {
		t.Fatalf("missing group: %v", err)
	}
	for range 3 {
		dial(t, s, false)
	}
	if _, err := Dial(context.Background(), Config{Addr: s.Addr(), User: "u", Pass: "p"}); !errors.Is(err, ErrTooManyConnections) {
		t.Fatalf("fifth connection: %v", err)
	}
}

func TestBasics(t *testing.T) {
	s := start(t, testkit.Faults{})
	for _, compress := range []bool{false, true} {
		c := dial(t, s, compress)
		if c.Compressed() != compress {
			t.Fatalf("compressed = %v", c.Compressed())
		}
		if d, err := c.Date(); err != nil || time.Since(d) > time.Minute {
			t.Fatalf("date %v %v", d, err)
		}
		if ok, err := c.Stat(1500); !ok || err != nil {
			t.Fatalf("stat %v %v", ok, err)
		}
		if ok, _ := c.Stat(999); ok {
			t.Fatal("stat outside the group")
		}
		g := kitGroup()
		subj := collect(t, c, false, 2000, 6999)
		if _, want, _ := strings.Cut(string(g.Line("XHDR", 2000)), " "); subj[0] != want {
			t.Fatalf("subject %q", subj[0])
		}
		ov := collect(t, c, true, 59990, 60000)
		if strings.Count(ov[0], "\t") != 7 {
			t.Fatalf("overview %q", ov[0])
		}
		// outside the group: no lines, connection stays in sync
		if err := c.Headers(context.Background(), 70000, 70010, func(int, []byte) error { t.Fatal("line"); return nil }); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Date(); err != nil {
			t.Fatal(err)
		}
	}
}

// TestCut4K: answers cut by the 4 KiB fault are recovered, also when nothing came (the
// whole answer was one block), and the connection stays usable.
func TestCut4K(t *testing.T) {
	for _, noSum := range []bool{false, true} {
		t.Run(fmt.Sprintf("noSum=%v", noSum), func(t *testing.T) { cut4K(t, noSum) })
	}
}

func cut4K(t *testing.T, noSum bool) {
	g := kitGroup()
	s := start(t, testkit.Faults{Compress4K: true})
	c := dial(t, s, true)
	c.noSum = noSum
	for _, tc := range []struct {
		cmd    string
		minLen int
	}{{"XHDR", 4096}, {"XHDR", 200_000}, {"XOVER", 4096}, {"XOVER", 300_000}} {
		a, b, ok := g.Find4K(tc.cmd, 1000, 9000, true, tc.minLen)
		if !ok {
			t.Fatalf("%s: no 4 KiB range", tc.cmd)
		}
		before := s.Count(tc.cmd)
		collect(t, c, tc.cmd == "XOVER", a, b)
		if s.Count(tc.cmd)-before < 2 {
			t.Fatalf("%s %d-%d: the cut answer was not re-requested", tc.cmd, a, b)
		}
		if !c.Usable() {
			t.Fatal("connection unusable after a cut answer")
		}
	}
}

// TestAbortStall: a stalled answer is ended by Abort from another goroutine or by the
// context, quickly, and the connection reports ErrAborted.
func TestAbortStall(t *testing.T) {
	stall := testkit.Faults{Stall: func(cmd string, first, last int) (int, bool) { return 10, first == 5000 }}
	s := start(t, stall)
	for _, compress := range []bool{false, true} {
		c := dial(t, s, compress)
		go func() {
			for time.Since(c.LastData()) < 200*time.Millisecond {
				time.Sleep(20 * time.Millisecond)
			}
			c.Abort()
		}()
		n := 0
		t0 := time.Now()
		err := c.Headers(context.Background(), 5000, 5999, func(int, []byte) error { n++; return nil })
		if !errors.Is(err, ErrAborted) || time.Since(t0) > 2*time.Second {
			t.Fatalf("compress=%v: err %v after %s", compress, err, time.Since(t0))
		}
		if n != 10 {
			t.Fatalf("compress=%v: %d lines before the stall, want 10", compress, n)
		}
		if c.Usable() {
			t.Fatal("aborted connection still usable")
		}
		c2 := dial(t, s, compress)
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		err = c2.Overview(ctx, 5000, 5100, func(int, []byte) error { return nil })
		cancel()
		if !errors.Is(err, ErrAborted) {
			t.Fatalf("context: %v", err)
		}
	}
}

// TestCallbackStop: an error from fn is returned, but the connection stays in sync.
func TestCallbackStop(t *testing.T) {
	s := start(t, testkit.Faults{})
	stopErr := errors.New("enough")
	for _, compress := range []bool{false, true} {
		c := dial(t, s, compress)
		n := 0
		err := c.Headers(context.Background(), 1000, 3000, func(int, []byte) error {
			if n++; n == 5 {
				return stopErr
			}
			return nil
		})
		if !errors.Is(err, stopErr) || n != 5 {
			t.Fatalf("err %v after %d lines", err, n)
		}
		collect(t, c, false, 3000, 3100)
	}
}

// TestPipelined: several ranges in one go, a cut one among them, each article once.
func TestPipelined(t *testing.T) {
	g := kitGroup()
	s := start(t, testkit.Faults{Compress4K: true})
	a, b, _ := g.Find4K("XHDR", 20000, 26000, true, 100_000)
	ranges := []Range{{1000, 5999}, {a, b}, {6000, 6000}, {70000, 70010}, {7000, 7999}}
	for _, compress := range []bool{true, false} {
		c := dial(t, s, compress)
		next := make([]int, len(ranges))
		for i, r := range ranges {
			next[i] = r.First
		}
		err := c.HeadersPipelined(context.Background(), ranges, func(i, n int, _ []byte) error {
			if n != next[i] {
				return fmt.Errorf("range %d: got %d, want %d", i, n, next[i])
			}
			next[i]++
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		for i, r := range ranges {
			want := min(r.Last, g.Last) + 1
			if r.First > g.Last {
				want = r.First
			}
			if next[i] != want {
				t.Fatalf("compress=%v range %d: stopped at %d, want %d", compress, i, next[i], want)
			}
		}
		collect(t, c, true, 8000, 8100) // still in sync
	}
}

// TestOverviewEachDone: done comes once for each range, when all its lines are in: in
// order, a cut range after its rest has been asked for, an empty one too.
func TestOverviewEachDone(t *testing.T) {
	g := kitGroup()
	s := start(t, testkit.Faults{Compress4K: true})
	a, b, ok := g.Find4K("XOVER", 20000, 26000, true, 100_000)
	if !ok {
		t.Fatal("no cut range")
	}
	ranges := []Range{{1000, 1999}, {a, b}, {6000, 5999}, {3000, 3099}}
	c := dial(t, s, true)
	next := make([]int, len(ranges))
	for i, r := range ranges {
		next[i] = r.First
	}
	var order []int
	err := c.OverviewEach(context.Background(), ranges, func(i, n int, _ []byte) error {
		if n != next[i] {
			return fmt.Errorf("range %d: got %d, want %d", i, n, next[i])
		}
		next[i]++
		return nil
	}, func(i int) {
		if next[i] != max(ranges[i].First, ranges[i].Last+1) {
			t.Errorf("range %d done at %d", i, next[i])
		}
		order = append(order, i)
	})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(order) != "[0 2 3 1]" {
		t.Fatalf("done in the order %v", order)
	}
	collect(t, c, true, 8000, 8100) // still in sync
}

// a cancel that has already started aborting turns a finished request into ErrAborted
func TestAbortOnDone(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var err error
	a, b := net.Pipe()
	defer b.Close()
	c := &Conn{nc: a}
	done := c.abortOnDone(ctx, &err)
	cancel()
	time.Sleep(20 * time.Millisecond) // the abort has run
	done()
	if !errors.Is(err, ErrAborted) {
		t.Fatalf("err %v", err)
	}
	err = nil
	done = c.abortOnDone(context.Background(), &err)
	done()
	if err != nil {
		t.Fatalf("err %v without cancel", err)
	}
}

// TestCommandTimeout: a server that stops answering a simple command (GROUP, DATE, or
// during the login) does not block the client: the command fails after CommandTimeout
// and the connection is no longer usable.
func TestCommandTimeout(t *testing.T) {
	for _, silent := range []string{"GROUP", "DATE", "AUTHINFO"} {
		s := start(t, testkit.Faults{Silent: func(cmd string) bool { return cmd == silent }})
		cfg := Config{Addr: s.Addr(), User: "u", Pass: "p", CommandTimeout: 200 * time.Millisecond}
		t0 := time.Now()
		c, err := Dial(context.Background(), cfg)
		if err == nil {
			t.Cleanup(func() { c.Close() })
			if silent == "GROUP" {
				_, err = c.Group(group)
			} else {
				_, err = c.Date()
			}
		}
		if err == nil || !errors.Is(err, ErrBroken) {
			t.Fatalf("%s unanswered: err %v", silent, err)
		}
		if d := time.Since(t0); d > 2*time.Second {
			t.Fatalf("%s unanswered: waited %v", silent, d)
		}
		if c != nil && c.Usable() {
			t.Fatalf("%s unanswered: connection still usable", silent)
		}
	}
}

// TestCommandTimeoutNotForData: the command deadline does not cut a long data answer.
func TestCommandTimeoutNotForData(t *testing.T) {
	s := start(t, testkit.Faults{Delay: 300 * time.Millisecond})
	c, err := Dial(context.Background(), Config{Addr: s.Addr(), User: "u", Pass: "p", Compress: true, CommandTimeout: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Group(group); err != nil {
		t.Fatal(err)
	}
	n := 0
	if err := c.Headers(context.Background(), 1000, 5000, func(int, []byte) error { n++; return nil }); err != nil || n != 4001 {
		t.Fatalf("data answer after a delay longer than the command timeout: %d lines, err %v", n, err)
	}
}

// TestRepeatedSum: a server that sends the checksum of a compressed answer twice; reads,
// pipelined reads and the commands after them go on.
func TestRepeatedSum(t *testing.T) {
	for _, noSum := range []bool{false, true} {
		t.Run(fmt.Sprintf("noSum=%v", noSum), func(t *testing.T) { repeatedSum(t, noSum) })
	}
}

func repeatedSum(t *testing.T, noSum bool) {
	s := start(t, testkit.Faults{RepeatSum: true})
	c := dial(t, s, true)
	c.noSum = noSum
	for i := 0; i < 3; i++ {
		collect(t, c, false, 1000+i*100, 1099+i*100)
		collect(t, c, true, 5000+i*100, 5099+i*100)
	}
	n := 0
	err := c.HeadersPipelined(context.Background(), []Range{{2000, 2099}, {3000, 3099}, {4000, 4099}}, func(i, num int, _ []byte) error {
		n++
		return nil
	})
	if err != nil || n != 300 || !c.Usable() {
		t.Fatalf("pipelined: %v, %d lines", err, n)
	}
	if _, err := c.Group(group); err != nil {
		t.Fatal(err)
	}
}

// TestRepeatedSumNewline: the copy of a checksum holding "\n" or "\r\n" is dropped whole.
func TestRepeatedSumNewline(t *testing.T) {
	for _, sum := range [][]byte{{0x2a, 0xcb, 0x9c, 0x0a}, {0xb2, 0x94, 0x0d, 0x0a}, {0x0a, 0x31, 0x31, 0x31}} {
		c := &Conn{r: bufio.NewReader(strings.NewReader(string(sum) + "111 20261227190520\r\n")), lastSum: sum}
		if code, _, err := c.status(); err != nil || code != 111 {
			t.Fatalf("% x: %d %v", sum, code, err)
		}
	}
	// no copy: the status is read as it is
	c := &Conn{r: bufio.NewReader(strings.NewReader("221 Subject follows\r\n")), lastSum: []byte{1, 2, 3, 4}}
	if code, _, err := c.status(); err != nil || code != 221 {
		t.Fatalf("%d %v", code, err)
	}
}

func TestActive(t *testing.T) {
	s := testkit.Start(t, testkit.Options{User: "u", Pass: "p", MaxConns: 2, Groups: []testkit.Group{
		{Name: "alt.binaries.a", First: 10, Last: 99}, {Name: "alt.binaries.b", First: 5, Last: 4}, {Name: "comp.lang.go", First: 1, Last: 2}, kitGroup()}})
	c := dial(t, s, false)
	gs, err := c.Active(context.Background(), "alt.binaries.*")
	if err != nil || len(gs) != 3 || gs[0] != (GroupInfo{Name: "alt.binaries.a", Count: 90, First: 10, Last: 99}) || gs[1].Count != 0 {
		t.Fatalf("%+v %v", gs, err)
	}
	if _, err := c.Group("alt.binaries.a"); err != nil { // the connection goes on
		t.Fatal(err)
	}
}

// TestNoCommandInjection: a group name with a line break (from a crafted link) is not
// sent: nothing reaches the server, and the connection stays usable.
func TestNoCommandInjection(t *testing.T) {
	s := start(t, testkit.Faults{})
	c := dial(t, s, false)
	before := s.Count("QUIT") + s.Count("POST") + s.Count("GROUP")
	for _, name := range []string{group + "\r\nQUIT", group + "\nPOST", group + "\x00x"} {
		if _, err := c.Group(name); !errors.Is(err, ErrBadCommand) {
			t.Fatalf("%q: %v", name, err)
		}
	}
	if err := c.send("AUTHINFO PASS secret\r\nQUIT"); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("the refusal shows more than the command word: %v", err)
	}
	if after := s.Count("QUIT") + s.Count("POST") + s.Count("GROUP"); after != before {
		t.Fatalf("commands reached the server: %d before, %d after", before, after)
	}
	if _, err := c.Group(group); err != nil {
		t.Fatalf("the connection is not usable afterwards: %v", err)
	}
}

// TestPipelinedEmptyCutSplitsAtOnce: a range of the pipeline cut before its first line is
// not asked for again unchanged (the same size gives the same cut), but in halves at once.
func TestPipelinedEmptyCutSplitsAtOnce(t *testing.T) {
	g := kitGroup()
	s := start(t, testkit.Faults{Compress4K: true})
	// a range whose answer (with the terminator) is exactly 4,096 bytes: nothing of it
	// decompresses before the cut
	a, b := 0, 0
	for first := 2000; first < 2900 && b == 0; first++ {
		n := 3
		for last := first; last < first+200; last++ {
			if n += len(g.Line("XHDR", last)) + 2; n == 4096 {
				a, b = first, last
				break
			} else if n > 4096 {
				break
			}
		}
	}
	if b == 0 {
		t.Fatal("no range of exactly 4,096 bytes")
	}
	ranges := []Range{{1000, 1199}, {a, b}, {3000, 3199}}
	c := dial(t, s, true)
	next := make([]int, len(ranges))
	for i, r := range ranges {
		next[i] = r.First
	}
	before := s.Count("XHDR")
	err := c.HeadersPipelined(context.Background(), ranges, func(i, n int, _ []byte) error {
		if n != next[i] {
			return fmt.Errorf("range %d: got %d, want %d", i, n, next[i])
		}
		next[i]++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range ranges {
		if next[i] != r.Last+1 {
			t.Fatalf("range %d: stopped at %d, want %d", i, next[i], r.Last+1)
		}
	}
	// the pipeline (3), then the two halves of the cut range: 5, not 6
	if n := s.Count("XHDR") - before; n != 5 {
		t.Fatalf("%d XHDR requests, want 5", n)
	}
	if !c.Usable() {
		t.Fatal("connection unusable")
	}
}
