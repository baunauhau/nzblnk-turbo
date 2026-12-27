package wrap

import (
	"strings"
	"testing"
)

func TestLines(t *testing.T) {
	long := "   Searching alt.binaries.test: articles 2079100000 to 2080460000 (1360001), starting at 2079800000"
	got := Lines(long, 79)
	want := []string{
		"   Searching alt.binaries.test: articles 2079100000 to 2080460000 (1360001),",
		"     starting at 2079800000",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("%q", got)
	}
	// a path longer than a line breaks inside it; nothing is lost
	path := "   Debug log: /home/user/.cache/nzblnk-turbo/logs/" + strings.Repeat("x", 90) + ".log"
	got = Lines(path, 40)
	joined := ""
	for i, l := range got {
		if len([]rune(l)) > 40 {
			t.Fatalf("line %d too wide: %q", i, l)
		}
		if i > 0 && !strings.HasPrefix(l, "     ") {
			t.Fatalf("line %d not indented: %q", i, l)
		}
		joined += strings.TrimLeft(l, " ")
	}
	if strings.ReplaceAll(strings.TrimLeft(path, " "), " ", "") != strings.ReplaceAll(joined, " ", "") {
		t.Fatalf("text lost: %q", got)
	}
	// colours take no columns; short lines and narrow widths stay as they are
	col := "\x1b[33m" + strings.Repeat("a", 79) + "\x1b[0m"
	if g := Lines(col, 79); len(g) != 1 {
		t.Fatalf("%q", g)
	}
	if g := Lines(long, 10); len(g) != 1 || g[0] != long {
		t.Fatalf("%q", g)
	}
	// no line is too wide; every word stays whole where the longest fits
	for _, w := range []int{20, 33, 50, 79} {
		for _, l := range Lines(long, w) {
			if len([]rune(l)) > w {
				t.Fatalf("width %d: %q", w, l)
			}
		}
		if w >= 33 && strings.Join(strings.Fields(strings.Join(Lines(long, w), " ")), " ") != strings.Join(strings.Fields(long), " ") {
			t.Fatalf("width %d changed the words: %q", w, Lines(long, w))
		}
	}
}
