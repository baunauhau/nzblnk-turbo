package par2

import (
	"bytes"
	"fmt"
	"hash/crc32"
	"os"
	"sort"
	"testing"
)

// testdata/test.par2: made by par2create from three random files (test.part1.rar 300,000
// bytes, test.part2.rar 200,000, "test sample.nfo" 1,234).
func TestFiles(t *testing.T) {
	data, err := os.ReadFile("testdata/test.par2")
	if err != nil {
		t.Fatal(err)
	}
	fs, err := Files(data)
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(fs, func(i, j int) bool { return fs[i].Name < fs[j].Name })
	if got := fmt.Sprint(fs); got != "[{test sample.nfo 1234} {test.part1.rar 300000} {test.part2.rar 200000}]" {
		t.Fatal(got)
	}
	// the main packet and the file descriptions come first: a third of the file is enough
	if fs, err := Files(data[:len(data)/3]); err != nil || len(fs) != 3 {
		t.Fatalf("a third: %v %v", fs, err)
	}
	// cut off before them: not a whole list
	if _, err := Files(data[:200]); err != ErrNoSet {
		t.Fatalf("cut: %v", err)
	}
}

// yenc encodes data as one part of a yEnc post (lines of 128).
func yenc(data []byte, part, parts int, begin int64, total int) [][]byte {
	var out [][]byte
	if parts > 1 {
		out = append(out, []byte(fmt.Sprintf("=ybegin part=%d total=%d line=128 size=%d name=test.par2", part, parts, total)),
			[]byte(fmt.Sprintf("=ypart begin=%d end=%d", begin+1, begin+int64(len(data)))))
	} else {
		out = append(out, []byte(fmt.Sprintf("=ybegin line=128 size=%d name=test.par2", len(data))))
	}
	var l []byte
	for _, b := range data {
		c := b + 42
		if c == 0 || c == '\n' || c == '\r' || c == '=' || len(l) == 0 && (c == '.' || c == ' ' || c == '\t') {
			l = append(l, '=', c+64)
		} else {
			l = append(l, c)
		}
		if len(l) >= 128 {
			out, l = append(out, l), nil
		}
	}
	if len(l) > 0 {
		out = append(out, l)
	}
	out = append(out, []byte(fmt.Sprintf("=yend size=%d part=%d pcrc32=%08x", len(data), part, crc32.ChecksumIEEE(data))))
	return out
}

func TestYEncParts(t *testing.T) {
	data, _ := os.ReadFile("testdata/test.par2")
	half := len(data) / 2
	var whole []byte
	for i, p := range [][]byte{data[:half], data[half:]} {
		got, begin, err := YEnc(yenc(p, i+1, 2, int64(i*half), len(data)))
		if err != nil || begin != int64(i*half) || !bytes.Equal(got, p) {
			t.Fatalf("part %d: begin %d, err %v, equal %v", i+1, begin, err, bytes.Equal(got, p))
		}
		whole = append(whole, got...)
	}
	if fs, err := Files(whole); err != nil || len(fs) != 3 {
		t.Fatalf("%v %v", fs, err)
	}
	// a byte changed: the CRC says so
	lines := yenc(data[:half], 1, 2, 0, len(data))
	lines[3][5]++
	if _, _, err := YEnc(lines); err == nil {
		t.Fatal("changed part accepted")
	}
	if _, _, err := YEnc([][]byte{[]byte("hello")}); err != ErrNotYEnc {
		t.Fatal(err)
	}
}
