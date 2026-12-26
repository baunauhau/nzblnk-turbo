package nzb

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Tensai75/nzbparser"
)

// post builds an NZB: files maps a file number to its parts (number -> message-id), of a
// post announcing total files with parts parts each.
func post(t *testing.T, total, parts int, files map[int]map[int]string) *nzbparser.Nzb {
	t.Helper()
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8" ?><nzb xmlns="http://www.newzbin.com/DTD/2003/nzb">`)
	for f := 1; f <= total; f++ {
		segs, ok := files[f]
		if !ok {
			continue
		}
		fmt.Fprintf(&b, `<file poster="p" date="1000" subject="Garden.Photos [%d/%d] - &quot;g.part%d.rar&quot; yEnc (1/%d)"><groups><group>alt.binaries.test</group></groups><segments>`, f, total, f, parts)
		for n, id := range segs {
			fmt.Fprintf(&b, `<segment bytes="100" number="%d">%s</segment>`, n, id)
		}
		b.WriteString(`</segments></file>`)
	}
	b.WriteString(`</nzb>`)
	n, err := nzbparser.ParseString(b.String())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func ids(file string, nums ...int) map[int]string {
	m := map[int]string{}
	for _, n := range nums {
		m[n] = fmt.Sprintf("%s-%d@x", file, n)
	}
	return m
}

func TestMergeSameArticles(t *testing.T) {
	// a source knew the first two files, partly; the other the rest of the same articles
	a := post(t, 3, 3, map[int]map[int]string{1: ids("a", 1, 2, 3), 2: ids("b", 1)})
	b := post(t, 3, 3, map[int]map[int]string{2: ids("b", 1, 2, 3), 3: ids("c", 1, 2, 3)})
	m, info := Merge(a, b)
	if info.Refused != "" || info.AddedFiles != 1 || info.FilledSegments != 2 || info.ReplacedFiles != 0 {
		t.Fatalf("%+v", info)
	}
	if !Complete(m) || m.Files.Len() != 3 || m.Segments != 9 {
		t.Fatalf("merged: %d files, %d/%d segments", m.Files.Len(), m.Segments, m.TotalSegments)
	}
	if a.Segments != 4 || len(a.Files[1].Segments) != 1 {
		t.Fatal("base changed")
	}
	// no file in common, but the same post (announced files): the files are added
	c := post(t, 3, 3, map[int]map[int]string{3: ids("c", 1, 2, 3)})
	if m, info := Merge(post(t, 3, 3, map[int]map[int]string{1: ids("a", 1, 2, 3)}), c); info.AddedFiles != 1 || m.Files.Len() != 2 {
		t.Fatalf("%+v", info)
	}
}

func TestMergeOtherUpload(t *testing.T) {
	a := post(t, 2, 3, map[int]map[int]string{1: ids("a", 1, 3)})
	// a re-post of the same file with other message-ids: never mixed, taken whole if more
	b := post(t, 2, 3, map[int]map[int]string{1: ids("re", 1, 2, 3)})
	m, info := Merge(a, b)
	if info.ReplacedFiles != 1 || info.FilledSegments != 0 || m.Files[0].Segments[0].Id != "re-1@x" || m.Segments != 3 {
		t.Fatalf("%+v %+v", info, m.Files[0].Segments)
	}
	if _, info := Merge(b, a); info.Changed() {
		t.Fatalf("less complete upload taken: %+v", info)
	}
	// conflicting part number in the same upload: base wins, one id per number
	c := post(t, 2, 3, map[int]map[int]string{1: {1: "a-1@x", 3: "other-3@x", 2: "a-2@x"}})
	m, info = Merge(a, c)
	if info.FilledSegments != 1 || m.Segments != 3 || m.Files[0].Segments[2].Id != "a-3@x" {
		t.Fatalf("%+v %+v", info, m.Files[0].Segments)
	}
}

func TestMergeRefused(t *testing.T) {
	a := post(t, 2, 3, map[int]map[int]string{1: ids("a", 1, 2, 3)})
	for name, b := range map[string]*nzbparser.Nzb{
		"other part count": post(t, 2, 4, map[int]map[int]string{1: ids("a", 1, 2, 3, 4), 2: ids("b", 1)}),
		"other announced":  post(t, 5, 3, map[int]map[int]string{2: ids("b", 1, 2, 3)}),
	} {
		m, info := Merge(a, b)
		if info.Refused == "" || info.Changed() || m.Segments != a.Segments {
			t.Errorf("%s: %+v", name, info)
		}
	}
	// another file under the same file number
	b := post(t, 2, 3, map[int]map[int]string{2: ids("b", 1, 2, 3)})
	b.Files[0].Number, b.Files[0].Filename = 1, "x.rar"
	if _, info := Merge(a, b); info.Refused == "" {
		t.Errorf("same number, other name: %+v", info)
	}
}
