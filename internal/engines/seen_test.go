package engines

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/pool"
	"github.com/baunauhau/nzblnk-turbo/internal/testkit"
	"github.com/baunauhau/nzblnk-turbo/internal/tiles"
)

// The direct search writes the names it reads to the tiles; the next search knows where
// the post is. A time from the local index that does not hold the post (a re-post under
// the same name) costs only the narrow read: the link's window is read as well.
func TestDirectTiles(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	g := testkit.Group{Name: "alt.binaries.test", First: 1, Last: 100_000, Article: func(n int) testkit.Article {
		a := testkit.DefaultArticle(n)
		a.Date = base.Add(time.Duration(n) * 10 * time.Second)
		if n >= 50_000 && n < 50_004 {
			a.Subject = fmt.Sprintf(`Tile Post [%d/2] - "t%d.rar" yEnc (%d/2)`, (n-50_000)/2+1, (n-50_000)/2+1, (n-50_000)%2+1)
			a.MessageID = fmt.Sprintf("<t%d@testkit>", n)
		}
		return a
	}}
	s := testkit.Start(t, testkit.Options{Groups: []testkit.Group{g}, MaxConns: 8})
	p := pool.New(pool.Config{NNTP: nntp.Config{Addr: s.Addr(), Compress: true}, MaxConns: 8})
	defer p.Close()
	cache := t.TempDir()
	st := tiles.NewStore(filepath.Join(cache, "tiles"))
	dc := index.NewDateCache(filepath.Join(cache, "dates"), "test")
	d := &Direct{Pool: p, Workers: 8, Hours: 24, Forward: 24, NoDate: 72, Dates: dc,
		Index: &tiles.SearchIndex{Store: st, Dates: dc}}
	posted := base.Add(500_000 * time.Second)
	q := Query{Header: "Tile Post", Groups: []string{g.Name}, Date: posted, Exact: true}
	if n, err := d.Search(context.Background(), q); err != nil || n.Segments != 4 {
		t.Fatalf("%v %+v", err, n)
	}
	// the post found is kept to the minute (its names in the scan only roughly)
	seen := st.Seen("Tile Post", []string{g.Name})
	if len(seen) != 1 || seen[0].Weak || seen[0].SlackHours != 0 || !seen[0].Time.Equal(posted.Truncate(time.Minute)) {
		t.Fatalf("%+v (posted %s)", seen, posted)
	}
	// a time from the index far from the post: read there, then the link's window
	var msgs []string
	q.PostFrom, q.PostTo, q.Seen = posted.Add(-100*time.Hour), posted.Add(-100*time.Hour), true
	q.Progress = func(m string) { msgs = append(msgs, m) }
	d2 := &Direct{Pool: p, Workers: 8, Hours: 24, Forward: 24, NoDate: 72}
	if n, err := d2.Search(context.Background(), q); err != nil || n.Segments != 4 ||
		!strings.Contains(strings.Join(msgs, "\n"), "Not where the local index saw it") {
		t.Fatalf("%v %+v %v", err, n, msgs)
	}
}
