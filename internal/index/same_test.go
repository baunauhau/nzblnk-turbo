package index

import (
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/search"
)

// spool makes the points of a group on a server: the article posted at a time comes from a
// rate that varies over the day, numbered from base (so two hosts of one spool give the
// same number for the same time); jitter: minutes of noise in the dates of the points.
func spool(rng *rand.Rand, base int, jitter float64, every time.Duration) []search.DatePoint {
	start := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	rate := func(h int) float64 { return 5_000 + 10_000*float64(h%12) } // articles an hour, busier later
	at := func(t time.Time) int {
		n := float64(base)
		for u := start; u.Before(t); u = u.Add(time.Hour) {
			step := min(time.Hour, t.Sub(u))
			n += rate(u.Hour()) * step.Hours()
		}
		return int(n)
	}
	var out []search.DatePoint
	for t := start.Add(every); t.Before(start.AddDate(0, 0, 20)); t = t.Add(every) {
		d := t.Add(time.Duration(rng.NormFloat64()*jitter) * time.Minute)
		out = append(out, search.DatePoint{Article: at(t), Date: d})
	}
	return out
}

func TestCompareAndDetect(t *testing.T) {
	dir := t.TempDir()
	rng := rand.New(rand.NewSource(1))
	for _, g := range []string{"alt.binaries.a", "alt.binaries.b"} {
		NewDateCache(dir, "news-eu.example.com").Add(g, spool(rng, 1_000_000, 10, 3*time.Hour))
		// the same spool seen from another host: same numbers, its points at other times
		NewDateCache(dir, "news-us.example.com").Add(g, spool(rng, 1_000_000, 10, 3*time.Hour+7*time.Minute)[1:])
		// another provider: its own numbering
		NewDateCache(dir, "news.other.example").Add(g, spool(rng, 3_700_000, 10, 3*time.Hour))
	}
	if v, n := Compare(dir, "news-eu.example.com", "news-us.example.com"); v != SameNumbering {
		t.Fatalf("same spool: %v (%d)", v, n)
	}
	if v, n := Compare(dir, "news-eu.example.com", "news.other.example"); v != Different {
		t.Fatalf("other provider: %v (%d)", v, n)
	}
	if v, _ := Compare(dir, "news-eu.example.com", "news.none.example"); v != Undecided {
		t.Fatalf("no points: %v", v)
	}
	// one group alike, the others without points to compare: not enough
	NewDateCache(dir, "news.one.example").Add("alt.binaries.a", spool(rand.New(rand.NewSource(2)), 1_000_000, 10, 3*time.Hour+11*time.Minute))
	if v, n := Compare(dir, "news-eu.example.com", "news.one.example"); v != Undecided || n < compareAll {
		t.Fatalf("one group: %v (%d)", v, n)
	}
	found := DetectSame(dir)
	if len(found) != 1 || found[0] != [2]string{"news-eu.example.com", "news-us.example.com"} {
		t.Fatalf("%v", found)
	}
	if again := DetectSame(dir); len(again) != 0 {
		t.Fatalf("found again: %v", again)
	}
	b, _ := os.ReadFile(filepath.Join(dir, SameFile))
	if !strings.Contains(string(b), "points (") {
		t.Fatalf("%s", b)
	}
	// found, the pair is only noted: each host keeps its own points
	us := len(NewDateCache(dir, "news-us.example.com").Points("alt.binaries.a"))
	if both := len(OpenDates(dir, "news-us.example.com", "").Points("alt.binaries.a")); both != us {
		t.Fatalf("%d points with the found twin, %d alone", both, us)
	}
	// set in the configuration, the cache of one host reads the other's points where it
	// has none
	AddSame(dir, "news-eu.example.com", "news-us.example.com", "configuration (dates_as)")
	if both := len(OpenDates(dir, "news-us.example.com", "").Points("alt.binaries.a")); both <= us {
		t.Fatalf("%d points with the twin, %d alone", both, us)
	}
	if n := len(OpenDates(dir, "news.other.example", "").Points("alt.binaries.a")); n != len(NewDateCache(dir, "news.other.example").Points("alt.binaries.a")) {
		t.Fatal("another provider got the twins' points")
	}
}

func TestSameTransitiveAndAs(t *testing.T) {
	dir := t.TempDir()
	const cfg = "configuration (dates_as)"
	AddSame(dir, "A.example", "b.example", cfg)
	AddSame(dir, "b.example", "c.example", cfg)
	if ok, _ := AddSame(dir, "b.example", "a.example", cfg); ok {
		t.Fatal("a pair known was added again")
	}
	if s := Same(dir)["a.example"]; len(s) != 2 || s[0] != "b.example" || s[1] != "c.example" {
		t.Fatalf("%v", s)
	}
	// dates_as: the folder of the other host, written there
	at := time.Date(2024, 6, 1, 1, 0, 0, 0, time.UTC)
	OpenDates(dir, "news-us.example.com", "news-eu.example.com").Add("alt.binaries.a", []search.DatePoint{{Article: 5, Date: at}})
	if p := NewDateCache(dir, "news-eu.example.com").Points("alt.binaries.a"); len(p) != 1 {
		t.Fatalf("%v", p)
	}
}

// TestFoundNotShared: pairs the index finds by itself (points, ranges) are only noted (Found),
// not shared (Same); one set in the configuration is; a pair known to differ is neither.
func TestFoundNotShared(t *testing.T) {
	dir := t.TempDir()
	AddSame(dir, "a.example", "b.example", "points (1206 compared)")
	AddSame(dir, "b.example", "c.example", "article ranges of x")
	if s := Same(dir); len(s) != 0 {
		t.Fatalf("found pairs shared: %v", s)
	}
	if f := Found(dir); len(f) != 2 || f[0].Why != "points (1206 compared)" {
		t.Fatalf("found: %+v", f)
	}
	if ok, _ := AddSame(dir, "b.example", "a.example", "points"); ok {
		t.Fatal("a found pair was noted twice")
	}
	if ok, _ := AddSame(dir, "a.example", "b.example", "configuration (dates_as)"); !ok {
		t.Fatal("the configuration's pair was not noted")
	}
	if s := Same(dir)["a.example"]; len(s) != 1 || s[0] != "b.example" {
		t.Fatalf("configured pair: %v", s)
	}
	if ok, err := AddDifferent(dir, "b.example", "a.example", "article ranges of y"); !ok || err != nil {
		t.Fatalf("add different: %v %v", ok, err)
	}
	if s := Same(dir); len(s) != 0 || !Differ(dir, "a.example", "b.example") || len(Found(dir)) != 1 {
		t.Fatalf("after different: %v, %+v", s, Found(dir))
	}
	if ok, _ := AddDifferent(dir, "a.example", "b.example", "again"); ok {
		t.Fatal("recorded twice")
	}
}
