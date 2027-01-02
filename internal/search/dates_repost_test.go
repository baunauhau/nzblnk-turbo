package search

import (
	"context"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/pool"
	"github.com/baunauhau/nzblnk-turbo/internal/testkit"
)

// A target older than everything the server has, in a group with a large repost whose
// articles kept their old dates (issue #3): the bracket belongs at the group's start.
func TestDatesRepostWithOldDates(t *testing.T) {
	old := time.Date(2015, 3, 1, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name           string
		dead, from, to int // first articles without a date; the repost
		cached         bool
	}{
		{"start dated", 0, 90_000, 200_000, false},
		{"start expired", 300, 90_000, 200_000, false},
		{"start expired, repost further in", 300, 900_000, 1_000_000, false},
		{"start expired, repost in the cache", 300, 900_000, 1_000_000, true},
		{"start dated, repost under the first sample", 0, 100_000, 400_000, false},
		{"start expired, repost under the first sample", 300, 100_000, 400_000, false},
		{"start expired, repost under the first sample, cached", 300, 100_000, 400_000, true},
		{"only 5 expired, repost under the first sample", 5, 100_000, 400_000, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := testkit.Group{Name: "a.b.repost", First: 1, Last: 2_000_000, Article: func(n int) testkit.Article {
				a := testkit.DefaultArticle(n)
				a.Date = postedAt(n)
				if n <= c.dead {
					a.Date = time.Time{}
				} else if n >= c.from && n <= c.to {
					a.Date = old.Add(time.Duration(n-c.from) * time.Second)
				}
				return a
			}}
			s := testkit.Start(t, testkit.Options{Groups: []testkit.Group{g}, MaxConns: 16})
			p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr(), Compress: true}, MaxConns: 16})
			t.Cleanup(p.Close)
			o := DateOptions{Group: g.Name, First: g.First, Last: g.Last, Workers: 16}
			if c.cached {
				o.Cache = &memCache{pts: map[string][]DatePoint{g.Name: {{Article: c.from + 50, Date: old.Add(50 * time.Second)}}}}
			}
			res, err := Dates(context.Background(), p, o, []time.Time{old.AddDate(1, 0, 0), old.AddDate(1, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			for _, b := range res {
				t.Logf("%s: %d (%s) .. %d (%s)", b.Target.Format("2006-01-02"), b.Low.Article, b.Low.Date.Format("2006"), b.High.Article, b.High.Date.Format("2006"))
			}
			if n := res[1].High.Article; n > 10_000 {
				t.Errorf("the window lies at article %d, want the group's start", n)
			}
		})
	}
}
