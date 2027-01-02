package tiles

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/search"
)

// The view shows the date points of the server the index works with, even when another
// server (e.g. points taken from the network) has more of them.
func TestViewPrefersOwnDates(t *testing.T) {
	cache := t.TempDir()
	at := func(d int) time.Time { return time.Date(2016, 8, d, 12, 0, 0, 0, time.UTC) }
	var few, many []search.DatePoint
	for d := 1; d <= 3; d++ {
		few = append(few, search.DatePoint{Article: d * 100, Date: at(d)})
	}
	for d := 1; d <= 20; d++ {
		many = append(many, search.DatePoint{Article: d * 1000, Date: at(d)})
	}
	index.NewDateCache(filepath.Join(cache, "dates"), "News.Own.Example").Add("alt.binaries.test", few)
	index.NewDateCache(filepath.Join(cache, "dates"), "news.other.example").Add("alt.binaries.test", many)
	now := time.Date(2017, 1, 5, 0, 0, 0, 0, time.UTC)
	v, _ := BuildView(NewStore(t.TempDir()), cache, 4, now, nil, "News.Own.Example")
	if g := v.Groups[0]; g.DatesFrom != "news.own.example" {
		t.Fatalf("%q", g.DatesFrom)
	}
	v, _ = BuildView(NewStore(t.TempDir()), cache, 4, now, nil, "news.none.example")
	if g := v.Groups[0]; g.DatesFrom != "news.other.example" {
		t.Fatalf("without points of its own: %q", g.DatesFrom)
	}
}

// Without points of its own server, the view takes those of a server with the same
// numbering before the one with the most.
func TestViewPrefersTwinDates(t *testing.T) {
	cache := t.TempDir()
	dates := filepath.Join(cache, "dates")
	at := func(d int) time.Time { return time.Date(2016, 8, d, 12, 0, 0, 0, time.UTC) }
	var few, many []search.DatePoint
	for d := 1; d <= 3; d++ {
		few = append(few, search.DatePoint{Article: d * 100, Date: at(d)})
	}
	for d := 1; d <= 20; d++ {
		many = append(many, search.DatePoint{Article: d * 1000, Date: at(d)})
	}
	index.NewDateCache(dates, "news-eu.example").Add("alt.binaries.test", few)
	index.NewDateCache(dates, "news.other.example").Add("alt.binaries.test", many)
	index.AddSame(dates, "news-us.example", "news-eu.example", "configuration (dates_as)")
	v, _ := BuildView(NewStore(t.TempDir()), cache, 4, time.Date(2017, 1, 5, 0, 0, 0, 0, time.UTC), nil, "news-us.example")
	if g := v.Groups[0]; g.DatesFrom != "news-eu.example" {
		t.Fatalf("%q", g.DatesFrom)
	}
}
