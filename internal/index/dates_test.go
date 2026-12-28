package index

import (
	"os"
	"path/filepath"
	"strings"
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
	head, body, _ := strings.Cut(string(data), "\n")
	if !strings.HasPrefix(head, "# datecache v1 server=news.example.com_563 group=a.b.test updated=") || body != want {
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

// The header line: written with the group's range, read back (also luni's form of it), not
// counted as a point; a group whose last article fell far is numbered anew and loses its
// points, a host with a lower first article (shorter retention, same spool) does not.
func TestDateCacheHeaderAndRenumber(t *testing.T) {
	dir := t.TempDir()
	day := func(d int) time.Time { return time.Unix(1_700_000_000+int64(d)*86400, 0) }
	c := NewDateCache(dir, "news.example.com")
	c.Range("a.b.test", 1000, 900_000)
	c.Add("a.b.test", []search.DatePoint{pt(5000, day(1)), pt(800_000, day(30))})
	b, err := os.ReadFile(filepath.Join(dir, "news.example.com", "a.b.test.txt"))
	if err != nil {
		t.Fatal(err)
	}
	first, _, _ := strings.Cut(string(b), "\n")
	if !strings.HasPrefix(first, "# datecache v1 server=news.example.com group=a.b.test first=1000 last=900000 updated=") {
		t.Fatalf("header %q", first)
	}
	if n := Servers(dir)["news.example.com"]["a.b.test"]; n != 2 {
		t.Fatalf("%d points counted", n)
	}
	// another program (a new cache) reads the range and the points
	c2 := NewDateCache(dir, "news.example.com")
	if len(c2.Points("a.b.test")) != 2 || c2.meta["a.b.test"] != (rangeMeta{1000, 900_000}) {
		t.Fatalf("%v %+v", c2.Points("a.b.test"), c2.meta)
	}
	// a host of the same spool with a shorter retention, and one a few articles behind
	c2.Range("a.b.test", 400_000, 899_990)
	if len(c2.Points("a.b.test")) != 2 {
		t.Fatal("points dropped for another first article")
	}
	// numbered anew
	c2.Range("a.b.test", 1, 20_000)
	if len(c2.Points("a.b.test")) != 0 {
		t.Fatal("points of the old numbering kept")
	}
	if len(NewDateCache(dir, "news.example.com").Points("a.b.test")) != 0 {
		t.Fatal("old points still in the file")
	}
	// luni's header
	os.WriteFile(filepath.Join(dir, "news.example.com", "a.b.other.txt"),
		[]byte("# nzb-monkey-go datecache v1 first=10 last=5000 updated=1\n100 1700000000\n4000 1700500000\n"), 0o644)
	c3 := NewDateCache(dir, "news.example.com")
	if len(c3.Points("a.b.other")) != 2 || c3.meta["a.b.other"] != (rangeMeta{10, 5000}) {
		t.Fatalf("%v %+v", c3.Points("a.b.other"), c3.meta)
	}
}
