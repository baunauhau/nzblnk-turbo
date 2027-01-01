package match

import (
	"fmt"
	"strconv"
	"testing"
)

// TestSubjectNoFileCount: digits around "of" inside a file name are no file counter, and a
// subject without one says so.
func TestSubjectNoFileCount(t *testing.T) {
	for _, c := range []struct {
		subject       string
		file, total   int
		none          bool
		filename      string
		segment, segs int
	}{
		{`xy "abc77bes5676433of2393256.part2.rar" yEnc (01/82)`, 1, 1, true, "abc77bes5676433of2393256.part2.rar", 1, 82},
		{`Some Show - File 3 of 12 - "some.show.r01" yEnc (2/50)`, 3, 12, false, "some.show.r01", 2, 50},
		{`Some Show [3 of 12] "some.show.r01" yEnc (2/50)`, 3, 12, false, "some.show.r01", 2, 50},
		{`Some Show [3/12] - "some.show.r01" yEnc (2/50)`, 3, 12, false, "some.show.r01", 2, 50},
	} {
		s := ParseSubject(c.subject)
		if s.File != c.file || s.TotalFiles != c.total || s.NoFileCount != c.none || s.Filename != c.filename ||
			s.Segment != c.segment || s.TotalSegments != c.segs {
			t.Errorf("%q: %+v", c.subject, s)
		}
	}
}

// TestCompletenessUncounted: files without a file counter are one post that Complete
// never calls complete; Uncounted tells when all its files seen are.
func TestCompletenessUncounted(t *testing.T) {
	c := NewCompleteness()
	c.Add(`xy "abc.part1.rar" yEnc (1/2)`)
	c.Add(`xy "abc.part1.rar" yEnc (2/2)`)
	if c.Complete() {
		t.Fatal("complete without a file count")
	}
	if n, ok := c.Uncounted(); n != 1 || !ok {
		t.Fatalf("uncounted %d %v", n, ok)
	}
	c.Add(`xy "abc.part2.rar" yEnc (1/2)`)
	if n, ok := c.Uncounted(); n != 0 || ok {
		t.Fatalf("uncounted with a file part read: %d %v", n, ok)
	}
	if files, total := c.Files(); len(files) != 2 || total != 2 {
		t.Fatalf("files %v of %d", files, total)
	}
	c.Add(`xy [1/1] - "abc.nfo" yEnc (1/1)`) // a counted post comes first
	if files, total := c.Files(); len(files) != 1 || total != 1 || !c.Complete() {
		t.Fatalf("files %v of %d", files, total)
	}
}

// TestSubjectCacheSame: the tracker's cached parse gives exactly what ParseSubject gives.
func TestSubjectCacheSame(t *testing.T) {
	forms := []string{
		`[01/12] - "name.part01.rar" yEnc (%d/50)`,
		`Some Title [3/7] - "file.mkv" yEnc (%d/2000)`,
		`"file.nfo" yEnc (%d/1)`,
		`name.vol01+02.par2 (%d/9)`,
		`[PRiVATE]-[#a.b.x@EFNet]-[ Title ]-[3/9] "f.r00" (%d/88)`,
		`file 3 of 12 "a.7z.001" yEnc (%d/40)`,
		`(1/4) "b.rar" (%d/30)`,
		`"c (2/3).rar" yEnc (%d/30)`,
		`no quotes here (%d/5) trailing`,
		`two (%d/5) counters (7/9)`,
		`[%d/5] bracket only`,
		`"d.bin" yEnc ( %d / 7 )`,
		`"e.bin" yEnc (0%d/70)`,
	}
	var c subjectCache
	for _, f := range forms {
		for _, n := range []int{0, 1, 2, 3, 9, 10, 49, 50, 123} {
			s := fmt.Sprintf(f, n)
			if got, want := c.parse(s), ParseSubject(s); got != want {
				t.Errorf("%q:\n got %+v\nwant %+v", s, got, want)
			}
		}
	}
}

func FuzzSubjectCache(f *testing.F) {
	f.Add(`[01/12] - "name.part01.rar" yEnc (1/50)`, 7)
	f.Add(`"c (2/3).rar" yEnc (3/30)`, 2)
	f.Add(`x (1/2) y (3/4)`, 5)
	f.Fuzz(func(t *testing.T, s string, n int) {
		var c subjectCache
		c.parse(s) // (fills the cache from another segment number)
		a, b, _, ok := lastSegment(s)
		if ok {
			s = s[:a] + strconv.Itoa(max(n, 0)%100000) + s[b:]
		}
		if got, want := c.parse(s), ParseSubject(s); got != want {
			t.Fatalf("%q:\n got %+v\nwant %+v", s, got, want)
		}
	})
}

func BenchmarkAddSegments(b *testing.B) {
	for b.Loop() {
		c := NewCompleteness()
		for i := 1; i <= 1000; i++ {
			c.Add(fmt.Sprintf(`[01/12] - "name.part01.rar" yEnc (%d/1000)`, i))
		}
	}
}
