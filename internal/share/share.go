// Package share lets the nzblnk-turbo programs on one machine share a news server's
// connections. A search from a link marks itself while it runs; the index's reads, which
// may take hours, then drop to a few connections and say how many they still use, so the
// search can take the rest of the plan's connections.
//
// The marks are small files in <cache>/busy, kept fresh while their program runs: a
// program that ends without removing its mark (killed) stops counting once it is stale.
package share

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	beat  = 2 * time.Second // marks are renewed this often
	fresh = 8 * time.Second // and count for this long
)

var unsafe = regexp.MustCompile(`[^a-z0-9.-]+`)

func dir(cache string) string { return filepath.Join(cache, "busy") }

func hostKey(host string) string { return unsafe.ReplaceAllString(strings.ToLower(host), "_") }

func isFresh(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && time.Since(fi.ModTime()) < fresh
}

// Search marks a search on the hosts until release is called (best effort: a mark that
// cannot be written only means the index does not give way).
func Search(cache string, hosts ...string) (release func()) {
	if len(hosts) == 0 {
		return func() {}
	}
	if err := os.MkdirAll(dir(cache), 0o755); err != nil {
		return func() {}
	}
	var paths []string
	for _, h := range hosts {
		p := filepath.Join(dir(cache), fmt.Sprintf("search-%s-%d-%d", hostKey(h), os.Getpid(), time.Now().UnixNano()))
		if os.WriteFile(p, nil, 0o644) == nil {
			paths = append(paths, p)
		}
	}
	stop := make(chan struct{})
	go func() {
		t := time.NewTicker(beat)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				now := time.Now()
				for _, p := range paths {
					os.Chtimes(p, now, now)
				}
			case <-stop:
				return
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(stop)
			for _, p := range paths {
				os.Remove(p)
			}
		})
	}
}

// Searching tells whether a search on host runs.
func Searching(cache, host string) bool {
	paths, _ := filepath.Glob(filepath.Join(dir(cache), "search-"+hostKey(host)+"-*"))
	for _, p := range paths {
		if isFresh(p) {
			return true
		}
		if fi, err := os.Stat(p); err == nil && time.Since(fi.ModTime()) > time.Hour {
			os.Remove(p) // left by a program that was killed
		}
	}
	return false
}

func indexFile(cache, host string) string { return filepath.Join(dir(cache), "index-"+hostKey(host)) }

// Reading says that the index uses n connections of host now (0: none); call it at least
// every beat while it reads.
func Reading(cache, host string, n int) {
	p := indexFile(cache, host)
	if n <= 0 {
		os.Remove(p)
		return
	}
	if err := os.MkdirAll(dir(cache), 0o755); err != nil {
		return
	}
	tmp := p + ".tmp"
	if os.WriteFile(tmp, []byte(strconv.Itoa(n)), 0o644) == nil {
		os.Rename(tmp, p)
	}
}

// IndexConns returns the connections of host the index uses (0 if it reads nothing).
func IndexConns(cache, host string) int {
	p := indexFile(cache, host)
	if !isFresh(p) {
		return 0
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return max(n, 0)
}

// Wait waits (at most max) until the index uses no more than few connections of host,
// and returns how many it uses then.
func Wait(ctx context.Context, cache, host string, few int, max time.Duration) int {
	end := time.Now().Add(max)
	for {
		n := IndexConns(cache, host)
		if n <= few || time.Now().After(end) {
			return n
		}
		select {
		case <-ctx.Done():
			return n
		case <-time.After(200 * time.Millisecond):
		}
	}
}
