package tiles

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Tensai75/nzbparser"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/search"
	"github.com/baunauhau/nzblnk-turbo/internal/testkit"
)

// compatPosts: subjects of many forms (counters, quotes, entities, umlauts, broken UTF-8,
// sizes, "of", no file count, single parts, obfuscated), each a post of several parts.
var compatPosts = []struct {
	header string // as a link names the post
	parts  int
	subj   func(k int) string
}{
	{"Garden.Photos.2016", 5, func(k int) string {
		return fmt.Sprintf(`Garden.Photos.2016 [1/3] - "garden.photos.2016.part1.rar" yEnc (%d/5)`, k)
	}},
	{"Show.Name.S01E02.720p", 6, func(k int) string { return fmt.Sprintf(`[03/14] - "Show.Name.S01E02.720p.mkv" yEnc (%d/6)`, k) }},
	{"Ümlaut – Täst (2016)", 3, func(k int) string {
		return fmt.Sprintf(`Ümlaut – Täst (2016) [01/05] - "Uemlaut.Taest.nfo" yEnc (%d/3)`, k)
	}},
	{"Fish & Chips", 4, func(k int) string {
		return fmt.Sprintf(`Fish &amp; Chips [1/2] - &quot;fish.chips.rar&quot; yEnc (%d/4)`, k)
	}},
	{"Bad Name", 2, func(k int) string { return fmt.Sprintf("Bad\xff Name [1/1] - \"bad.rar\" yEnc (%d/2)", k) }},
	{"Some Post Without Counter", 6, func(k int) string { return fmt.Sprintf(`Some Post Without Counter - "nocount.mkv" yEnc (%d/6)`, k) }},
	{"Lonely.Epub.2016", 1, func(int) string { return `Lonely.Epub.2016 - "lonely.epub" yEnc (1/1)` }},
	{"Book of Names", 2, func(k int) string { return fmt.Sprintf(`Book of Names [1 of 3] - "book.of.names.rar" yEnc (%d/2)`, k) }},
	{"sized", 3, func(k int) string { return fmt.Sprintf(`[1/3] - "sized.part1.rar" 12,34 MB yEnc (%d/3)`, k) }},
	{"a9F3kQ7zLm2Xc8Vb1Nw4Rt6Yp0Hs5Dj", 2, func(int) string { return "a9F3kQ7zLm2Xc8Vb1Nw4Rt6Yp0Hs5Dj" }},
	{"Tab\tIn Name", 2, func(k int) string { return fmt.Sprintf(`Tab In Name  [1/1] - "tab.rar"  yEnc (%d/2) `, k) }},
}

// TestCrawlAndSearchWriteAlike: the names the index reads (XOVER, with its name cache) and
// those a direct search reads (XHDR, SearchIndex.Collect) are the same hashes in the tiles,
// to the minute within the search's slack; a post a search found (Store.Found) is looked
// up at the minute the index has. Tiles from either can be mixed and shared.
func TestCrawlAndSearchWriteAlike(t *testing.T) {
	base := time.Date(2016, 8, 1, 0, 0, 0, 0, time.UTC)
	const first = 18_000 // on 5 August (an article every 20 s)
	at := map[int]string{}
	firstOf := map[string]int{}
	n := first
	// the parts of two posts at a time interleaved (as uploads mix), then the next two
	for i := 0; i < len(compatPosts); i += 2 {
		for k := 1; k <= 6; k++ {
			for _, p := range compatPosts[i:min(i+2, len(compatPosts))] {
				if k <= p.parts {
					at[n] = p.subj(k)
					if _, ok := firstOf[p.header]; !ok {
						firstOf[p.header] = n
					}
					n++
				}
			}
		}
	}
	g := testkit.Group{Name: "alt.binaries.test", First: 1, Last: 60_000, Article: func(n int) testkit.Article {
		a := testkit.DefaultArticle(n)
		a.Date = base.Add(time.Duration(n) * 20 * time.Second)
		if s, ok := at[n]; ok {
			a.Subject = s
		}
		return a
	}}
	s := testkit.Start(t, testkit.Options{Groups: []testkit.Group{g}, MaxConns: 8})
	cache := t.TempDir()
	dates := func(server string) search.DateCache { return index.NewDateCache(filepath.Join(cache, "dates"), server) }
	crawled := NewStore(filepath.Join(cache, "tiles-crawl"))
	cfg := nntp.Config{Addr: s.Addr(), Compress: true, DialTimeout: 5 * time.Second}
	cr := NewCrawler(crawled, cfg, "test", 4, dates)
	cr.Now = func() time.Time { return time.Date(2016, 9, 15, 0, 0, 0, 0, time.UTC) }
	if _, err := cr.Add(JobSpec{Kind: KindCrawl, Group: g.Name, Span: "2016-08-05"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go cr.Run(ctx)
	for _, j := range waitJobs(t, cr) {
		if j.State != StateDone {
			t.Fatalf("crawl: %+v", j)
		}
	}

	// the same day as a direct search reads it: XHDR Subject, dated by the date points
	day0, day1 := 4*86400/20, 5*86400/20-1 // the articles of 5 August
	searched := NewStore(filepath.Join(cache, "tiles-search"))
	x := &SearchIndex{Store: searched, Dates: dates("test")}
	add, flush := x.Collect(g.Name)
	c, err := nntp.Dial(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Group(g.Name); err != nil {
		t.Fatal(err)
	}
	if err := c.Headers(ctx, day0, day1, func(num int, subject []byte) error { add(num, subject); return nil }); err != nil {
		t.Fatal(err)
	}
	if err := flush(); err != nil {
		t.Fatal(err)
	}

	hc, err := crawled.Hashes(g.Name, "2016-08")
	if err != nil {
		t.Fatal(err)
	}
	hs, err := searched.Hashes(g.Name, "2016-08")
	if err != nil {
		t.Fatal(err)
	}
	// (the index also keeps the article just past each end of the day, with its minute)
	ofDay := map[uint64]bool{}
	for n := day0; n <= day1; n++ {
		for _, h := range subjectHashes(g.Article(n).Subject) {
			ofDay[h] = true
		}
	}
	maps.DeleteFunc(hc, func(h uint64, _ bool) bool { return !ofDay[h] })
	maps.DeleteFunc(hs, func(h uint64, _ bool) bool { return !ofDay[h] })
	if len(hc) < 4000 || !maps.Equal(hc, hs) {
		for h := range hc {
			if !hs[h] {
				t.Errorf("only in the index: %x", h)
			}
		}
		for h := range hs {
			if !hc[h] {
				t.Errorf("only in the search: %x", h)
			}
		}
		t.Fatalf("index %d names, search %d", len(hc), len(hs))
	}
	for _, p := range compatPosts {
		posted := base.Add(time.Duration(firstOf[p.header]) * 20 * time.Second)
		a, _ := crawled.Lookup(p.header, g.Name)
		b, _ := searched.Lookup(p.header, g.Name)
		if len(a) == 0 || len(b) == 0 {
			t.Errorf("%q: index %v, search %v", p.header, a, b)
			continue
		}
		if !a[0].Time.Equal(posted.Truncate(time.Minute)) {
			t.Errorf("%q: the index has %s, posted %s", p.header, a[0].Time, posted)
		}
		if d := b[0].Time.Sub(a[0].Time).Abs(); d > time.Duration(b[0].SlackHours*float64(time.Hour))+time.Minute {
			t.Errorf("%q: the search has %s (slack %.1f h), the index %s", p.header, b[0].Time, b[0].SlackHours, a[0].Time)
		}
		// found by a search: the same minute as the index's
		found := NewStore(filepath.Join(cache, "tiles-found", fmt.Sprint(firstOf[p.header])))
		found.Found(p.header, &nzbparser.Nzb{Files: nzbparser.NzbFiles{{Date: int(posted.Unix()), Groups: []string{g.Name}}}})
		f, _ := found.Lookup(p.header, g.Name)
		if len(f) == 0 || !f[0].Time.Equal(a[0].Time) {
			t.Errorf("%q: found %v, the index %v", p.header, f, a)
		}
		hf, _ := found.Hashes(g.Name, "2016-08")
		if !slices.ContainsFunc(slices.Collect(maps.Keys(hf)), func(h uint64) bool { return hc[h] }) {
			t.Errorf("%q: none of the names a search keeps for the post is one the index keeps", p.header)
		}
	}
}
