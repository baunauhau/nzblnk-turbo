package index

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestSubjectKeys(t *testing.T) {
	for _, tc := range []struct {
		subject string
		want    []string
	}{
		{`abcdefghij - [01/14] - "SecretName123.par2" - 126,06 MB - yEnc (1/1)`, []string{"secretname123", "abcdefghij"}},
		{`abcdefghij - [02/14] - "SecretName123.part01.rar" - 126,06 MB - yEnc (3/69)`, []string{"secretname123", "abcdefghij"}},
		{`[097/182] "Some.Movie.2020.7z.097" (669/732)`, []string{"some.movie.2020"}},
		{`[03/40] "SecretName123.vol07+08.par2" yEnc (1/9)`, []string{"secretname123"}},
		{`RandomSubjectWithoutQuotes yEnc (12/99)`, []string{"randomsubjectwithoutquotes"}},
		{`(1/2)`, nil},
	} {
		if got := subjectKeys(tc.subject); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q: got %q, want %q", tc.subject, got, tc.want)
		}
	}
	if got := headerKeys("SecretName123"); !reflect.DeepEqual(got, []string{"secretname123"}) {
		t.Errorf("headerKeys: %q", got)
	}
	if got := headerKeys("(1/2)"); got != nil {
		t.Errorf("headerKeys of counters only: %q", got)
	}
}

// names seen once are not stored, names seen twice at the middle of their articles; a
// lookup finds them, a second flush adds nothing twice; the size limit stops writing
func TestHeaderIndex(t *testing.T) {
	dir := t.TempDir()
	ix := NewHeaderIndex(dir, "news.example.com:563", 100)
	c := ix.Collector("alt.binaries.test")
	for i := range 3 {
		c.Add(5_000_100+i, fmt.Appendf(nil, `[%d/3] "SecretName123.part%d.rar" yEnc (1/5)`, i+1, i+1))
	}
	for i := range 1000 {
		c.Add(12_000_000+i, fmt.Appendf(nil, `[1/1] "random%08d" yEnc (1/1)`, i))
	}
	c.Add(19_999_999, []byte(`[1/2] "OtherPost999.rar" yEnc (1/2)`))
	c.Add(20_000_001, []byte(`[2/2] "OtherPost999.r00" yEnc (1/2)`)) // other block
	added, full, err := c.Flush()
	if err != nil || full || added != 2 {
		t.Fatalf("added %d, full %v, err %v; want 2 names", added, full, err)
	}
	near := func(got []int, want int) bool { // positions are stored in steps of indexStep
		return len(got) == 1 && got[0]-want <= indexStep && want-got[0] <= indexStep
	}
	if got := ix.Lookup("alt.binaries.test", "SecretName123"); !near(got, 5_000_101) {
		t.Fatalf("lookup: %v", got)
	}
	if got := ix.Lookup("alt.binaries.test", "OtherPost999"); !near(got, 20_000_000) {
		t.Fatalf("lookup across blocks: %v", got)
	}
	if got := ix.Lookup("alt.binaries.test", "random00000001"); len(got) != 0 {
		t.Fatalf("a name seen once was stored: %v", got)
	}
	if got := ix.Lookup("alt.binaries.other", "SecretName123"); len(got) != 0 {
		t.Fatalf("other group: %v", got)
	}
	c2 := ix.Collector("alt.binaries.test")
	c2.Add(5_000_100, []byte(`[1/3] "SecretName123.part1.rar" yEnc (1/5)`))
	c2.Add(5_000_101, []byte(`[2/3] "SecretName123.part2.rar" yEnc (1/5)`))
	if added, _, _ := c2.Flush(); added != 0 {
		t.Fatalf("stored twice: %d", added)
	}
	c4 := ix.Collector("alt.binaries.test") // a newer observation replaces the position
	c4.Add(5_400_000, []byte(`[1/3] "SecretName123.part1.rar" yEnc (1/5)`))
	c4.Add(5_600_000, []byte(`[3/3] "SecretName123.part3.rar" yEnc (1/5)`))
	c4.Flush()
	if got := ix.Lookup("alt.binaries.test", "SecretName123"); !near(got, 5_500_000) {
		t.Fatalf("not replaced: %v", got)
	}

	small := NewHeaderIndex(t.TempDir(), "news.example.com:563", 1)
	small.maxBytes = 2 * indexRecord // two records
	c3 := small.Collector("alt.binaries.test")
	for i := range 10 {
		name := fmt.Appendf(nil, `"Name%04d.rar" (1/2)`, i)
		c3.Add(i*indexBlock, name) // one block per name
		c3.Add(i*indexBlock+1, name)
	}
	if added, full, _ := c3.Flush(); !full || added >= 10 {
		t.Fatalf("limit: added %d, full %v", added, full)
	}
}

func TestCollectorLimit(t *testing.T) {
	ix := NewHeaderIndex(t.TempDir(), "srv", 0)
	c := ix.Collector("g")
	c.limit = 10
	for i := range 30 { // flushes on its own every 10 names; each name seen twice in a row
		name := fmt.Appendf(nil, `"Name%04d.rar" (1/2)`, i/2)
		c.Add(1000+i, name)
	}
	c.mu.Lock()
	early := c.added
	c.mu.Unlock()
	// a flush in the middle of a pair loses that name (seen once on each side): 14 of 15
	if added, _, err := c.Flush(); early == 0 || added != 14 || err != nil {
		t.Fatalf("added %d (%d before the last flush), err %v", added, early, err)
	}
}

// TestPlainHashes: the one pass gives what the cuts give, for plain subjects and for those
// it leaves to them.
func TestPlainHashes(t *testing.T) {
	slow := func(subject string) []uint64 { // SubjectHashes without the fast path
		var out []uint64
		for _, k := range subjectKeys(subject) {
			out = append(out, keyHash(k))
		}
		return out
	}
	for _, s := range []string{"", "abc", "abcd", "yEnc", "YENC", "yEncy", "xyEnc", "yenc_", "Ab3xQ9zK2mP7vL0", "ABC_def_123",
		"9f86d081884c7d659a2feaa0c55ad015", "a b", "abc-def", "abc.def", "abc(1/2)", "ab\u00e4cd", "abc&amp;d", "abcd yEnc (1/3)"} {
		got, want := SubjectHashes(s), slow(s)
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%q: %v, the cuts give %v", s, got, want)
		}
		if _, ok := PlainHashes(s); ok != (s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_") == "") && s != "" {
			t.Errorf("%q: plain %v", s, ok)
		}
	}
}

func FuzzPlainHashes(f *testing.F) {
	f.Add("Ab3xQ9zK2mP7vL0")
	f.Add("yEnc")
	f.Fuzz(func(t *testing.T, s string) {
		var want []uint64
		for _, k := range subjectKeys(s) {
			want = append(want, keyHash(k))
		}
		if h, ok := PlainHashes(s); ok && fmt.Sprint(h) != fmt.Sprint(want) {
			t.Fatalf("%q: %v, the cuts give %v", s, h, want)
		}
	})
}
