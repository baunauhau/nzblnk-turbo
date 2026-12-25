package nntp

import (
	"bytes"
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/baunauhau/nzblnk-turbo/internal/testkit"
)

// TestXZFallback: a server that refuses XFEATURE COMPRESS but offers XZHDR/XZVER (both
// formats) is read compressed, gives the same lines as a plain server, and its cut
// answers (the 4,096-byte bug) are recognised and asked for again, also pipelined.
func TestXZFallback(t *testing.T) {
	g := kitGroup()
	plain := start(t, testkit.Faults{})
	pc := dial(t, plain, false)
	wantHdr, wantOver := collect(t, pc, false, 1000, 5999), collect(t, pc, true, 1000, 2999)

	// yenc-blocks: answers in blocks of 700 articles (the real server: 10,000)
	for _, mode := range []string{"zlib", "yenc", "yenc-blocks"} {
		t.Run(mode, func(t *testing.T) {
			format, block := mode, 0
			if mode == "yenc-blocks" {
				format, block = "yenc", 700
			}
			s := testkit.Start(t, testkit.Options{User: "u", Pass: "p", MaxConns: 4, Groups: []testkit.Group{g},
				Faults: testkit.Faults{Compress4K: true}, XZ: format, YEncBlock: block})
			c := dial(t, s, true)
			if !c.Compressed() || !c.xzhdr || !c.xzver || c.terminator {
				t.Fatalf("compressed %v, xzhdr %v, xzver %v, terminator %v", c.Compressed(), c.xzhdr, c.xzver, c.terminator)
			}
			if got := collect(t, c, false, 1000, 5999); !reflect.DeepEqual(got, wantHdr) {
				t.Fatal("XZHDR lines differ from XHDR")
			}
			if got := collect(t, c, true, 1000, 2999); !reflect.DeepEqual(got, wantOver) {
				t.Fatal("XZVER lines differ from XOVER")
			}
			if s.Count("XHDR") != 0 || s.Count("XOVER") != 0 || s.Count("XZHDR") == 0 || s.Count("XZVER") == 0 {
				t.Fatalf("XHDR %d XOVER %d XZHDR %d XZVER %d", s.Count("XHDR"), s.Count("XOVER"), s.Count("XZHDR"), s.Count("XZVER"))
			}

			// cut answers: in the zlib format the compressed input holds ".\r\n" too
			for _, tc := range []struct {
				cmd, wire string
				minLen    int
			}{{"XHDR", "XZHDR", 4096}, {"XHDR", "XZHDR", 100_000}, {"XOVER", "XZVER", 4096}, {"XOVER", "XZVER", 100_000}} {
				a, b, ok := g.Find4K(tc.cmd, 6000, 14000, mode == "zlib", tc.minLen)
				if !ok {
					t.Fatalf("%s: no 4 KiB range", tc.cmd)
				}
				before := s.Count(tc.wire)
				collect(t, c, tc.cmd == "XOVER", a, b)
				if s.Count(tc.wire)-before < 2 {
					t.Fatalf("%s %d-%d: the cut answer was not re-requested", tc.wire, a, b)
				}
				if !c.Usable() {
					t.Fatal("connection unusable after a cut answer")
				}
			}

			// pipelined, with a cut range among others
			a, b, _ := g.Find4K("XHDR", 20000, 26000, mode == "zlib", 50_000)
			ranges := []Range{{1000, 1999}, {a, b}, {3000, 3500}}
			next := []int{1000, a, 3000}
			err := c.HeadersPipelined(context.Background(), ranges, func(i, n int, _ []byte) error {
				if n != next[i] {
					return fmt.Errorf("range %d: got %d, want %d", i, n, next[i])
				}
				next[i]++
				return nil
			})
			if err != nil || next[0] != 2000 || next[1] != b+1 || next[2] != 3501 {
				t.Fatalf("pipelined: %v, stopped at %v", err, next)
			}
			collect(t, c, true, 8000, 8100) // still in sync
		})
	}
}

// TestXZNotOffered: a server that refuses XFEATURE and lists no XZ commands is read plain.
func TestXZNotOffered(t *testing.T) {
	s := testkit.Start(t, testkit.Options{User: "u", Pass: "p", Groups: []testkit.Group{kitGroup()}, XZ: "zlib"})
	c := dial(t, s, false) // compression not asked for: no CAPABILITIES, no XZ
	collect(t, c, false, 1000, 1999)
	if c.Compressed() || s.Count("CAPABILITIES") != 0 || s.Count("XZHDR") != 0 {
		t.Fatalf("compressed %v, CAPABILITIES %d, XZHDR %d", c.Compressed(), s.Count("CAPABILITIES"), s.Count("XZHDR"))
	}
}

// TestYEnc: every byte value survives encoding (with dot stuffing) and decoding, and the
// =yend fields are read.
func TestYEnc(t *testing.T) {
	data := []byte{'.' - 42} // encodes to "." at the start of the first line
	for i := 0; i < 3; i++ {
		for b := 0; b < 256; b++ {
			data = append(data, byte(b))
		}
	}
	var got []byte
	stuffed := false
	for _, l := range testkit.YEncLines(data, 16) {
		if bytes.HasPrefix(l, []byte("..")) {
			stuffed, l = true, l[1:]
		}
		got = yDecode(got, l)
	}
	if !bytes.Equal(got, data) {
		t.Fatal("yEnc round trip differs")
	}
	if !stuffed {
		t.Fatal("no dot-stuffed line in the sample")
	}
	if size, crc, ok := yEndFields([]byte("=yend size=1234 part=1 pcrc32=0a0b0c0d")); size != 1234 || crc != 0x0a0b0c0d || !ok {
		t.Fatalf("size %d crc %x ok %v", size, crc, ok)
	}
}
