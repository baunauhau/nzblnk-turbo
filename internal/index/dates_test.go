package index

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/search"
)

func pt(n int, d time.Time) search.DatePoint { return search.DatePoint{Article: n, Date: d} }

func TestDateCache(t *testing.T) {
	dir := t.TempDir()
	day := func(d int) time.Time { return time.Unix(1_700_000_000+int64(d)*86400, 0) }
	c := NewDateCache(dir, "News.Example.com:563")
	if len(c.Points("a.b.test")) != 0 {
		t.Fatal("not empty")
	}
	c.Add("a.b.test", []search.DatePoint{pt(100, day(0)), pt(150, day(0).Add(time.Hour)), pt(200, day(1)), pt(0, day(2)), pt(300, time.Time{})})
	if n := len(c.Points("a.b.test")); n != 2 {
		t.Fatalf("%d points, want one per slot", n)
	}
	c.Add("a.b.test", []search.DatePoint{pt(170, day(0).Add(4*time.Hour))}) // the next slot of the day
	if n := len(c.Points("a.b.test")); n != 3 {
		t.Fatalf("%d points, want a second one in day 0", n)
	}
	// another program adds a day meanwhile; ours must keep it
	other := NewDateCache(dir, "news.example.com:563")
	other.Add("a.b.test", []search.DatePoint{pt(500, day(5))})
	c.Add("a.b.test", []search.DatePoint{pt(400, day(4))})
	fresh := NewDateCache(dir, "news.example.com:563")
	if n := len(fresh.Points("a.b.test")); n != 5 {
		t.Fatalf("%d points after merge, want 5", n)
	}
	data, err := os.ReadFile(filepath.Join(dir, "news.example.com_563", "a.b.test.txt"))
	if err != nil {
		t.Fatal(err)
	}
	want := "150 1700003600\n170 1700014400\n200 1700086400\n400 1700345600\n500 1700432000\n"
	if string(data) != want {
		t.Fatalf("file:\n%s", data)
	}
}

func TestDateCacheWriteError(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "srv"), nil, 0o600); err != nil { // a file where the directory should be
		t.Fatal(err)
	}
	c := NewDateCache(dir, "srv")
	var got error
	c.Err = func(err error) { got = err }
	c.Add("g", []search.DatePoint{pt(1, time.Unix(1_700_000_000, 0))})
	if got == nil {
		t.Fatal("no error reported")
	}
}
