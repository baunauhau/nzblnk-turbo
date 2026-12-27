package stats

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Tensai75/nzbparser"
)

func post() *nzbparser.Nzb {
	n := &nzbparser.Nzb{Files: nzbparser.NzbFiles{
		{Groups: []string{"alt.binaries.Test", "alt.binaries.other"}, Date: 1_700_000_100, Segments: nzbparser.NzbSegments{{Number: 1, Bytes: 700_000}}},
		{Groups: []string{"alt.binaries.test"}, Date: 1_700_000_000, Segments: nzbparser.NzbSegments{{Number: 1, Bytes: 800_000}}},
	}}
	nzbparser.ScanNzbFile(n)
	return n
}

func TestLog(t *testing.T) {
	dir := t.TempDir()
	r := Record{Header: "Some Post", Outcome: "complete", Seconds: 4.2,
		Spans: []Span{{Group: "alt.binaries.test", Articles: 1234, Rate: 50}}}
	r.SetPost(post())
	if r.PostTime != "2023-11-14 22:13" || r.SpanSeconds != 100 || r.Segments != 2 || len(r.PostGroups) != 2 {
		t.Fatalf("%+v", r)
	}
	if err := (Log{Dir: dir}).Add(r); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "found.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("found.jsonl written without Found: %v", err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "widths.tsv"))
	want := WidthsHeader + "alt.binaries.other\t1700000000\t2\t1500000\t100\t0\t0\n" +
		"alt.binaries.test\t1700000000\t2\t1500000\t100\t1234\t50\n"
	if string(b) != want || strings.Contains(string(b), "Some Post") {
		t.Fatalf("%q", b)
	}
	if err := (Log{Dir: dir, Found: true}).Add(r); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "found.jsonl"))
	var got Record
	if err := json.Unmarshal(b, &got); err != nil || got.Header != "Some Post" || got.Spans[0].Articles != 1234 {
		t.Fatalf("%v %s", err, b)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "found.jsonl")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	// nothing found: no width, but logged
	if err := (Log{Dir: dir, Found: true}).Add(Record{Header: "Gone", Outcome: "nothing", Time: time.Now()}); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "widths.tsv"))
	if strings.Count(string(b), "\n") != 5 { // header + 2 + 2
		t.Fatalf("%q", b)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "found.jsonl"))
	if strings.Count(string(b), "\n") != 2 || !strings.Contains(string(b), `"outcome":"nothing"`) {
		t.Fatalf("%s", b)
	}
}

func TestWidthsCut(t *testing.T) {
	dir := t.TempDir()
	r := Record{Outcome: "complete"}
	r.SetPost(post())
	l := Log{Dir: dir, MaxWidthBytes: 400}
	for range 20 {
		if err := l.Add(r); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := os.ReadFile(filepath.Join(dir, "widths.tsv"))
	if len(b) > 800 || !strings.HasPrefix(string(b), WidthsHeader) {
		t.Fatalf("%d bytes: %q", len(b), b)
	}
}
