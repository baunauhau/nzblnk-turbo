package engines

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/pool"
	"github.com/baunauhau/nzblnk-turbo/internal/testkit"
)

const testNZB = `<?xml version="1.0" encoding="UTF-8"?>
<nzb xmlns="http://www.newzbin.com/DTD/2003/nzb">
 <file poster="p@example.com" date="1700000000" subject="Test Post [1/1] - &quot;a.rar&quot; yEnc (1/1)">
  <groups><group>alt.binaries.test</group></groups>
  <segments><segment bytes="100" number="1">a1@example</segment></segments>
 </file>
</nzb>`

// fakeWeb serves a search page and an NZB; ua collects the user agents seen.
func fakeWeb(t *testing.T, search string, ua *[]string) *httptest.Server {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*ua = append(*ua, r.UserAgent())
		switch {
		case strings.Contains(r.URL.Path, "search"):
			if !strings.Contains(r.URL.RawQuery, "q=Test+Post") {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			fmt.Fprint(w, search)
		case strings.Contains(r.URL.Path, "download") || r.URL.Path == "/nzb":
			fmt.Fprint(w, testNZB)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func TestWebEngines(t *testing.T) {
	for _, tc := range []struct {
		e      Engine
		found  string
		absent string
	}{
		{NZBIndex(), `{"data":{"content":[{"id":"abc-1"}]}}`, `{"data":{"content":[]}}`},
		{NZBIndex(), `{"data":{"content":[{"id":12345}]}}`, `{"data":{"content":[{"id":null}]}}`},
		{Binsearch(), `<a href="/details/xyz9">x</a>`, `<html>nothing</html>`},
	} {
		var ua []string
		w := tc.e.(*web)
		w.base = fakeWeb(t, tc.found, &ua).URL
		n, err := w.Search(context.Background(), Query{Header: "Test Post"})
		if err != nil || n.Files.Len() != 1 || ua[0] != UserAgent {
			t.Fatalf("%s: %v %v", w.Name(), err, ua)
		}
		w.base = fakeWeb(t, tc.absent, &ua).URL
		if _, err := w.Search(context.Background(), Query{Header: "Test Post"}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: want ErrNotFound, got %v", w.Name(), err)
		}
	}
	// unexpected answer shapes (an error object, wrong types, an error page) never panic;
	// an id that is not a number or a plain string is not used
	id := NZBIndex().(*web).id
	for _, b := range []string{``, `null`, `[]`, `{}`, `{"error":"rate limited"}`, `{"data":null}`, `{"data":[]}`,
		`{"data":{"content":{}}}`, `{"data":{"content":[null]}}`, `{"data":{"content":[{"id":{}}]}}`,
		`{"data":{"content":[{"id":[1]}]}}`, `{"data":{"content":[{"id":"a/../b"}]}}`, `<html>502 Bad Gateway</html>`} {
		if v, err := id([]byte(b)); err == nil {
			t.Fatalf("NZBIndex %s: id %q accepted", b, v)
		}
	}
	if v, err := Binsearch().(*web).id([]byte(`href="/details/a&b=c"`)); err != nil || v != "a%26b%3Dc" {
		t.Fatalf("Binsearch id not escaped: %q %v", v, err)
	}

	// a broken search page, a server error, an empty NZB
	w := NZBIndex().(*web)
	var ua []string
	w.base = fakeWeb(t, `not json`, &ua).URL
	if _, err := w.Search(context.Background(), Query{Header: "Test Post"}); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("broken JSON: %v", err)
	}
	if _, err := w.Search(context.Background(), Query{Header: "other"}); err == nil || !strings.Contains(err.Error(), "400") {
		t.Fatalf("server error: %v", err)
	}
	empty := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "search") {
			fmt.Fprint(rw, `{"data":{"content":[{"id":"1"}]}}`)
			return
		}
		fmt.Fprint(rw, `<?xml version="1.0"?><nzb xmlns="http://www.newzbin.com/DTD/2003/nzb"></nzb>`)
	}))
	defer empty.Close()
	w.base = empty.URL
	if _, err := w.Search(context.Background(), Query{Header: "Test Post"}); err == nil {
		t.Fatal("empty NZB accepted")
	}
}

// TestWebSlowDownload: an NZB that takes longer than the first-answer limit in all still
// arrives while data keeps coming; one that stops is cut after the idle time.
func TestWebSlowDownload(t *testing.T) {
	pause := 0 * time.Millisecond
	s := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "search") {
			fmt.Fprint(rw, `{"data":{"content":[{"id":"1"}]}}`)
			return
		}
		f := rw.(http.Flusher)
		half := len(testNZB) / 2
		for i := 0; i < half; i += 5 { // the first half in small pieces, longer than the limits
			fmt.Fprint(rw, testNZB[i:min(i+5, half)])
			f.Flush()
			time.Sleep(20 * time.Millisecond)
		}
		time.Sleep(pause)
		fmt.Fprint(rw, testNZB[half:])
	}))
	defer s.Close()
	w := NZBIndex().(*web)
	w.base, w.timeout, w.idle = s.URL, 200*time.Millisecond, 200*time.Millisecond
	t0 := time.Now()
	if n, err := w.Search(context.Background(), Query{Header: "Test Post"}); err != nil || n.Files.Len() != 1 {
		t.Fatalf("slow but steady download: %v", err)
	}
	if d := time.Since(t0); d < 500*time.Millisecond {
		t.Fatalf("the steady download took only %s: not longer than the limits", d)
	}
	pause = 600 * time.Millisecond
	t0 = time.Now()
	_, err := w.Search(context.Background(), Query{Header: "Test Post"})
	if err == nil || !strings.Contains(err.Error(), "no data for") {
		t.Fatalf("stalled download: %v", err)
	}
	if d := time.Since(t0); d > 4*time.Second {
		t.Fatalf("stalled download cut after %s", d)
	}
}

func TestWindow(t *testing.T) {
	now := time.Date(2026, 12, 21, 15, 0, 0, 0, time.UTC)
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	from, to, c := Window(Query{Date: day}, 12, 6, 72, now)
	if !from.Equal(day.Add(-12*time.Hour)) || !to.Equal(day.Add(28*time.Hour)) || !c.Equal(day.Add(DayStart)) {
		t.Fatalf("day: %v %v %v", from, to, c)
	}
	// a day: DayAfter grows with the widening, at most fwd
	if _, to, _ = Window(Query{Date: day, Widen: 2}, 24, 12, 72, now); !to.Equal(day.Add(32 * time.Hour)) {
		t.Fatalf("day widened: %v", to)
	}
	if _, to, _ = Window(Query{Date: day}, 24, 2, 72, now); !to.Equal(day.Add(26 * time.Hour)) {
		t.Fatalf("day, fwd 2: %v", to)
	}
	from, to, c = Window(Query{Date: day, Exact: true}, 12, 6, 72, now)
	if !from.Equal(day.Add(-12*time.Hour)) || !to.Equal(day.Add(6*time.Hour)) || !c.Equal(day) {
		t.Fatalf("exact: %v %v %v", from, to, c)
	}
	from, to, c = Window(Query{}, 12, 6, 72, now)
	if !from.Equal(now.Add(-72*time.Hour)) || !to.Equal(now) || !c.Equal(now) {
		t.Fatalf("no date: %v %v %v", from, to, c)
	}
	// an earlier source found files of the post: only around them, unless widened
	pf, pt := day.Add(30*time.Hour), day.Add(33*time.Hour)
	q := Query{Date: day, PostFrom: pf, PostTo: pt}
	from, to, c = Window(q, 12, 6, 72, now)
	if !from.Equal(pf.Add(-PostMargin)) || !to.Equal(pt.Add(PostMargin)) || !c.Equal(pf) {
		t.Fatalf("post: %v %v %v", from, to, c)
	}
	q.Widen = 2
	if from, _, _ = Window(q, 24, 12, 72, now); !from.Equal(day.Add(-24 * time.Hour)) {
		t.Fatalf("widened: %v", from)
	}
}

func TestDirect(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	g := testkit.Group{Name: "alt.binaries.test", First: 1, Last: 100_000, Article: func(n int) testkit.Article {
		a := testkit.DefaultArticle(n)
		a.Date = base.Add(time.Duration(n) * 10 * time.Second)
		if n >= 50_000 && n < 50_004 {
			a.Subject = fmt.Sprintf(`Direct Post [%d/2] - "d%d.rar" yEnc (%d/2)`, (n-50_000)/2+1, (n-50_000)/2+1, (n-50_000)%2+1)
			a.MessageID = fmt.Sprintf("<d%d@testkit>", n)
		}
		return a
	}}
	s := testkit.Start(t, testkit.Options{Groups: []testkit.Group{g}, MaxConns: 8, Faults: testkit.Faults{Compress4K: true}})
	p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr(), Compress: true}, MaxConns: 8})
	defer p.Close()
	d := &Direct{Pool: p, Workers: 8, Hours: 24, Forward: 24, NoDate: 72}
	var msgs []string
	q := Query{Header: "Direct Post", Groups: []string{g.Name}, Date: base.Add(500_000 * time.Second), Exact: true,
		Progress: func(m string) { msgs = append(msgs, m) }}
	n, err := d.Search(context.Background(), q)
	if err != nil || n.Files.Len() != 2 || n.Segments != 4 || len(msgs) == 0 {
		t.Fatalf("%v %+v %v", err, n, msgs)
	}
	q.Header = "Not There"
	if _, err := d.Search(context.Background(), q); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	q.Groups = nil
	if _, err := d.Search(context.Background(), q); !errors.Is(err, ErrNoGroups) {
		t.Fatalf("want ErrNoGroups, got %v", err)
	}
	if d.Name() == "" {
		t.Fatal("no name")
	}
}

// A wider search reads only the new part and still builds the whole post from the hits
// of the first one.
func TestDirectWiden(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	g := testkit.Group{Name: "alt.binaries.test", First: 1, Last: 100_000, Article: func(n int) testkit.Article {
		a := testkit.DefaultArticle(n)
		a.Date = base.Add(time.Duration(n) * 10 * time.Second)
		// file 1 next to the date, file 2 about 2.8 hours later: outside +-2 h, inside +-4 h
		if f := map[int]int{50_000: 1, 50_001: 1, 51_000: 2, 51_001: 2}[n]; f > 0 {
			a.Subject = fmt.Sprintf(`Wide Post [%d/2] - "w%d.rar" yEnc (%d/2)`, f, f, n%2+1)
			a.MessageID = fmt.Sprintf("<w%d@testkit>", n)
		}
		return a
	}}
	s := testkit.Start(t, testkit.Options{Groups: []testkit.Group{g}, MaxConns: 8})
	p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr()}, MaxConns: 8})
	defer p.Close()
	d := &Direct{Pool: p, Workers: 8, Hours: 2, Forward: 2, NoDate: 72, DateMinSpan: 500}
	var msgs []string
	q := Query{Header: "Wide Post", Groups: []string{g.Name}, Date: base.Add(500_000 * time.Second), Exact: true,
		Progress: func(m string) { msgs = append(msgs, m) }}
	n, err := d.Search(context.Background(), q)
	if err != nil || n.Files.Len() != 1 {
		t.Fatalf("first search: %v %+v", err, n)
	}
	msgs = nil
	q.Widen = 2
	n, err = d.Search(context.Background(), q)
	if err != nil || n.Files.Len() != 2 || n.Segments != 4 {
		t.Fatalf("wider search: %v %+v %v", err, n, msgs)
	}
	if !strings.Contains(strings.Join(msgs, "\n"), "were read before: only the rest") {
		t.Fatalf("the wider search read everything again: %v", msgs)
	}
}

// TestEasynews: search with the login, one post chosen by group and date, its files sent
// to dl-nzb as nzb-monkey-go did.
func TestEasynews(t *testing.T) {
	day := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	row := func(hash, set, group, name string, at time.Time) string {
		subj := fmt.Sprintf(`Test Post [1/1] - &quot;%s.rar&quot; yEnc (1/9)`, name)
		if set == "near" {
			subj = fmt.Sprintf(`Test Post [%d/2] - &quot;%s.rar&quot; yEnc (1/9)`, map[string]int{"b": 1, "c": 2}[name], name)
		}
		return fmt.Sprintf(`{"0":%q,"6":%q,"9":%q,"10":%q,"11":".rar","19":%q,"sig":"s-%s","ts":%d}`, hash, subj, group, name, set, hash, at.Unix())
	}
	answer := `{"data":[` + strings.Join([]string{
		row("h1", "newer", "alt.binaries.test", "a", day.Add(72*time.Hour)), // newest, other day
		row("h2", "near", "alt.binaries.test", "b", day.Add(13*time.Hour)),  // the day of the link
		row("h3", "near", "alt.binaries.test", "c", day.Add(13*time.Hour)),
		row("h4", "elsewhere", "alt.binaries.other", "d", day.Add(12*time.Hour)), // closest, other group
		`{"0":"","19":"","sig":""}`,
	}, ",") + `]}`
	var query string
	var form map[string][]string
	var auth []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, _ := r.BasicAuth()
		auth = append(auth, u+":"+p)
		if u != "enuser" || p != "enpass" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/2.0/search/solr-search/":
			query = r.URL.RawQuery
			fmt.Fprint(w, answer)
		case "/2.0/api/dl-nzb":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Errorf("form: %v", err)
			}
			form = r.MultipartForm.Value
			// the NZB has the time of the download as date (seen for a post of 2021)
			fmt.Fprint(w, strings.Replace(testNZB, `date="1700000000"`, `date="1798303877"`, 1))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer s.Close()
	e := NewEasynews("enuser", "enpass", false, false)
	e.base = s.URL
	n, err := e.Search(context.Background(), Query{Header: "Test Post", Groups: []string{"alt.binaries.test"}, Date: day})
	if err != nil || n.Files.Len() != 1 {
		t.Fatalf("%v %v", n, err)
	}
	if got := time.Unix(int64(n.Files[0].Date), 0); !got.Equal(day.Add(13 * time.Hour)) { // the time of the search answer
		t.Fatalf("date %s", got)
	}
	if !strings.Contains(query, "gps=Test+Post") || !strings.Contains(query, "s1=dtime") {
		t.Fatalf("query %s", query)
	}
	if form["autoNZB"][0] != "1" || form["0&sig=s-h2"][0] != "h2|Yg:LnJhcg" || form["1&sig=s-h3"][0] != "h3|Yw:LnJhcg" || len(form) != 3 {
		t.Fatalf("form %v", form)
	}
	// no date: the newest; with oldest_result the oldest (in the groups of the link)
	if _, err := e.Search(context.Background(), Query{Header: "Test Post", Groups: []string{"alt.binaries.test"}}); err != nil ||
		form["0&sig=s-h1"] == nil {
		t.Fatalf("newest: %v %v", form, err)
	}
	e.Oldest = true
	if _, err := e.Search(context.Background(), Query{Header: "Test Post", Groups: []string{"alt.binaries.test"}}); err != nil ||
		form["0&sig=s-h2"] == nil {
		t.Fatalf("oldest: %v %v", form, err)
	}
	// none in the groups of the link: closest to the date of all
	e.Oldest, e.SubjectOnly = false, true
	if _, err := e.Search(context.Background(), Query{Header: "Test Post", Groups: []string{"alt.binaries.none"}, Date: day}); err != nil ||
		form["0&sig=s-h4"] == nil || !strings.Contains(query, "sbj=Test+Post") {
		t.Fatalf("other group: %v %s %v", form, query, err)
	}
	// a part of a post close to the date loses against the whole post
	answer = `{"data":[` + strings.Join([]string{
		`{"0":"p1","6":"Big [3/40] - &quot;x.rar&quot; yEnc (1/9)","9":"alt.binaries.test","19":"part","sig":"s-p1","ts":` + fmt.Sprint(day.Add(12*time.Hour).Unix()) + `}`,
		`{"0":"w1","6":"Big [1/2] - &quot;y.rar&quot; yEnc (1/9)","9":"alt.binaries.test","19":"whole","sig":"s-w1","ts":` + fmt.Sprint(day.Add(-40*time.Hour).Unix()) + `}`,
		`{"0":"w2","6":"Big [2/2] - &quot;y.par2&quot; yEnc (1/9)","9":"alt.binaries.test","19":"whole","sig":"s-w2","ts":` + fmt.Sprint(day.Add(-40*time.Hour).Unix()) + `}`,
	}, ",") + `]}`
	if _, err := e.Search(context.Background(), Query{Header: "Big", Groups: []string{"alt.binaries.test"}, Date: day}); err != nil ||
		form["0&sig=s-w1"] == nil || len(form) != 3 {
		t.Fatalf("whole post: %v %v", form, err)
	}
	answer = `{"data":[]}`
	if _, err := e.Search(context.Background(), Query{Header: "x"}); err != ErrNotFound {
		t.Fatalf("empty: %v", err)
	}
	e.Pass = "wrong"
	if _, err := e.Search(context.Background(), Query{Header: "x"}); err == nil || !strings.Contains(err.Error(), "check username and password in [easynews]") {
		t.Fatalf("login: %v", err)
	}
}

// TestDirectNotKept: a window that reaches back to the group's first article says so:
// the server keeps nothing older there; one that covers the whole group says that too.
func TestDirectNotKept(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	g := testkit.Group{Name: "alt.binaries.test", First: 1, Last: 100_000, Article: func(n int) testkit.Article {
		a := testkit.DefaultArticle(n)
		a.Date = base.Add(time.Duration(n) * 10 * time.Second) // 11.6 days
		return a
	}}
	s := testkit.Start(t, testkit.Options{Groups: []testkit.Group{g}, MaxConns: 8})
	p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr()}, MaxConns: 8})
	defer p.Close()
	d := &Direct{Pool: p, Workers: 8, Hours: 48, Forward: 24, NoDate: 72, DateMinSpan: 500}
	q := Query{Header: "Older Post", Groups: []string{g.Name}, Date: base.Add(-24 * time.Hour), Exact: true}
	_, err := d.Search(context.Background(), q)
	var nk *NotKept
	if !errors.Is(err, ErrNotFound) || !errors.As(err, &nk) || nk.Whole || len(nk.Oldest) != 1 ||
		nk.Oldest[0].Sub(base).Abs() > 2*time.Hour {
		t.Fatalf("%v %+v", err, nk)
	}
	if !strings.Contains(nk.Text(), "only from about 01.12.2026 on") {
		t.Fatal(nk.Text())
	}
	d.Hours, d.Forward = 24*30, 24*30 // the whole group
	if _, err = d.Search(context.Background(), q); !errors.As(err, &nk) || !nk.Whole {
		t.Fatalf("%v %+v", err, nk)
	}
	q.Date = base.Add(5 * 24 * time.Hour) // in the middle: nothing to say
	d.Hours, d.Forward = 24, 24
	if _, err = d.Search(context.Background(), q); !errors.Is(err, ErrNotFound) || errors.As(err, &nk) {
		t.Fatalf("%v", err)
	}
}

// TestWindowSeenExact: from a minute of the local index the window is SeenBefore before it
// and PostMargin after it.
func TestWindowSeenExact(t *testing.T) {
	at := time.Date(2026, 12, 6, 18, 26, 0, 0, time.UTC)
	q := Query{Date: at, Exact: true, PostFrom: at, PostTo: at, Seen: true}
	from, to, c := Window(q, 30, 12, 72, at.Add(24*time.Hour))
	if !from.Equal(at.Add(-SeenBefore)) || !to.Equal(at.Add(PostMargin)) || !c.Equal(at) || !q.seenExact() {
		t.Fatalf("%v %v %v", from, to, c)
	}
	// a search's estimate (44 min either way): as exact, centred on the minute
	q.PostFrom, q.PostTo = at.Add(-44*time.Minute), at.Add(44*time.Minute)
	from, to, c = Window(q, 30, 12, 72, at.Add(24*time.Hour))
	if !from.Equal(at.Add(-44*time.Minute-SeenBefore)) || !to.Equal(at.Add(44*time.Minute+PostMargin)) || !c.Equal(at) || !q.seenExact() {
		t.Fatalf("slack 44 min: %v %v %v", from, to, c)
	}
	q.PostFrom, q.PostTo = at, at.Add(3*time.Hour) // with more slack: as before
	if from, _, _ = Window(q, 30, 12, 72, at.Add(24*time.Hour)); !from.Equal(at.Add(-PostMargin)) || q.seenExact() {
		t.Fatalf("%v", from)
	}
}

// TestNarrowed: the note says how much the local index narrowed the window, against the
// link's own window (or the window back from now, when the date came from the index).
func TestNarrowed(t *testing.T) {
	at := time.Date(2026, 12, 19, 20, 5, 0, 0, time.UTC)
	now := at.Add(10 * 24 * time.Hour)
	q := Query{Date: at, Exact: true, PostFrom: at, PostTo: at, Seen: true}
	from, to, _ := Window(q, 72, 72, 72, now)
	got := narrowed(q, from, to, 72, 72, 72, now)
	if !strings.HasPrefix(got, "Local index hit: time window reduced to 7 h (") || !strings.HasSuffix(got, "instead of 144 h around the link's date") {
		t.Fatal(got)
	}
	q.DateFound = true
	if got := narrowed(q, from, to, 72, 72, 48, now); !strings.HasSuffix(got, "instead of 48 h back from now (the link has no date)") {
		t.Fatal(got)
	}
	q.Seen, q.DateFound = false, false
	if got := narrowed(q, from, to, 72, 72, 72, now); !strings.HasPrefix(got, "Files found before: ") {
		t.Fatal(got)
	}
}
