package engines

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Tensai75/nzbparser"
)

// TestEasynewsLive searches the real Easynews. Only with NZBLNK_EASYNEWS=<file with an
// [easynews] username and password>, NZBLNK_EASYNEWS_HEADER and, optionally,
// NZBLNK_EASYNEWS_GROUPS (space separated), NZBLNK_EASYNEWS_DATE (DD.MM.YYYY) and
// NZBLNK_EASYNEWS_OUT (write the NZB there).
func TestEasynewsLive(t *testing.T) {
	path := os.Getenv("NZBLNK_EASYNEWS")
	if path == "" {
		t.Skip("NZBLNK_EASYNEWS not set")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	val := func(key string) string {
		m := regexp.MustCompile(`(?m)^\s*` + key + `\s*=\s*"(.*)"\s*$`).FindSubmatch(b)
		if m == nil {
			t.Fatalf("no %s in %s", key, path)
		}
		return string(m[1])
	}
	e := NewEasynews(val("username"), val("password"), false, false)
	q := Query{Header: os.Getenv("NZBLNK_EASYNEWS_HEADER"), Groups: strings.Fields(os.Getenv("NZBLNK_EASYNEWS_GROUPS")),
		Detail: func(s string) { t.Log(s) }}
	if d := os.Getenv("NZBLNK_EASYNEWS_DATE"); d != "" {
		if q.Date, err = time.ParseInLocation("02.01.2006", d, time.Local); err != nil {
			t.Fatal(err)
		}
	}
	t0 := time.Now()
	n, err := e.Search(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	segs := 0
	for _, f := range n.Files {
		segs += len(f.Segments)
	}
	t.Logf("NZB: %d files, %d segments in %s", n.Files.Len(), segs, time.Since(t0).Round(time.Millisecond))
	if out := os.Getenv("NZBLNK_EASYNEWS_OUT"); out != "" { // to compare it with another NZB
		text, err := nzbparser.Write(n)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(out, text, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
