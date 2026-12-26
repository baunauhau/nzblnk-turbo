package share

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSearchMark(t *testing.T) {
	cache := t.TempDir()
	if Searching(cache, "news.example.com") {
		t.Fatal("searching without a mark")
	}
	release := Search(cache, "News.Example.com")
	if !Searching(cache, "news.example.com") || Searching(cache, "other.example.com") {
		t.Fatal("mark not seen, or seen for another host")
	}
	release()
	release()
	if Searching(cache, "news.example.com") {
		t.Fatal("mark left after release")
	}
	// a stale mark (its program was killed) does not count
	release = Search(cache, "news.example.com")
	defer release()
	old := time.Now().Add(-time.Minute)
	paths, _ := filepath.Glob(filepath.Join(cache, "busy", "search-*"))
	for _, p := range paths {
		os.Chtimes(p, old, old)
	}
	if Searching(cache, "news.example.com") {
		t.Fatal("stale mark counted")
	}
}

func TestReadingWait(t *testing.T) {
	cache := t.TempDir()
	if IndexConns(cache, "h") != 0 {
		t.Fatal("index conns without file")
	}
	Reading(cache, "h", 30)
	if IndexConns(cache, "h") != 30 {
		t.Fatal("not read back")
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		Reading(cache, "h", 2)
	}()
	t0 := time.Now()
	if n := Wait(context.Background(), cache, "h", 2, 5*time.Second); n != 2 || time.Since(t0) > 3*time.Second {
		t.Fatalf("wait: %d after %s", n, time.Since(t0))
	}
	Reading(cache, "h", 0)
	if IndexConns(cache, "h") != 0 {
		t.Fatal("not removed")
	}
	if n := Wait(context.Background(), cache, "h", 2, time.Second); n != 0 {
		t.Fatal(n)
	}
}

// A second direct search on the same host waits for the first one; another host does not.
func TestTurn(t *testing.T) {
	cache := t.TempDir()
	ctx := context.Background()
	first, err := Turn(ctx, cache, "news.example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	other, _ := Turn(ctx, cache, "news.other.example", func(int) { t.Error("other host waited") })
	other()
	waited := make(chan int, 4)
	got := make(chan func(), 1)
	go func() {
		r, _ := Turn(ctx, cache, "news.example.com", func(n int) { waited <- n })
		got <- r
	}()
	if n := <-waited; n != 1 {
		t.Fatalf("%d ahead", n)
	}
	select {
	case <-got:
		t.Fatal("did not wait")
	case <-time.After(500 * time.Millisecond):
	}
	first()
	select {
	case r := <-got:
		r()
	case <-time.After(3 * time.Second):
		t.Fatal("still waiting after the first ended")
	}
	// waiting ends with the context
	first, _ = Turn(ctx, cache, "news.example.com", nil)
	defer first()
	c, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	if _, err := Turn(c, cache, "news.example.com", nil); err == nil {
		t.Fatal("no error after the context ended")
	}
}
