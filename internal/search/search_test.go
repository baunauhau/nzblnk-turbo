package search

import (
	"context"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/match"
	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/nzb"
	"github.com/baunauhau/nzblnk-turbo/internal/pool"
	"github.com/baunauhau/nzblnk-turbo/internal/testkit"
)

// postGroup has a post of 3 files x 20 segments at every 7th article from 300,000 on,
// between other posts.
func postGroup() testkit.Group {
	const start = 300_000
	return testkit.Group{Name: "alt.binaries.test", First: 1, Last: 600_000, Article: func(n int) testkit.Article {
		a := testkit.DefaultArticle(n)
		if k := n - start; k >= 0 && k%7 == 0 && k/7 < 60 {
			file, seg := k/7/20+1, k/7%20+1
			a.Subject = fmt.Sprintf(`Hörbuch Sammlung – 2023 [%d/3] - "abc%d.part%d.rar" yEnc (%d/20)`, file, file, file, seg)
			a.From = "poster@example.com"
		}
		return a
	}}
}

func TestSearchFindsPost(t *testing.T) {
	g := postGroup()
	stall := func(cmd string, first, last int) (int, bool) { return 30, first == 300_001 } // first try of the post's chunk hangs
	s := testkit.Start(t, testkit.Options{User: "u", Pass: "p", MaxConns: 8, Groups: []testkit.Group{g},
		Faults: testkit.Faults{Compress4K: true, Stall: stall}})
	p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr(), User: "u", Pass: "p", Compress: true}, MaxConns: 8})
	defer p.Close()
	var last Progress
	t0 := time.Now()
	res, err := Search(context.Background(), p, Request{
		Group: g.Name, Header: "Hörbuch Sammlung – 2023", First: 1, Last: 600_000, Center: 280_000,
		Workers: 8, StopWhenComplete: true, Stall: 5 * time.Second,
		Progress: func(pr Progress) { last = pr },
		scan:     ScanOptions{HedgeAfter: 100 * time.Millisecond, IdleHedge: 50 * time.Millisecond},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.NZBs) != 1 {
		t.Fatalf("%d NZBs", len(res.NZBs))
	}
	n := res.NZBs[0]
	if n.Files.Len() != 3 || n.Segments != 60 || !nzb.Complete(n) {
		t.Fatalf("NZB: %d files, %d segments, complete %v", n.Files.Len(), n.Segments, nzb.Complete(n))
	}
	if !last.Complete || last.Files != 3 || res.Hits != 60 {
		t.Fatalf("progress %+v, hits %d", last, res.Hits)
	}
	// stopped once complete: the hanging chunk was taken over, the range not read to the end
	// (how far the other workers got meanwhile depends on the machine's speed)
	if !res.Subjects.Stopped || res.Subjects.Hedges == 0 || res.Subjects.Lines >= 500_000 {
		t.Fatalf("did not stop early: %+v", res.Subjects)
	}
	if time.Since(t0) > 15*time.Second { // (the stop is checked above; this only catches a hang)
		t.Fatalf("took %s", time.Since(t0))
	}
	f := n.Files[0]
	if f.Poster != "poster@example.com" || f.Groups[0] != g.Name || len(f.Segments) != 20 || f.Segments[0].Number != 1 {
		t.Fatalf("file %+v", f)
	}
}

func TestSearchNothing(t *testing.T) {
	g := testkit.Group{Name: "alt.binaries.test", First: 1, Last: 50_000}
	s := testkit.Start(t, testkit.Options{Groups: []testkit.Group{g}})
	p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr(), Compress: true}, MaxConns: 4})
	defer p.Close()
	res, err := Search(context.Background(), p, Request{Group: g.Name, Header: "not there", First: 1, Last: 50_000, Workers: 4})
	if err != nil || res.Hits != 0 || len(res.NZBs) != 0 || res.Subjects.Lines != 50_000 {
		t.Fatalf("err %v, %+v", err, res)
	}
}

func TestHitRanges(t *testing.T) {
	hits := map[int]string{}
	for _, n := range []int{10, 20, 1500, 2600, 2700, 9000} {
		hits[n] = "s"
	}
	got := fmt.Sprint(hitRanges(hits))
	if got != "[[10 20] [1500 1500] [2600 2700] [9000 9000]]" {
		t.Fatalf("ranges %s", got)
	}
	for n := 20_000; n < 25_000; n += 10 {
		hits[n] = "s"
	}
	for _, r := range hitRanges(hits) {
		if r[1]-r[0] >= overviewSpan+overviewGap {
			t.Fatalf("range too long: %v", r)
		}
	}
}

// TestSearchLoadsEarly: the files of a post lie far apart; once the first is complete, its
// overview lines are read while the scan looks for the others. The NZB is the whole post.
func TestSearchLoadsEarly(t *testing.T) {
	g := testkit.Group{Name: "alt.binaries.test", First: 1, Last: 600_000, Article: func(n int) testkit.Article {
		a := testkit.DefaultArticle(n)
		for file, at := range []int{300_000, 330_000, 360_000} {
			if k := n - at; k >= 0 && k%5 == 0 && k/5 < 20 {
				a.Subject = fmt.Sprintf(`Far Apart Post [%d/3] - "far.part%d.rar" yEnc (%d/20)`, file+1, file+1, k/5+1)
			}
		}
		return a
	}}
	s := testkit.Start(t, testkit.Options{MaxConns: 4, Groups: []testkit.Group{g},
		Faults: testkit.Faults{DelayFor: func(_, cmd string, _, _ int) time.Duration {
			if cmd == "XHDR" {
				return 20 * time.Millisecond
			}
			return 0
		}}})
	p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr(), Compress: true}, MaxConns: 4})
	defer p.Close()
	w := &loadWatch{}
	res, err := Search(context.Background(), p, Request{Group: g.Name, Header: "Far Apart Post", First: 1, Last: 600_000,
		Center: 300_000, Workers: 4, StopWhenComplete: true, Watch: w, scan: ScanOptions{Chunk: 2500}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.NZBs) != 1 || res.NZBs[0].Segments != 60 || !nzb.Complete(res.NZBs[0]) {
		t.Fatalf("NZBs %d, %+v", len(res.NZBs), res)
	}
	if res.EarlyRanges == 0 || res.Subjects.Side == 0 {
		t.Fatalf("nothing loaded early: %+v", res)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.queued == 0 || w.read < res.EarlyRanges {
		t.Fatalf("watch: %d ranges queued, %d read", w.queued, w.read)
	}
}

type loadWatch struct {
	nopWatch
	mu           sync.Mutex
	queued, read int
}

func (w *loadWatch) LoadQueued(string, int, int) { w.mu.Lock(); w.queued++; w.mu.Unlock() }
func (w *loadWatch) LoadRead(string, int, int)   { w.mu.Lock(); w.read++; w.mu.Unlock() }

// nopWatch is a Watcher that does nothing (tests embed it and keep what they look at).
type nopWatch struct{}

func (nopWatch) DatesStart(string, int, int, []time.Time, []DatePoint) {}
func (nopWatch) DateProbe(string, int)                                 {}
func (nopWatch) DateAnswer(string, int, time.Time)                     {}
func (nopWatch) DatesDone(string, []Bracket, error)                    {}
func (nopWatch) ScanStart(string, int, int, int, [2]int)               {}
func (nopWatch) ScanSample(string, int, int, int)                      {}
func (nopWatch) ScanRead(string, int, int)                             {}
func (nopWatch) ScanHit(string, int)                                   {}
func (nopWatch) ScanPost(string, []match.FileProgress, int)            {}
func (nopWatch) ScanNote(string, string)                               {}
func (nopWatch) ScanDone(string, error)                                {}
func (nopWatch) LoadQueued(string, int, int)                           {}
func (nopWatch) LoadRead(string, int, int)                             {}

// TestSearchUncounted: a post whose subjects name no file count ([n/N]) is taken as found
// once its files are complete and the articles around them hold no other file; the scan
// does not read the whole window.
func TestSearchUncounted(t *testing.T) {
	g := testkit.Group{Name: "alt.binaries.test", First: 1, Last: 600_000, Article: func(n int) testkit.Article {
		a := testkit.DefaultArticle(n)
		if k := n - 300_000; k >= 0 && k%5 == 0 && k/5 < 40 {
			a.Subject = fmt.Sprintf(`xq7 "nocount1234.part%d.rar" yEnc (%d/10)`, k/5/10+1, k/5%10+1)
		}
		return a
	}}
	s := testkit.Start(t, testkit.Options{MaxConns: 4, Groups: []testkit.Group{g}})
	p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr(), Compress: true}, MaxConns: 4})
	defer p.Close()
	res, err := Search(context.Background(), p, Request{Group: g.Name, Header: "nocount1234", First: 1, Last: 600_000,
		Center: 300_000, Workers: 4, StopWhenComplete: true, scan: ScanOptions{Chunk: 2500}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Uncounted || res.UncountedFiles != 4 || len(res.NZBs) != 1 || res.NZBs[0].Segments != 40 || !nzb.Complete(res.NZBs[0]) {
		t.Fatalf("uncounted %v (%d files), NZBs %d, %+v", res.Uncounted, res.UncountedFiles, len(res.NZBs), res.Subjects)
	}
	if !res.Subjects.Stopped || res.Subjects.Lines > 60_000 {
		t.Fatalf("read too much: %+v", res.Subjects)
	}
}

// TestSearchUncountedLongPost: a post without a file count spread over 400,000 articles (a
// busy group) stops once a quarter of its span around it holds no other file, rather than
// reading as much again on each side; a file after a gap of a tenth of the span is found.
func TestSearchUncountedLongPost(t *testing.T) {
	const at, span = 1_000_000, 400_000
	file := func(n int) (int, bool) { // 40 files of 10 segments, every 1,000 articles, then a gap
		k := n - at
		if k < 0 || k%1000 != 0 {
			return 0, false
		}
		i := k / 1000
		if i < 360 {
			return i, true
		}
		if j := k - 360_000 - span/10; j >= 0 && j%1000 == 0 && j/1000 < 40 {
			return 360 + j/1000, true
		}
		return 0, false
	}
	g := testkit.Group{Name: "alt.binaries.test", First: 1, Last: 3_000_000, Article: func(n int) testkit.Article {
		a := testkit.DefaultArticle(n)
		if i, ok := file(n); ok {
			a.Subject = fmt.Sprintf(`xq7 "nocount5678.part%02d.rar" yEnc (%d/10)`, i/10+1, i%10+1)
		}
		return a
	}}
	s := testkit.Start(t, testkit.Options{MaxConns: 8, Groups: []testkit.Group{g}})
	p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr(), Compress: true}, MaxConns: 8})
	defer p.Close()
	res, err := Search(context.Background(), p, Request{Group: g.Name, Header: "nocount5678", First: 1, Last: 3_000_000,
		Center: at + 100_000, Workers: 8, StopWhenComplete: true, scan: ScanOptions{Chunk: 2500}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Uncounted || res.UncountedFiles != 40 || len(res.NZBs) != 1 || res.NZBs[0].Segments != 400 || !nzb.Complete(res.NZBs[0]) {
		t.Fatalf("uncounted %v (%d files), NZBs %d", res.Uncounted, res.UncountedFiles, len(res.NZBs))
	}
	// the post spans 440,000 articles: the old rule read 1.56 M lines here (three times the
	// span and the other side of the start as far), now the span and a quarter on each side
	t.Logf("read %d lines", res.Subjects.Lines)
	if !res.Subjects.Stopped || res.Subjects.Lines > 750_000 {
		t.Fatalf("read %d lines, stopped %v", res.Subjects.Lines, res.Subjects.Stopped)
	}
}

// TestSearchPar2CountMismatch: obfuscated names and one file more than the PAR2 file
// lists (an .nfo outside the set): the list says nothing, the wider margin is read.
func TestSearchPar2CountMismatch(t *testing.T) {
	c := match.NewCompleteness()
	for i := 1; i <= 3; i++ {
		c.Add(fmt.Sprintf(`xq7 "a1b2c3%02d.rar" yEnc (1/1)`, i))
	}
	c.Add(`xq7 "a1b2c3.par2" yEnc (1/1)`)
	if !c.ListedByCount(3) || c.ListedByCount(2) || c.ListedByCount(4) {
		t.Fatal("count of the files that are not PAR2 files")
	}
	c.Add(`xq7 "a1b2c3.nfo" yEnc (1/2)`) // incomplete
	if c.ListedByCount(4) || c.ListedByCount(3) {
		t.Fatal("an incomplete file counted")
	}
}

func TestSplitRanges(t *testing.T) {
	got := splitRanges([][2]int{{1, 2000}, {5000, 5100}}, 5, 250)
	if fmt.Sprint(got) != "[[1 500] [501 1000] [1001 1500] [1501 2000] [5000 5100]]" {
		t.Fatalf("%v", got)
	}
	if got := splitRanges([][2]int{{1, 400}}, 8, 250); len(got) != 1 {
		t.Fatalf("split below a piece: %v", got)
	}
	if got := splitRanges([][2]int{{1, 8000}}, 3, 250); len(got) != 3 {
		t.Fatalf("not n: %v", got)
	}
}

// TestSearchXoverModes: scan chunks read as overview lines (ScanOptions.xover, replay
// variants) build the same NZB; the hits they read need no overview read afterwards.
func TestSearchXoverModes(t *testing.T) {
	g := postGroup()
	s := testkit.Start(t, testkit.Options{MaxConns: 8, Groups: []testkit.Group{g}, Faults: testkit.Faults{Compress4K: true}})
	p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr(), Compress: true}, MaxConns: 8})
	defer p.Close()
	for _, mode := range []string{"", "scanhit", "hit", "near", "all"} {
		t.Run("mode="+mode, func(t *testing.T) {
			res, err := Search(context.Background(), p, Request{
				Group: g.Name, Header: "Hörbuch Sammlung – 2023", First: 1, Last: 600_000, Center: 280_000,
				Workers: 8, StopWhenComplete: true, Stall: 5 * time.Second, ProbeSpacing: 20_000,
				scan: ScanOptions{HedgeAfter: 100 * time.Millisecond, IdleHedge: 50 * time.Millisecond, Chunk: 2500, xover: mode},
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(res.NZBs) != 1 || res.NZBs[0].Segments != 60 || res.NZBs[0].Files.Len() != 3 || !nzb.Complete(res.NZBs[0]) {
				t.Fatalf("NZBs %d, %+v", len(res.NZBs), res)
			}
			switch mode {
			case "":
				if res.ScanXover != 0 {
					t.Fatalf("%d chunks as overview", res.ScanXover)
				}
			case "all":
				if res.ScanXover == 0 || res.OverviewRanges != 0 || res.EarlyRanges != 0 {
					t.Fatalf("all: %d chunks as overview, %d ranges after, %d early", res.ScanXover, res.OverviewRanges, res.EarlyRanges)
				}
			} // (the other modes switch after a hit: whether a chunk is still left then depends on timing)
		})
	}
}

// par2Index builds a PAR2 index file listing names (main packet and file descriptions;
// hashes left zero: the search reads only the names).
func par2Index(names []string) []byte {
	packet := func(typ string, body []byte) []byte {
		p := make([]byte, 64, 64+len(body))
		copy(p, "PAR2\x00PKT")
		binary.LittleEndian.PutUint64(p[8:], uint64(64+len(body)))
		copy(p[48:], typ)
		return append(p, body...)
	}
	main := make([]byte, 12)
	binary.LittleEndian.PutUint64(main, 768000)
	binary.LittleEndian.PutUint32(main[8:], uint32(len(names)))
	var out, descs []byte
	for i, n := range names {
		id := make([]byte, 16)
		binary.BigEndian.PutUint32(id, uint32(i+1))
		main = append(main, id...)
		b := append(append(id, make([]byte, 40)...), []byte(n)...)
		for len(b)%4 != 0 {
			b = append(b, 0)
		}
		binary.LittleEndian.PutUint64(b[48:], 1000)
		descs = append(descs, packet("PAR 2.0\x00FileDesc", b)...)
	}
	out = append(packet("PAR 2.0\x00Main\x00\x00\x00\x00", main), descs...)
	return out
}

// yencLines encodes data as a single-part yEnc body.
func yencLines(name string, data []byte) []string {
	out := []string{fmt.Sprintf("=ybegin line=128 size=%d name=%s", len(data), name)}
	var l []byte
	for _, b := range data {
		c := b + 42
		if c == 0 || c == '\n' || c == '\r' || c == '=' {
			l = append(l, '=', c+64)
		} else {
			l = append(l, c)
		}
		if len(l) >= 128 {
			out, l = append(out, string(l)), nil
		}
	}
	if len(l) > 0 {
		out = append(out, string(l))
	}
	return append(out, fmt.Sprintf("=yend size=%d crc32=%08x", len(data), crc32.ChecksumIEEE(data)))
}

// TestSearchUncountedPar2: the long post without a file count, with its PAR2 index file:
// once the 40 files it lists are complete, a sixteenth of the span around them is read
// (a quarter without it); with names that do not match the subjects (obfuscated), once as
// many other files are complete.
func TestSearchUncountedPar2(t *testing.T) {
	const at, span = 1_000_000, 400_000
	for _, match := range []bool{true, false} {
		var names []string
		for i := 1; i <= 40; i++ {
			if match {
				names = append(names, fmt.Sprintf("nocount5678.part%02d.rar", i))
			} else {
				names = append(names, fmt.Sprintf("a1b2c3d4e5f6%02d", i))
			}
		}
		body := yencLines("nocount5678.par2", par2Index(names))
		g := testkit.Group{Name: "alt.binaries.test", First: 1, Last: 3_000_000, Article: func(n int) testkit.Article {
			a := testkit.DefaultArticle(n)
			k := n - at
			switch {
			case k == -500:
				a.Subject, a.Body = `xq7 "nocount5678.par2" yEnc (1/1)`, body
			case k >= 0 && k%1000 == 0 && k/1000 < 360:
				i := k / 1000
				a.Subject = fmt.Sprintf(`xq7 "nocount5678.part%02d.rar" yEnc (%d/10)`, i/10+1, i%10+1)
			case k >= 360_000+span/10 && (k-360_000-span/10)%1000 == 0 && (k-360_000-span/10)/1000 < 40:
				i := 360 + (k-360_000-span/10)/1000
				a.Subject = fmt.Sprintf(`xq7 "nocount5678.part%02d.rar" yEnc (%d/10)`, i/10+1, i%10+1)
			}
			return a
		}}
		s := testkit.Start(t, testkit.Options{MaxConns: 8, Groups: []testkit.Group{g}})
		p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr(), Compress: true}, MaxConns: 8})
		res, err := Search(context.Background(), p, Request{Group: g.Name, Header: "nocount5678", First: 1, Last: 3_000_000,
			Center: at + 100_000, Workers: 8, StopWhenComplete: true, scan: ScanOptions{Chunk: 2500}})
		p.Close()
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("names match %v: read %d lines, PAR2 %q, listed %v", match, res.Subjects.Lines, res.Par2, res.Par2Listed)
		// obfuscated names: the PAR2 file lists 40 files, the post has 40 others: as many
		if !res.Uncounted || res.UncountedFiles != 41 || !nzb.Complete(res.NZBs[0]) || !res.Par2Listed || !strings.Contains(res.Par2, "lists 40 files") {
			t.Fatalf("uncounted %v (%d files), listed %v, %q", res.Uncounted, res.UncountedFiles, res.Par2Listed, res.Par2)
		}
		if res.Subjects.Lines > 600_000 { // without the PAR2 file: about 663,000
			t.Fatalf("names match %v: read %d lines", match, res.Subjects.Lines)
		}
	}
}

// TestSearchAfterCenter: the local index says the post begins at Center: the scan reads
// backwards at a quarter of the pace; a post that begins a little before Center (the
// estimate from dates is off) is still found.
func TestSearchAfterCenter(t *testing.T) {
	const center = 1_000_000
	for _, tc := range []struct {
		from  int // the post's first article
		after bool
		most  int // lines read at most
		least int // and at least (the old way)
		step  int // articles between the post's (0: 2,000)
		slack int // AfterSlack
	}{
		{center + 200_000, false, 0, 560_000, 0, 0},
		{center + 200_000, true, 500_000, 0, 0, 0},
		{center - 60_000, true, 0, 0, 0, 0},
		// a short post a little before Center (the index minute is late): slack reads it
		// at full pace
		{center - 11_000, true, 0, 40_000, 50, 0}, // (44,300-50,000; a slow machine reads less)
		// (outward from Center on both sides: 22,500-37,400 lines, 15,000-23,000 when the slack
		// moved the start back; that cost a busy group 400,000 lines, below)
		{center - 11_000, true, 42_000, 0, 50, 20_000},
		// a busy group: 3 minutes are 400,000 articles. The post 100,000 after Center (the
		// index minute) is read from Center on, not after the whole slack before it
		{center + 100_000, true, 500_000, 0, 0, 400_000}, // 830,000 before
		{center - 100_000, true, 300_000, 0, 0, 400_000}, // 583,000 before
	} {
		step := tc.step
		if step == 0 {
			step = 2000
		}
		g := testkit.Group{Name: "alt.binaries.test", First: 1, Last: 3_000_000, Article: func(n int) testkit.Article {
			a := testkit.DefaultArticle(n)
			if k := n - tc.from; k >= 0 && k%step == 0 && k/step < 100 {
				i := k / step
				a.Subject = fmt.Sprintf(`xq7 "after4321.part%02d.rar" [%d/10] yEnc (%d/10)`, i/10+1, i/10+1, i%10+1)
			}
			return a
		}}
		s := testkit.Start(t, testkit.Options{MaxConns: 8, Groups: []testkit.Group{g}})
		p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr(), Compress: true}, MaxConns: 8})
		res, err := Search(context.Background(), p, Request{Group: g.Name, Header: "after4321", First: 1, Last: 3_000_000,
			Center: center, AfterCenter: tc.after, AfterSlack: tc.slack, Workers: 8, StopWhenComplete: true, scan: ScanOptions{Chunk: 2500}})
		p.Close()
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("post from %+d, after %v, slack %d: read %d lines", tc.from-center, tc.after, tc.slack, res.Subjects.Lines)
		if len(res.NZBs) != 1 || !nzb.Complete(res.NZBs[0]) {
			t.Fatalf("post from %+d, after %v: not complete", tc.from-center, tc.after)
		}
		if tc.most > 0 && res.Subjects.Lines > tc.most || res.Subjects.Lines < tc.least {
			t.Fatalf("post from %+d, after %v: read %d lines", tc.from-center, tc.after, res.Subjects.Lines)
		}
	}
}
