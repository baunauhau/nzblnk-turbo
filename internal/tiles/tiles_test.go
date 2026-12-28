package tiles

import (
	"context"
	"fmt"
	"github.com/Tensai75/nzbparser"

	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/search"
)

func TestEncodeDecode(t *testing.T) {
	h := index.NameHashes("Garden.Photos.2016")[0]
	s := Shard{Header: Header{Group: "alt.binaries.test", Month: "2016-08", HashBits: MaxHashBits, Days: 1 << 7,
		Source: "crawl"},
		Records: []Record{{Hash: h, Minute: 300}, {Hash: 1 << 40, Minute: 2}, {Hash: h, Minute: 300}}}
	data, err := Encode(s)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	if got.Group != s.Group || got.Days != s.Days || len(got.Records) != 2 {
		t.Fatalf("%+v", got)
	}
	if m := got.Find(h); len(m) != 1 || m[0] != 300 {
		t.Fatalf("find %v", m)
	}
	if m := got.Find(h ^ 1); len(m) != 0 { // all 64 bits count
		t.Fatalf("wrong name found: %v", m)
	}
	if _, err := Decode(data[:len(data)-3]); err == nil {
		t.Fatal("truncated accepted")
	}
	if _, err := Encode(Shard{Header: Header{Group: "g", Month: "2016-13", HashBits: 64}}); err == nil {
		t.Fatal("bad month accepted")
	}
	if DayCount(AllDays("2016-02")) != 29 || DayCount(AllDays("2015-02")) != 28 || Days("2016-08") != 31 || ID(data) == ID(append(data, 0)) {
		t.Fatal("lanes or id")
	}
}

func TestStoreLookup(t *testing.T) {
	st := NewStore(t.TempDir())
	h := index.NameHashes("Garden.Photos.2016")[0]
	for _, sh := range []Shard{
		{Header: Header{Group: "alt.binaries.test", Month: "2016-08", HashBits: 64, Days: AllDays("2016-08"), Source: "crawl"},
			Records: []Record{{Hash: h, Minute: 60 * 24 * 5}}},
		{Header: Header{Group: "alt.binaries.other", Month: "2017-01", HashBits: 32, Source: ImportSource, SlackHours: 3},
			Records: []Record{{Hash: h, Minute: 10}, {Hash: 5 << 32, Minute: 1}}},
	} {
		if _, err := st.Put(sh); err != nil {
			t.Fatal(err)
		}
	}
	hits, err := st.Lookup("Garden.Photos.2016")
	if err != nil || len(hits) != 2 {
		t.Fatalf("%v %v", hits, err)
	}
	if hits[0].Group != "alt.binaries.test" || !hits[0].Time.Equal(time.Date(2016, 8, 6, 0, 0, 0, 0, time.UTC)) || hits[0].HashBits != 64 {
		t.Fatalf("%+v", hits[0])
	}
	if hits[1].SlackHours != 3 || hits[1].HashBits != 32 {
		t.Fatalf("%+v", hits[1])
	}
	if hits, _ := st.Lookup("Garden.Photos.2016", "alt.binaries.other"); len(hits) != 1 {
		t.Fatalf("by group: %v", hits)
	}
	if hits, _ := st.Lookup("Something.Else"); len(hits) != 0 {
		t.Fatalf("%v", hits)
	}
	ts, _ := st.Tiles()
	if len(ts) != 2 || ts[0].Group != "alt.binaries.other" || !ts[0].Imported || ts[1].Days != AllDays("2016-08") || ts[1].Records != 1 {
		t.Fatalf("%+v", ts)
	}
	if n, _ := st.RemoveSource(ImportSource); n != 1 {
		t.Fatalf("removed %d", n)
	}
	if _, err := st.Put(Shard{Header: Header{Group: "../x", Month: "2016-08", HashBits: 64}}); err == nil {
		t.Fatal("bad group accepted")
	}
}

// fakeCache writes a header index (as nzblnk-turbo's search does) and date points.
func fakeCache(t *testing.T) string {
	dir := t.TempDir()
	hx := index.NewHeaderIndex(filepath.Join(dir, "headers"), "news.example.com", 0)
	add, flush := hx.Collect("alt.binaries.test")
	// a post seen twice around article 15,000,000, one name seen once (not kept), one far
	// from any date point (not dated)
	add(15_000_000, []byte(`Garden.Photos.2016 [1/2] - "garden.photos.2016.part1.rar" yEnc (1/9)`))
	add(15_000_100, []byte(`Garden.Photos.2016 [2/2] - "garden.photos.2016.part2.rar" yEnc (1/9)`))
	add(15_000_200, []byte(`Lonely [1/1] - "lonely.bin" yEnc (1/1)`))
	add(90_000_000, []byte(`Far.Away [1/2] - "far.away.part1.rar" yEnc (1/9)`))
	add(90_000_100, []byte(`Far.Away [2/2] - "far.away.part2.rar" yEnc (1/9)`))
	if err := flush(); err != nil {
		t.Fatal(err)
	}
	dc := index.NewDateCache(filepath.Join(dir, "dates"), "news.example.com")
	d := func(y, m, day int) time.Time { return time.Date(y, time.Month(m), day, 0, 0, 0, 0, time.UTC) }
	dc.Add("alt.binaries.test", []search.DatePoint{
		{Article: 10_000_000, Date: d(2016, 8, 1)}, {Article: 20_000_000, Date: d(2016, 8, 3)},
		{Article: 21_000_000, Date: d(2016, 10, 1)}, {Article: 200_000_000, Date: d(2020, 1, 1)},
	})
	return dir
}

func TestImportCache(t *testing.T) {
	cache := fakeCache(t)
	st := NewStore(filepath.Join(cache, "tiles"))
	rep, err := ImportCache(cache, st)
	if err != nil {
		t.Fatal(err)
	}
	// Garden.Photos.2016 has two names (header and file base, same text: one), Far.Away
	// lies between points 3 years apart: not dated
	if rep.Servers != 1 || rep.Groups != 1 || rep.Names == 0 || rep.Undated == 0 || rep.Shards != 1 {
		t.Fatalf("%+v", rep)
	}
	hits, _ := st.Lookup("Garden.Photos.2016")
	if len(hits) == 0 || hits[0].Group != "alt.binaries.test" || hits[0].SlackHours != 24 {
		t.Fatalf("%+v", hits)
	}
	// halfway between 1 and 3 August
	if want := time.Date(2016, 8, 2, 0, 0, 0, 0, time.UTC); hits[0].Time.Sub(want).Abs() > 5*time.Minute {
		t.Fatalf("time %s", hits[0].Time)
	}
	// again: replaced, not doubled
	if _, err := ImportCache(cache, st); err != nil {
		t.Fatal(err)
	}
	if ts, _ := st.Tiles(); len(ts) != 1 || ts[0].Shards != 1 {
		t.Fatalf("%+v", ts)
	}
	if _, err := ImportCache(t.TempDir(), st); err != nil {
		t.Fatalf("empty cache: %v", err)
	}
}

func TestViewAndHandler(t *testing.T) {
	cache := fakeCache(t)
	st := NewStore(filepath.Join(cache, "tiles"))
	if _, err := ImportCache(cache, st); err != nil {
		t.Fatal(err)
	}
	v, err := BuildView(st, cache, 10, time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC), nil)
	if err != nil {
		t.Fatal(err)
	}
	if v.Months != 18*12 || len(v.Groups) != 1 {
		t.Fatalf("%d months, %d groups", v.Months, len(v.Groups))
	}
	g := v.Groups[0]
	aug16 := (2016-2009)*12 + 7
	if !g.Imported[aug16] || g.Records[aug16] == 0 || g.Articles[aug16] < 10_000_000 || g.Rough[aug16] == false {
		t.Fatalf("aug 2016: imported %v records %d articles %.0f rough %v", g.Imported[aug16], g.Records[aug16], g.Articles[aug16], g.Rough[aug16])
	}
	if g.Articles[0] != 0 {
		t.Fatal("volume before the first point")
	}
	// the days of the imported names: only those with a name
	st.Put(Shard{Header: Header{Group: g.Name, Month: "2016-09", HashBits: 64, Source: SearchSource},
		Records: []Record{{Hash: 1, Minute: 4*24*60 + 5}, {Hash: 2, Minute: 9*24*60 + 100}}})
	v3, _ := BuildView(st, cache, 10, time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC), nil)
	if nd := v3.Groups[0].NameDays[aug16+1]; nd != 1<<4|1<<9 {
		t.Fatalf("name days of sep 2016: %b", nd)
	}
	// a day with date points in some slots (live ones here): 1:00 and 22:00 UTC
	live := map[string][]search.DatePoint{g.Name: {
		{Article: 1, Date: time.Date(2016, 8, 3, 1, 0, 0, 0, time.UTC)}, {Article: 2, Date: time.Date(2016, 8, 3, 22, 0, 0, 0, time.UTC)}}}
	v2, _ := BuildView(st, cache, 10, time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC), live)
	if g := v2.Groups[0]; g.DatedSome[aug16]&(1<<2) == 0 || g.Dated[aug16]&(1<<2) != 0 {
		t.Fatalf("dated days of aug 2016: some %b all %b", g.DatedSome[aug16], g.DatedSome[aug16])
	}
	srv := httptest.NewServer(Handler(st, cache, nil, nil))
	defer srv.Close()
	get := func(p string) string {
		r, err := http.Get(srv.URL + p)
		if err != nil || r.StatusCode != 200 {
			t.Fatalf("%s: %v %v", p, err, r)
		}
		defer r.Body.Close()
		var b strings.Builder
		buf := make([]byte, 1<<16)
		for {
			n, err := r.Body.Read(buf)
			b.Write(buf[:n])
			if err != nil {
				break
			}
		}
		return b.String()
	}
	if !strings.Contains(get("/"), "<title>nzblnk GUI</title>") {
		t.Fatal("page")
	}
	var hits []LookupResult
	if err := json.Unmarshal([]byte(get("/api/lookup?h=Garden.Photos.2016")), &hits); err != nil || len(hits) == 0 || !hits[0].Weak || !strings.HasPrefix(hits[0].Link, "nzblnk:?t=Garden.Photos.2016&h=Garden.Photos.2016&g=alt.binaries.test&d=") {
		t.Fatalf("%v %v", hits, err)
	}
	var vv View
	if err := json.Unmarshal([]byte(get("/api/view")), &vv); err != nil || len(vv.Groups) != 1 {
		t.Fatalf("%v", err)
	}
}

// A post handed over is kept to the minute in its groups; files spread over weeks are not.
func TestStoreFound(t *testing.T) {
	st := NewStore(t.TempDir())
	at := time.Date(2016, 8, 6, 15, 14, 30, 0, time.UTC)
	n := &nzbparser.Nzb{Files: nzbparser.NzbFiles{
		{Date: int(at.Unix()) + 600, Groups: []string{"alt.binaries.test", "alt.binaries.other"}},
		{Date: int(at.Unix()), Groups: []string{"alt.binaries.test"}},
	}}
	st.Found("Garden.Photos.2016", n)
	st.Found("Garden.Photos.2016", n) // the same again: still one post
	c := st.Seen("Garden.Photos.2016", nil)
	if len(c) != 1 || !c[0].Time.Equal(at.Truncate(time.Minute)) || len(c[0].Groups) != 2 || c[0].Weak {
		t.Fatalf("%+v", c)
	}
	n.Files[0].Date += 30 * 86400
	st.Found("Spread", n)
	if c := st.Seen("Spread", nil); len(c) != 0 {
		t.Fatalf("%+v", c)
	}
}

// TestCovered: the days read whole, as spans clipped to the window; none if the header is
// known in the group.
func TestCovered(t *testing.T) {
	st := NewStore(t.TempDir())
	x := &SearchIndex{Store: st}
	g := "alt.binaries.test"
	// days 2, 3 and 5 of August 2016 read; a name on day 3
	h := index.NameHashes("Known.Name.2016")[0]
	st.Put(Shard{Header: Header{Group: g, Month: "2016-08", HashBits: 64, Days: 1<<1 | 1<<2 | 1<<4, Source: CrawlSource},
		Records: []Record{{Hash: h, Minute: 2*24*60 + 60}}})
	d := func(day, hour int) time.Time { return time.Date(2016, 8, day, hour, 0, 0, 0, time.UTC) }
	got := x.Covered(g, "Other.Name", d(2, 12), d(6, 0))
	if fmt.Sprint(got) != fmt.Sprint([][2]time.Time{{d(2, 12), d(4, 0)}, {d(5, 0), d(6, 0)}}) {
		t.Fatal(got)
	}
	if got := x.Covered(g, "Known.Name.2016", d(1, 0), d(6, 0)); got != nil {
		t.Fatal(got)
	}
}

// TestViewEmpty: a new index (no group, no cache) sends an empty list of groups, not
// null: the page lists them and failed on null.
func TestViewEmpty(t *testing.T) {
	cache := t.TempDir()
	st := NewStore(filepath.Join(cache, "tiles"))
	v, err := BuildView(st, cache, 10, time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC), nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(v)
	if !strings.Contains(string(b), `"groups":[]`) {
		t.Fatalf("%s", b)
	}
}

// TestSettingsRoutes: the Settings tab's data comes only from the extras; opening a file
// and the update check need the page's own header (a POST from another web page cannot
// set it), and only config and logs can be opened.
func TestSettingsRoutes(t *testing.T) {
	st := NewStore(t.TempDir())
	var opened []string
	h := HandlerWith(st, t.TempDir(), nil, nil, Extras{
		Settings: func() any { return map[string]string{"version": "v1"} },
		Open:     func(what string) error { opened = append(opened, what); return nil },
		Latest: func(context.Context) (string, string, bool, error) {
			return "v2", "https://example.invalid/v2", true, nil
		},
	})
	do := func(method, path string, page bool) (int, string) {
		r := httptest.NewRequest(method, "http://127.0.0.1"+path, strings.NewReader("{}"))
		if page {
			r.Header.Set("X-Nzblnk-Index", "1")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	if c, b := do("GET", "/api/settings", false); c != 200 || !strings.Contains(b, `"version":"v1"`) {
		t.Fatalf("settings %d %s", c, b)
	}
	if c, _ := do("POST", "/api/open/config", false); c != 403 || len(opened) != 0 {
		t.Fatalf("open without the header: %d %v", c, opened)
	}
	if c, _ := do("POST", "/api/open/config", true); c != 200 || len(opened) != 1 || opened[0] != "config" {
		t.Fatalf("open config: %d %v", c, opened)
	}
	if c, _ := do("POST", "/api/open/..%2f..%2fetc", true); c != 404 || len(opened) != 1 {
		t.Fatalf("open something else: %d %v", c, opened)
	}
	if c, _ := do("POST", "/api/update", false); c != 403 {
		t.Fatalf("update check without the header: %d", c)
	}
	if c, b := do("POST", "/api/update", true); c != 200 || !strings.Contains(b, `"newer":true`) {
		t.Fatalf("update check %d %s", c, b)
	}
	// the plain Handler has no settings
	if w := httptest.NewRecorder(); true {
		Handler(st, t.TempDir(), nil, nil).ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1/api/settings", nil))
		if w.Code != 404 {
			t.Fatalf("plain handler: %d", w.Code)
		}
	}
}
