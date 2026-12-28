package tiles

import (
	"bufio"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/nzb"
)

// The parts of one file differ only in the counter at the end: the cache gives every one
// the names computed alone.
func TestNameCache(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	pieces := []string{"[01/14]", " - ", "\"", "file", ".part01.rar", ".vol03+04.par2", " yEnc", "(1/2)", "(12/40)", "&amp;", "&#40;", " ",
		"Show.Name.S01E02", "[3/7]", "(", ")", "/", "1", "x264", "\xff", "\u00e4", "  ", "\t", "-", "(1/1)"}
	var c nameCache
	for i := 0; i < 200_000; i++ {
		var b strings.Builder
		for k := rng.Intn(8); k >= 0; k-- {
			b.WriteString(pieces[rng.Intn(len(pieces))])
		}
		s := b.String() + []string{"", " ", "  "}[rng.Intn(3)] + fmt.Sprintf("(%d/%d)", 1+rng.Intn(500), 1+rng.Intn(500))
		if got, want := c.hashes(s), subjectHashes(s); !slices.Equal(got, want) {
			t.Fatalf("%q: cache %v, alone %v", s, got, want)
		}
	}
}

// Saved overview lines (private, not in the repository): NZBL_OV_SAMPLE=dir with *.ov.
func TestNameCacheSample(t *testing.T) {
	dir := os.Getenv("NZBL_OV_SAMPLE")
	if dir == "" {
		t.Skip("NZBL_OV_SAMPLE not set")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.ov"))
	n := 0
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			t.Fatal(err)
		}
		var c nameCache
		sc := bufio.NewScanner(fh)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			o, err := nzb.ParseOverview(sc.Text())
			if err != nil {
				continue
			}
			n++
			if got, want := c.hashes(o.Subject), subjectHashes(o.Subject); !slices.Equal(got, want) {
				t.Fatalf("%s: %q: cache %v, alone %v", filepath.Base(f), o.Subject, got, want)
			}
		}
		fh.Close()
	}
	t.Logf("%d lines compared", n)
}

// The work per line of a read, as before (a copy, names alone) and now (in place, cache),
// on saved lines: NZBL_OV_SAMPLE=dir with *.ov.
func BenchmarkLinesSample(b *testing.B) {
	dir := os.Getenv("NZBL_OV_SAMPLE")
	if dir == "" {
		b.Skip("NZBL_OV_SAMPLE not set")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.ov"))
	var lines [][]byte
	for _, f := range files {
		fh, _ := os.Open(f)
		sc := bufio.NewScanner(fh)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for k := 0; sc.Scan() && k < 100_000; k++ {
			lines = append(lines, slices.Clone(sc.Bytes()))
		}
		fh.Close()
	}
	b.Run("before", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			line := lines[i%len(lines)]
			if o, err := nzb.ParseOverview(string(line)); err == nil {
				_ = seenLine{subjectHashes(o.Subject), index.FirstSegment(o.Subject), o.Date, o.Number}
			}
		}
	})
	b.Run("now", func(b *testing.B) {
		var c nameCache
		for i := 0; i < b.N; i++ {
			line := lines[i%len(lines)]
			if o, err := nzb.ParseOverview(unsafe.String(&line[0], len(line))); err == nil {
				_ = seenLine{c.hashes(o.Subject), index.FirstSegment(o.Subject), o.Date, o.Number}
			}
		}
	})
}
