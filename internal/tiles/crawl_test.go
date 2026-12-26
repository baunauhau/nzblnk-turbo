package tiles

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/search"
	"github.com/baunauhau/nzblnk-turbo/internal/testkit"
)

// crawlServer: 100,000 articles 20 s apart from 1 August 2016, a post of 150 articles in
// the middle, every other article a subject of its own.
func crawlServer(t *testing.T) (*Crawler, *Store) {
	base := time.Date(2016, 8, 1, 0, 0, 0, 0, time.UTC)
	g := testkit.Group{Name: "alt.binaries.test", First: 1, Last: 100_000, Article: func(n int) testkit.Article {
		a := testkit.DefaultArticle(n)
		a.Date = base.Add(time.Duration(n) * 20 * time.Second)
		if n >= 50_000 && n < 50_150 {
			f := (n-50_000)/50 + 1
			a.Subject = fmt.Sprintf(`Garden.Photos.2016 [%d/3] - "garden.photos.2016.part%d.rar" yEnc (%d/50)`, f, f, (n-50_000)%50+1)
		}
		return a
	}}
	s := testkit.Start(t, testkit.Options{Groups: []testkit.Group{g}, MaxConns: 6})
	cache := t.TempDir()
	st := NewStore(filepath.Join(cache, "tiles"))
	cr := NewCrawler(st, nntp.Config{Addr: s.Addr(), Compress: true, DialTimeout: 5 * time.Second}, "test", 4,
		func(server string) search.DateCache { return index.NewDateCache(filepath.Join(cache, "dates"), server) })
	cr.Now = func() time.Time { return time.Date(2016, 9, 15, 0, 0, 0, 0, time.UTC) }
	return cr, st
}

func waitJobs(t *testing.T, cr *Crawler) []Job {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		jobs := cr.Jobs()
		busy := false
		for _, j := range jobs {
			busy = busy || j.State == StateQueued || j.State == StateRunning
		}
		if !busy {
			return jobs
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("jobs did not finish")
	return nil
}

func TestCrawl(t *testing.T) {
	cr, st := crawlServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go cr.Run(ctx)
	if _, err := cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Month: "2016-08", Mode: ModeLane}); err != nil {
		t.Fatal(err)
	}
	jobs := waitJobs(t, cr)
	j := jobs[0]
	if j.State != StateDone || j.Lane < 0 || j.Read < 1_000 || j.Read > 4_000 || j.Total != j.Read {
		t.Fatalf("lane: %+v", j)
	}
	lanes, cells := Lanes0(st, "alt.binaries.test", "2016-08")
	if lanes != 1<<j.Lane || cells < 900 || cells > 1_100 {
		t.Fatalf("lanes %b cells %d", lanes, cells)
	}
	// the whole month: the post is found, dated by its first article
	cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Month: "2016-08", Mode: ModeFull})
	jobs = waitJobs(t, cr)
	if j := jobs[1]; j.State != StateDone || j.Read < 99_000 || j.Names == 0 {
		t.Fatalf("full: %+v", j)
	}
	hits, _ := st.Lookup("Garden.Photos.2016")
	want := time.Date(2016, 8, 1, 0, 0, 0, 0, time.UTC).Add(50_000 * 20 * time.Second).Truncate(time.Minute)
	if len(hits) == 0 || !hits[0].Time.Equal(want) || hits[0].HashBits != 64 {
		t.Fatalf("%+v want %s", hits, want)
	}
	if c := Candidates(hits); len(c) != 1 || c[0].Weak {
		t.Fatalf("%+v", c)
	}
	// single subjects are not kept
	if n := len(jobsNames(st)); n > 10 {
		t.Fatalf("%d names kept", n)
	}
	// complete: nothing more to read
	cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Month: "2016-08", Mode: ModeLane})
	if j := waitJobs(t, cr)[2]; j.State != StateDone || j.Note != "already complete" {
		t.Fatalf("%+v", j)
	}
}

func jobsNames(st *Store) []Record {
	sfs, _ := st.shards("alt.binaries.test")
	var out []Record
	for _, sf := range sfs {
		if sf.header.Lanes == AllLanes {
			out = append(out, make([]Record, sf.n)...)
		}
	}
	return out
}

func TestCrawlYearMapCancel(t *testing.T) {
	cr, _ := crawlServer(t)
	jobs, err := cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Month: "2016", Mode: ModeLane})
	if err != nil || len(jobs) != 9 || jobs[0].Month != "2016-01" || jobs[8].Month != "2016-09" {
		t.Fatalf("%v %+v", err, jobs)
	}
	cr.Cancel(0)
	for _, j := range cr.Jobs() {
		if j.State != StateCancelled {
			t.Fatalf("%+v", j)
		}
	}
	for _, bad := range []JobSpec{{Kind: "x", Group: "a.b"}, {Kind: KindCrawl, Group: "../a", Month: "2016-08", Mode: ModeFull},
		{Kind: KindCrawl, Group: "a.b", Month: "2016-13", Mode: ModeFull}, {Kind: KindCrawl, Group: "a.b", Month: "2016-08"}} {
		if _, err := cr.Add(bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go cr.Run(ctx)
	cr.Add(JobSpec{Kind: KindMap, Group: "alt.binaries.test"})
	all := waitJobs(t, cr)
	if j := all[len(all)-1]; j.State != StateDone || j.Kind != KindMap {
		t.Fatalf("%+v", j)
	}
	if pts := cr.Dates("test").Points("alt.binaries.test"); len(pts) < 2 {
		t.Fatalf("%d date points", len(pts))
	}
	// small ranges too slow: a contiguous fiftieth
	cr.MinCellRate = 1e12
	cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Month: "2016-08", Mode: ModeLane})
	all = waitJobs(t, cr)
	if j := all[len(all)-1]; j.State != StateDone || j.Read < 1_000 || j.Read > 4_000 {
		t.Fatalf("%+v", j)
	}
	if _, cells := Lanes0(cr.Store, "alt.binaries.test", "2016-08"); cells != Lanes {
		t.Fatalf("cells %d", cells)
	}
	// a running job is cancelled
	cr.Add(JobSpec{Kind: KindCrawl, Group: "alt.binaries.test", Month: "2016-08", Mode: ModeFull})
	for cr.Jobs()[len(cr.Jobs())-1].State == StateQueued {
		time.Sleep(time.Millisecond)
	}
	cr.Cancel(0)
	if j := waitJobs(t, cr); j[len(j)-1].State != StateCancelled && j[len(j)-1].State != StateDone {
		t.Fatalf("%+v", j[len(j)-1])
	}
}
