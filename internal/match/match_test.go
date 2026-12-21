package match

import "testing"

func TestParseSubject(t *testing.T) {
	for _, tc := range []struct {
		in                 string
		header, file, base string
		f, tf, seg, tseg   int
	}{
		{`My.Post.2024 [01/15] - "my.post.part01.rar" yEnc (1/80)`, "My.Post.2024", "my.post.part01.rar", "my.post", 1, 15, 1, 80},
		{`[3/7] - "abcDEF123.7z.003" yEnc (12/40) 52428800`, "abcDEF123", "abcDEF123.7z.003", "abcDEF123", 3, 7, 12, 40},
		{`abc123xyz [10/12] - "abc123xyz.vol07+08.par2" yEnc (1/3)`, "abc123xyz", "abc123xyz.vol07+08.par2", "abc123xyz", 10, 12, 1, 3},
		{`"single.file.mkv" yEnc (5/9)`, "single.file", "single.file.mkv", "single.file", 1, 1, 5, 9},
		// odd forms: kept exactly as the original parser returns them
		{`Some Text - File 2 of 4 - "a.b.nfo"`, "", "", "", 1, 1, 1, 1},
		{`no counters here`, "", "", "", 1, 1, 1, 1},
	} {
		s := ParseSubject(tc.in)
		if s.Header != tc.header || s.Filename != tc.file || s.Basefilename != tc.base ||
			s.File != tc.f || s.TotalFiles != tc.tf || s.Segment != tc.seg || s.TotalSegments != tc.tseg {
			t.Errorf("%s:\n got %+v", tc.in, s)
		}
	}
}

func TestNormalizeAndMatch(t *testing.T) {
	if got := string(Normalize([]byte("  Hörbuch-Sammlung \t – 2023 "), nil)); got != "hrbuch-sammlung 2023" {
		t.Fatalf("normalize %q", got)
	}
	m := NewMatcher("Hörbuch-Sammlung – 2023")
	for s, want := range map[string]bool{
		`[1/3] - "Hrbuch-Sammlung  2023.part1.rar" yEnc (1/9)`: true,
		`[1/3] - "HRBUCH-SAMMLUNG 2023.nfo"`:                   true,
		`[1/3] - "Hrbuch-Sammlung 2022.nfo"`:                   false,
	} {
		if m.Match([]byte(s)) != want {
			t.Errorf("match %q = %v", s, !want)
		}
	}
	if NewMatcher("  ").Match([]byte("anything")) {
		t.Fatal("empty header matches")
	}
}

func TestCompleteness(t *testing.T) {
	c := NewCompleteness()
	add := func(file, seg int) {
		c.Add(`Post [` + itoa(file) + `/2] - "post.part` + itoa(file) + `.rar" yEnc (` + itoa(seg) + `/3)`)
	}
	add(1, 1)
	add(1, 2)
	add(1, 3)
	add(2, 1)
	if f, tot := c.Progress(); f != 1 || tot != 2 || c.Complete() {
		t.Fatalf("progress %d/%d complete %v", f, tot, c.Complete())
	}
	add(2, 3)
	add(2, 2)
	add(2, 2) // duplicate
	if f, tot := c.Progress(); f != 2 || tot != 2 || !c.Complete() {
		t.Fatalf("progress %d/%d complete %v", f, tot, c.Complete())
	}
}

func itoa(n int) string { return string(rune('0' + n)) }
