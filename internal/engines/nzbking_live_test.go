package engines

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestNZBKingLive searches the real NZBKing. Only with NZBLNK_NZBKING=<file with an
// [nzbking] username and password>, NZBLNK_NZBKING_HEADER and, optionally,
// NZBLNK_NZBKING_GROUPS (space separated) and NZBLNK_NZBKING_DATE (DD.MM.YYYY).
func TestNZBKingLive(t *testing.T) {
	path := os.Getenv("NZBLNK_NZBKING")
	if path == "" {
		t.Skip("NZBLNK_NZBKING not set")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	val := func(key string) string {
		m := regexp.MustCompile(`(?m)^\s*` + key + `\s*=\s*"?([^"\r\n]*)"?\s*$`).FindSubmatch(b)
		if m == nil {
			t.Fatalf("no %s in the file", key)
		}
		return string(m[1])
	}
	k := NewNZBKing(val("username"), val("password"))
	q := Query{Header: os.Getenv("NZBLNK_NZBKING_HEADER"), Groups: strings.Fields(os.Getenv("NZBLNK_NZBKING_GROUPS")),
		Detail: func(s string) { t.Log(s) }}
	if d := os.Getenv("NZBLNK_NZBKING_DATE"); d != "" {
		if q.Date, err = time.ParseInLocation("02.01.2006", d, time.Local); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	t0 := time.Now()
	n, err := k.Search(ctx, q)
	if err != nil {
		t.Fatalf("%v (%s)", err, time.Since(t0).Round(time.Millisecond))
	}
	var first int
	for _, f := range n.Files {
		if first == 0 || (f.Date > 0 && f.Date < first) {
			first = f.Date
		}
	}
	t.Logf("%d files, %d segments, first file %s, in %s", n.Files.Len(), n.Segments,
		time.Unix(int64(first), 0).UTC().Format("2006-01-02 15:04"), time.Since(t0).Round(time.Millisecond))
}
