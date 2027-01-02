package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Tensai75/nzbparser"

	"github.com/baunauhau/nzblnk-turbo/internal/engines"
	"github.com/baunauhau/nzblnk-turbo/internal/link"
	"github.com/baunauhau/nzblnk-turbo/internal/logging"
	"github.com/baunauhau/nzblnk-turbo/internal/stats"
	"github.com/baunauhau/nzblnk-turbo/internal/targets"
	"github.com/baunauhau/nzblnk-turbo/internal/tiles"
)

// post makes an NZB with files of segs segments each; have files and segments of them exist.
func post(files, have, segs, haveSegs int) *nzbparser.Nzb {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?><nzb xmlns="http://www.newzbin.com/DTD/2003/nzb">`)
	for f := 1; f <= have; f++ {
		fmt.Fprintf(&b, `<file poster="p" date="1700000000" subject="Post [%d/%d] - &quot;f%d.rar&quot; yEnc (1/%d)"><groups><group>a.b.t</group></groups><segments>`, f, files, f, segs)
		for s := 1; s <= haveSegs; s++ {
			fmt.Fprintf(&b, `<segment bytes="10" number="%d">%d-%d@x</segment>`, s, f, s)
		}
		b.WriteString(`</segments></file>`)
	}
	b.WriteString(`</nzb>`)
	n, err := nzbparser.ParseString(b.String())
	if err != nil {
		panic(err)
	}
	return n
}

type fakeEngine struct {
	name     string
	n        *nzbparser.Nzb
	err      error
	calls    int
	q        engines.Query
	windowed bool
	wide     *nzbparser.Nzb // returned when the window is widened
}

func (f *fakeEngine) TimeWindow() bool { return f.windowed }

func (f *fakeEngine) Name() string { return f.name }
func (f *fakeEngine) Search(_ context.Context, q engines.Query) (*nzbparser.Nzb, error) {
	f.calls++
	f.q = q
	if q.Widen > 1 && f.wide != nil {
		return f.wide, nil
	}
	return f.n, f.err
}

type fakeTarget struct {
	got  []byte
	meta targets.Meta
	err  error
	loc  string
}

func (f *fakeTarget) Name() string { return "fake" }
func (f *fakeTarget) Send(_ context.Context, nzb []byte, m targets.Meta) (string, error) {
	f.got, f.meta = nzb, m
	return f.loc, f.err
}

type fakeUI struct {
	lines     []string
	date      time.Time
	asked     int
	yes       bool // answer to Confirm
	confirmed int
	choice    int // answer to Choose: 0 = the preset, else index+2 (1 = none)
	chosen    int
}

func (u *fakeUI) Confirm(q string, _ time.Duration, _ bool) bool {
	u.confirmed++
	u.lines = append(u.lines, "ASK "+q)
	return u.yes
}

// Choose answers choice, or the preset when choice is 0.
func (u *fakeUI) Choose(q string, options []string, none string, preset int, _ time.Duration) int {
	u.chosen++
	u.lines = append(u.lines, fmt.Sprintf("CHOOSE %s %v none=%s preset=%d", q, options, none, preset))
	if u.choice == 0 {
		return preset
	}
	return u.choice - 2
}

func (u *fakeUI) Step(f string, a ...any) { u.lines = append(u.lines, "STEP "+fmt.Sprintf(f, a...)) }
func (u *fakeUI) Info(f string, a ...any) { u.lines = append(u.lines, "INFO "+fmt.Sprintf(f, a...)) }
func (u *fakeUI) Warn(f string, a ...any) { u.lines = append(u.lines, "WARN "+fmt.Sprintf(f, a...)) }
func (u *fakeUI) Progress(string)         {}
func (u *fakeUI) AskDate(time.Duration) (time.Time, bool, bool) {
	u.asked++
	return u.date, true, !u.date.IsZero()
}

func newApp(es ...engines.Engine) (*App, *fakeTarget, *fakeUI) {
	t, u := &fakeTarget{loc: "/x/y.nzb"}, &fakeUI{}
	return &App{Engines: es, Target: t, UI: u, Log: logging.Discard(), Version: "test",
		Limits: Limits{MaxMissingFiles: 1, MaxMissingSegmentsPercent: 1}}, t, u
}

func TestRunFirstComplete(t *testing.T) {
	a1 := &fakeEngine{name: "A", err: engines.ErrNotFound}
	a2 := &fakeEngine{name: "B", n: post(3, 3, 2, 2)}
	a3 := &fakeEngine{name: "C", n: post(3, 3, 2, 2)}
	a, tg, u := newApp(a1, a2, a3)
	l, _ := link.Parse("nzblnk:?h=Post&t=My%20Title&p=pw%26x&g=a.b.t&d=01.12.2026")
	res, err := a.Run(context.Background(), l)
	if err != nil || res.Engine != "B" || !res.Check.Complete || res.Location != "/x/y.nzb" || a3.calls != 0 {
		t.Fatalf("%v %+v %v", err, res, u.lines)
	}
	s := string(tg.got)
	if !strings.Contains(s, `<meta type="password">pw&amp;x</meta>`) || !strings.Contains(s, `<meta type="title">My Title</meta>`) ||
		!strings.Contains(s, "nzblnk-turbo test") || tg.meta.Password != "pw&x" || tg.meta.Title != "My Title" {
		t.Fatalf("%s %+v", s, tg.meta)
	}
	if a2.q.Header != "Post" || len(a2.q.Groups) != 1 || a2.q.Date.IsZero() {
		t.Fatalf("query %+v", a2.q)
	}
}

func TestRunBest(t *testing.T) {
	// one file missing (acceptable) from A, two missing from B: A is taken, with a warning
	a, _, u := newApp(&fakeEngine{name: "A", n: post(10, 9, 2, 2)}, &fakeEngine{name: "B", n: post(10, 8, 2, 2)},
		&fakeEngine{name: "C", err: errors.New("boom")})
	res, err := a.Run(context.Background(), link.Link{Header: "Post", Title: "t"})
	if err != nil || res.Engine != "A" || res.Check.Complete || !res.Check.Acceptable {
		t.Fatalf("%v %+v", err, res)
	}
	all := strings.Join(u.lines, "\n")
	if !strings.Contains(all, "probably incomplete") || !strings.Contains(all, "C: boom") {
		t.Fatalf("%s", all)
	}
	// only NZBs beyond the limits
	a, tg, _ := newApp(&fakeEngine{name: "A", n: post(10, 5, 2, 2)})
	if _, err := a.Run(context.Background(), link.Link{Header: "Post", Title: "t"}); !errors.Is(err, ErrIncomplete) || tg.got != nil {
		t.Fatalf("%v", err)
	}
	// nothing at all
	a, _, _ = newApp(&fakeEngine{name: "A", err: engines.ErrNotFound})
	if _, err := a.Run(context.Background(), link.Link{Header: "Post"}); !errors.Is(err, ErrNothingFound) {
		t.Fatalf("%v", err)
	}
}

func TestRunTarget(t *testing.T) {
	a, tg, u := newApp(&fakeEngine{name: "A", n: post(1, 1, 1, 1)})
	tg.err = errors.New("disk full")
	tg.loc = ""
	if _, err := a.Run(context.Background(), link.Link{Header: "Post"}); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("%v", err)
	}
	// delivered with a warning
	tg.err, tg.loc = errors.New("password not in the name"), "/x.nzb"
	if res, err := a.Run(context.Background(), link.Link{Header: "Post"}); err != nil || res.Location != "/x.nzb" ||
		!strings.Contains(strings.Join(u.lines, "\n"), "WARN password not in the name") {
		t.Fatalf("%v %+v", err, res)
	}
}

func TestRunAsksDateForDirect(t *testing.T) {
	d := &fakeEngine{name: "D", err: engines.ErrNotFound, windowed: true} // a direct search
	a, _, u := newApp(&fakeEngine{name: "A", err: engines.ErrNotFound}, d)
	a.DateTimeout = time.Second
	u.date = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	// the date is asked once, before the direct search
	if _, err := a.Run(context.Background(), link.Link{Header: "Post", Groups: []string{"a.b.t"}}); !errors.Is(err, ErrNothingFound) || u.asked != 1 {
		t.Fatalf("%v asked %d", err, u.asked)
	}
	u.date = time.Time{}
	a.Run(context.Background(), link.Link{Header: "Post", Groups: []string{"a.b.t"}})
	if !strings.Contains(strings.Join(u.lines, "\n"), "No date: searching back from now") {
		t.Fatalf("%v", u.lines)
	}
	// no group: nothing to ask the date for
	u.asked = 0
	a.Run(context.Background(), link.Link{Header: "Post"})
	if u.asked != 0 {
		t.Fatalf("asked %d without a group", u.asked)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.Run(ctx, link.Link{Header: "Post", Groups: []string{"a.b.t"}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
}

func TestLogHasNoPassword(t *testing.T) {
	var m logging.Masker
	m.Add("TopSecret77")
	var buf bytes.Buffer
	a, _, _ := newApp(&fakeEngine{name: "A", n: post(1, 1, 1, 1)})
	a.Log = logging.New(&buf, &m)
	l, _ := link.Parse("nzblnk:?h=Post&p=TopSecret77")
	if _, err := a.Run(context.Background(), l); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "TopSecret77") || !strings.Contains(buf.String(), "password=true") {
		t.Fatalf("%s", buf.String())
	}
}

func TestRunWiden(t *testing.T) {
	// nothing in the window, complete in the wider one: searched twice without asking
	d := &fakeEngine{name: "D", err: engines.ErrNotFound, windowed: true, wide: post(2, 2, 2, 2)}
	a, _, u := newApp(&fakeEngine{name: "W", err: engines.ErrNotFound}, d)
	a.WidenTimeout, u.yes = time.Second, true
	l, _ := link.Parse("nzblnk:?h=Post&g=a.b.t&d=01.12.2026")
	res, err := a.Run(context.Background(), l)
	if err != nil || !res.Check.Complete || d.calls != 2 || u.confirmed != 0 || d.q.Widen != 2 {
		t.Fatalf("%v %+v calls %d asked %d %v", err, res.Check, d.calls, u.confirmed, u.lines)
	}

	// still nothing: 4 times as wide when asked for, then the user has to check the link
	d = &fakeEngine{name: "D", err: engines.ErrNotFound, windowed: true}
	a, _, u = newApp(d)
	a.WidenTimeout, u.yes = time.Second, true
	if _, err := a.Run(context.Background(), l); !errors.Is(err, ErrNothingFound) || d.calls != 3 || u.confirmed != 1 || d.q.Widen != 4 {
		t.Fatalf("%v calls %d asked %d widen %d", err, d.calls, u.confirmed, d.q.Widen)
	}

	// an incomplete post: not searched wider (its groups were read around it)
	d = &fakeEngine{name: "D", n: post(4, 2, 2, 2), windowed: true, wide: post(4, 4, 2, 2)}
	a, _, u = newApp(d)
	a.WidenTimeout, u.yes = time.Second, true
	if _, err := a.Run(context.Background(), l); !errors.Is(err, ErrIncomplete) || d.calls != 1 || u.confirmed != 0 {
		t.Fatalf("%v calls %d asked %d", err, d.calls, u.confirmed)
	}

	// the 4 times wider window declined (or no answer): two searches
	d = &fakeEngine{name: "D", err: engines.ErrNotFound, windowed: true}
	a, _, u = newApp(d)
	a.WidenTimeout = time.Second
	if _, err := a.Run(context.Background(), l); !errors.Is(err, ErrNothingFound) || d.calls != 2 || u.confirmed != 1 {
		t.Fatalf("%v calls %d", err, d.calls)
	}

	// not offered: complete elsewhere, an engine without a window, an error, or switched off
	for name, es := range map[string][]*fakeEngine{
		"complete": {{name: "D", err: engines.ErrNotFound, windowed: true}, {name: "W", n: post(2, 2, 2, 2)}},
		"web":      {{name: "W", err: engines.ErrNotFound}},
		"error":    {{name: "D", err: errors.New("no groups"), windowed: true}},
	} {
		var list []engines.Engine
		for _, e := range es {
			list = append(list, e)
		}
		a, _, u = newApp(list...)
		a.WidenTimeout, u.yes = time.Second, true
		a.Run(context.Background(), l)
		if u.confirmed != 0 {
			t.Errorf("%s: asked %v", name, u.lines)
		}
	}
	d = &fakeEngine{name: "D", err: engines.ErrNotFound, windowed: true}
	a, _, u = newApp(d)
	u.yes = true
	if a.Run(context.Background(), l); u.confirmed != 0 || d.calls != 1 {
		t.Fatalf("offered without WidenTimeout")
	}
}

func TestRunAsksDateForWindowedOnly(t *testing.T) {
	w := &fakeEngine{name: "W", err: engines.ErrNotFound}
	d := &fakeEngine{name: "D", err: engines.ErrNotFound, windowed: true}
	a, _, u := newApp(w, d)
	a.DateTimeout = time.Second
	u.date = time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)
	l, _ := link.Parse("nzblnk:?h=Post&g=a.b.t")
	a.Run(context.Background(), l)
	if u.asked != 1 || !w.q.Date.IsZero() || !d.q.Date.Equal(u.date) {
		t.Fatalf("asked %d, web %v, direct %v", u.asked, w.q.Date, d.q.Date)
	}
}

func TestRerun(t *testing.T) {
	l, _ := link.Parse("nzblnk:?h=It's%20a%20Post&t=T&p=secret&g=a.b.one,a.b.two&d=01.12.2026")
	got := Rerun(l)
	want := `nzblnk-turbo -s 'It'\''s a Post' -g alt.binaries.one -g alt.binaries.two -d 01.12.2026`
	if got != want {
		t.Fatalf("%s\n%s", got, want)
	}
	l, _ = link.Parse("nzblnk:?h=abc&g=a.b.x&d=1764547200")
	if got := Rerun(l); got != "nzblnk-turbo -s abc -g alt.binaries.x -d 1764547200" {
		t.Fatal(got)
	}
}

// TestRunPostDates: a source that found part of the post tells the later ones when it was
// posted; a link without a date then needs no date prompt.
func TestRunPostDates(t *testing.T) {
	part := post(10, 6, 2, 2) // files dated 1700000000
	web := &fakeEngine{name: "web", n: part}
	d1 := &fakeEngine{name: "D1", n: post(10, 8, 2, 2), windowed: true}
	d2 := &fakeEngine{name: "D2", n: post(10, 10, 2, 2), windowed: true}
	a, _, u := newApp(web, d1, d2)
	a.DateTimeout = time.Second
	res, err := a.Run(context.Background(), link.Link{Header: "Post", Groups: []string{"a.b.t"}})
	if err != nil || res.Engine != "D2" {
		t.Fatalf("%v %+v %v", err, res, u.lines)
	}
	at := time.Unix(1700000000, 0)
	if u.asked != 0 || !d1.q.PostFrom.Equal(at) || !d1.q.PostTo.Equal(at) || !d1.q.Date.Equal(at) || !d1.q.Exact {
		t.Fatalf("asked %d, query %+v", u.asked, d1.q)
	}
	if !d2.q.PostFrom.Equal(at) {
		t.Fatalf("second server query %+v", d2.q)
	}
	// a link with a date keeps it; only the post span is added
	day := time.Unix(1700000000, 0).Add(-30 * time.Hour).Truncate(24 * time.Hour)
	d1.calls = 0
	a.Run(context.Background(), link.Link{Header: "Post", Groups: []string{"a.b.t"}, Date: day})
	if !d1.q.Date.Equal(day) || d1.q.Exact || !d1.q.PostFrom.Equal(at) {
		t.Fatalf("dated link: %+v", d1.q)
	}
	// files years away from the date of the link (posted again later): the link's date
	// applies, no span
	old := time.Date(2016, 8, 6, 0, 0, 0, 0, time.Local)
	u.lines = nil
	a.Run(context.Background(), link.Link{Header: "Post", Groups: []string{"a.b.t"}, Date: old})
	if !d1.q.PostFrom.IsZero() || !d1.q.Date.Equal(old) || !strings.Contains(strings.Join(u.lines, "\n"), "far from the date of the link") {
		t.Fatalf("far: %+v\n%v", d1.q, u.lines)
	}
	// files spread over weeks: not one upload, no span, and a link without a date is asked
	spread := post(10, 6, 2, 2)
	for i := range spread.Files {
		spread.Files[i].Date = 1700000000 + i*10*86400
	}
	web.n = spread
	u.lines, u.asked = nil, 0
	a.Run(context.Background(), link.Link{Header: "Post", Groups: []string{"a.b.t"}})
	if !d1.q.PostFrom.IsZero() || u.asked != 1 || !strings.Contains(strings.Join(u.lines, "\n"), "not one upload") {
		t.Fatalf("spread: %+v asked %d\n%v", d1.q, u.asked, u.lines)
	}
	// nothing found before: no span
	web.n, web.err = nil, engines.ErrNotFound
	a.Run(context.Background(), link.Link{Header: "Post", Groups: []string{"a.b.t"}, Date: day})
	if !d1.q.PostFrom.IsZero() {
		t.Fatalf("span without a find: %+v", d1.q)
	}
}

// TestRunWidenAllServers: nothing found anywhere: the wider round (without asking) asks
// every windowed engine again, in order, and stops at the first complete post.
func TestRunWidenAllServers(t *testing.T) {
	web := &fakeEngine{name: "web", err: engines.ErrNotFound}
	d1 := &fakeEngine{name: "D1", err: engines.ErrNotFound, windowed: true}
	d2 := &fakeEngine{name: "D2", err: engines.ErrNotFound, windowed: true, wide: post(10, 10, 2, 2)}
	d3 := &fakeEngine{name: "D3", err: engines.ErrNotFound, windowed: true, wide: post(10, 10, 2, 2)}
	a, _, u := newApp(web, d1, d2, d3)
	a.WidenTimeout, u.yes = time.Second, true
	res, err := a.Run(context.Background(), link.Link{Header: "Post", Groups: []string{"a.b.t"}, Date: time.Now()})
	if err != nil || res.Engine != "D2" || !res.Check.Complete {
		t.Fatalf("%v %+v\n%s", err, res, strings.Join(u.lines, "\n"))
	}
	if u.confirmed != 0 || web.calls != 1 || d1.calls != 2 || d2.calls != 2 || d3.calls != 1 {
		t.Fatalf("asked %d, calls web %d D1 %d D2 %d D3 %d", u.confirmed, web.calls, d1.calls, d2.calls, d3.calls)
	}
	if d1.q.Widen != 2 || d2.q.Widen != 2 {
		t.Fatalf("widen %d %d", d1.q.Widen, d2.q.Widen)
	}
}

// postFiles makes an NZB like post, with only files from to to of the post.
func postFiles(files, from, to, segs int) *nzbparser.Nzb {
	n := post(files, to, segs, segs)
	n.Files = n.Files[from-1:]
	nzbparser.ScanNzbFile(n)
	return n
}

func TestRunMerge(t *testing.T) {
	// A knows files 1-6 of 10, B files 5-10: together the post is complete, C is not asked
	a1 := &fakeEngine{name: "A", n: postFiles(10, 1, 6, 2)}
	a2 := &fakeEngine{name: "B", n: postFiles(10, 5, 10, 2)}
	a3 := &fakeEngine{name: "C", n: post(10, 10, 2, 2)}
	a, tg, u := newApp(a1, a2, a3)
	a.Merge = true
	res, err := a.Run(context.Background(), link.Link{Header: "Post", Title: "t"})
	if err != nil || res.Engine != "A + B" || !res.Check.Complete || a3.calls != 0 {
		t.Fatalf("%v %+v %v", err, res.Check, u.lines)
	}
	if !strings.Contains(strings.Join(u.lines, "\n"), "Put together from A and B: 10/10 files") ||
		!strings.Contains(string(tg.got), "Found by A + B") {
		t.Fatalf("%v", u.lines)
	}
	if a1.n.Files.Len() != 6 || a2.n.Files.Len() != 6 {
		t.Fatal("source NZBs changed")
	}
	// off: the better one alone, and the next source is asked
	a1.calls, a3.calls = 0, 0
	a, _, _ = newApp(a1, a2, a3)
	if res, _ := a.Run(context.Background(), link.Link{Header: "Post", Title: "t"}); res.Engine != "C" || a3.calls != 1 {
		t.Fatalf("%+v", res)
	}
	// another upload (other number of parts): not put together
	a, _, u = newApp(&fakeEngine{name: "A", n: postFiles(10, 1, 9, 2)}, &fakeEngine{name: "B", n: postFiles(10, 9, 10, 3)})
	a.Merge = true
	if res, _ := a.Run(context.Background(), link.Link{Header: "Post", Title: "t"}); res.Engine != "A" || res.Check.Files != 9 {
		t.Fatalf("%+v %v", res, u.lines)
	}
}

type fakeSeen []tiles.Candidate

func (f fakeSeen) Seen(string, []string) []tiles.Candidate { return f }

// The local index tells the direct search where to read: of several posts under the name
// the one nearest the link's date, else the newest; none near the date changes nothing.
func TestRunSeen(t *testing.T) {
	d := &fakeEngine{name: "D", n: post(10, 10, 2, 2), windowed: true}
	a, _, u := newApp(d)
	old := time.Date(2016, 8, 6, 15, 14, 0, 0, time.UTC)
	newer := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	a.Seen = fakeSeen{{Time: newer, Groups: []string{"a.b.t"}}, {Time: old, Groups: []string{"a.b.t"}, SlackHours: 14}}
	a.Run(context.Background(), link.Link{Header: "Post", Groups: []string{"a.b.t"}, Date: time.Date(2016, 8, 6, 0, 0, 0, 0, time.Local)})
	if !d.q.Seen || !d.q.PostFrom.Equal(old.Add(-14*time.Hour)) || !d.q.PostTo.Equal(old.Add(14*time.Hour)) ||
		!strings.Contains(strings.Join(u.lines, "\n"), "Local index hit: posted "+old.Local().Format("02.01.2006 15:04 MST")+" ±14 h in a.b.t (2 posts") {
		t.Fatalf("%+v\n%v", d.q, u.lines)
	}
	// no date: the newest, and its time dates the link
	a.Run(context.Background(), link.Link{Header: "Post", Groups: []string{"a.b.t"}})
	if !d.q.Seen || !d.q.PostFrom.Equal(newer) || !d.q.Date.Equal(newer) || !d.q.Exact || u.asked != 0 {
		t.Fatalf("no date: %+v", d.q)
	}
	// a date far from all: the link's window
	u.lines = nil
	a.Run(context.Background(), link.Link{Header: "Post", Groups: []string{"a.b.t"}, Date: time.Date(2020, 1, 1, 0, 0, 0, 0, time.Local)})
	if d.q.Seen || !d.q.PostFrom.IsZero() || !strings.Contains(strings.Join(u.lines, "\n"), "none near the link's date") {
		t.Fatalf("far: %+v\n%v", d.q, u.lines)
	}
}

// A link with the header only: the groups come from the index; unknown to it, no date
// is asked (the direct search cannot run without a group).
func TestRunSeenNoGroups(t *testing.T) {
	d := &fakeEngine{name: "D", n: post(10, 10, 2, 2), windowed: true}
	a, _, u := newApp(d)
	at := time.Date(2026, 12, 22, 18, 51, 0, 0, time.UTC)
	a.Seen = fakeSeen{{Time: at, Groups: []string{"a.b.t", "a.b.u"}}}
	if _, err := a.Run(context.Background(), link.Link{Header: "Post"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(d.q.Groups, []string{"a.b.t", "a.b.u"}) || !d.q.Date.Equal(at) || u.asked != 0 ||
		!strings.Contains(strings.Join(u.lines, "\n"), "the link names no group: searching there") {
		t.Fatalf("%+v\n%v", d.q, u.lines)
	}
	a.Seen = fakeSeen{}
	d.q = engines.Query{}
	a.Run(context.Background(), link.Link{Header: "Post"})
	if u.asked != 0 || len(d.q.Groups) != 0 {
		t.Fatalf("not in the index: asked %d, %+v", u.asked, d.q)
	}
}

// spanEngine reports where it found the post, like the direct search.
type spanEngine struct{ fakeEngine }

func (s *spanEngine) Search(ctx context.Context, q engines.Query) (*nzbparser.Nzb, error) {
	if q.Span != nil {
		q.Span("a.b.t", 999, 1) // first round
		q.Span("a.b.t", 1500, 40)
	}
	return s.fakeEngine.Search(ctx, q)
}

type statsSink struct{ got []stats.Record }

func (s *statsSink) Add(r stats.Record) error { s.got = append(s.got, r); return nil }

// TestRunStats: every request is recorded: the sources asked with their results, the post
// and where the direct search found it.
func TestRunStats(t *testing.T) {
	web := &fakeEngine{name: "web", err: engines.ErrNotFound}
	d := &spanEngine{fakeEngine{name: "D", n: post(3, 3, 2, 2), windowed: true}}
	a, _, _ := newApp(web, d)
	sink := &statsSink{}
	a.Stats = sink
	l, _ := link.Parse("nzblnk:?h=Post&t=T&g=a.b.t&d=01.12.2026")
	if _, err := a.Run(context.Background(), l); err != nil {
		t.Fatal(err)
	}
	if len(sink.got) != 1 {
		t.Fatalf("%d records", len(sink.got))
	}
	r := sink.got[0]
	if r.Header != "Post" || r.LinkDate != "2026-12-01" || r.Outcome != "complete" || r.Engine != "D" ||
		len(r.Sources) != 2 || r.Sources[0].Result != "nothing found" || r.Sources[1].Result != "3/3 files" ||
		len(r.Spans) != 1 || r.Spans[0].Articles != 1500 || r.Files != 3 {
		t.Fatalf("%+v", r)
	}
	// nothing anywhere: recorded too
	a, _, _ = newApp(&fakeEngine{name: "web", err: engines.ErrNotFound})
	a.Stats = sink
	if _, err := a.Run(context.Background(), l); !errors.Is(err, ErrNothingFound) || sink.got[1].Outcome != "nothing" {
		t.Fatalf("%v %+v", err, sink.got[1])
	}
}

// parPost: a post of 2 files: a.rar of 1,000 segments (missing of them left out) and a PAR2
// volume of par segments.
func parPost(missing, par int) *nzbparser.Nzb {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?><nzb xmlns="http://www.newzbin.com/DTD/2003/nzb">`)
	for f, c := range []struct {
		name      string
		segs, got int
	}{{"a.rar", 1000, 1000 - missing}, {"a.vol00+20.par2", par, par}} {
		fmt.Fprintf(&b, `<file poster="p" date="1700000000" subject="Post [%d/2] - &quot;%s&quot; yEnc (1/%d)"><groups><group>a.b.t</group></groups><segments>`, f+1, c.name, c.segs)
		for s := 1; s <= c.got; s++ {
			fmt.Fprintf(&b, `<segment bytes="10" number="%d">%d-%d@x</segment>`, s, f, s)
		}
		b.WriteString(`</segments></file>`)
	}
	b.WriteString(`</nzb>`)
	n, err := nzbparser.ParseString(b.String())
	if err != nil {
		panic(err)
	}
	return n
}

// TestRunRepairable: a post PAR2 repairs ends the search like a complete one (the next
// engine is not asked, no "incomplete" warning, an info line says why); with the limit 0
// the search goes on.
func TestRunRepairable(t *testing.T) {
	l, _ := link.Parse("nzblnk:?h=Post&t=T&g=a.b.t&d=01.12.2026")
	a1, a2 := &fakeEngine{name: "A", n: parPost(3, 20)}, &fakeEngine{name: "B", err: engines.ErrNotFound}
	a, tg, u := newApp(a1, a2)
	a.Limits.EnoughMissingPercent = 0.5
	res, err := a.Run(context.Background(), l)
	lines := strings.Join(u.lines, "\n")
	if err != nil || !res.Check.Repairable || res.Check.Missing != 3 || res.Check.Recovery != 20 || a2.calls != 0 || tg.got == nil {
		t.Fatalf("%v %+v %d\n%s", err, res.Check, a2.calls, lines)
	}
	if !strings.Contains(lines, "INFO Only 3 of 1020 segments missing") || strings.Contains(lines, "probably incomplete") {
		t.Fatalf("%s", lines)
	}
	// too little PAR2 data, or switched off: the next engine is asked
	for _, c := range []struct {
		par    int
		enough float64
	}{{6, 0.5}, {20, 0}} {
		a1, a2 = &fakeEngine{name: "A", n: parPost(3, c.par)}, &fakeEngine{name: "B", err: engines.ErrNotFound}
		a, _, u = newApp(a1, a2)
		a.Limits.EnoughMissingPercent = c.enough
		if res, _ := a.Run(context.Background(), l); res.Check.Repairable || a2.calls != 1 {
			t.Fatalf("%+v: %+v %d %v", c, res.Check, a2.calls, u.lines)
		}
	}
}
