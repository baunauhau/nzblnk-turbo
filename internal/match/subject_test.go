package match

import "testing"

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
