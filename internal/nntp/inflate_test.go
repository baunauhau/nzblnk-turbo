package nntp

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"testing"
)

// chunky hands its data in pieces of random size (1 to 300 bytes), so the window the
// fence sees ends anywhere: in the middle of a DATE line too.
type chunky struct {
	p   []byte
	rnd *rand.Rand
}

func (c *chunky) Read(p []byte) (int, error) {
	if len(c.p) == 0 {
		return 0, io.EOF
	}
	n := min(len(p), len(c.p), 1+c.rnd.Intn(300))
	copy(p, c.p[:n])
	c.p = c.p[n:]
	return n, nil
}

// stream: a compressed answer of n lines whose bytes hold many '1's (and "111 ").
func stream(t *testing.T, rnd *rand.Rand, n int) ([]byte, []string) {
	var plain bytes.Buffer
	var lines []string
	for i := range n {
		l := fmt.Sprintf("%d\t111 %x 1111 %d", i, rnd.Uint64(), rnd.Int63())
		lines = append(lines, l)
		plain.WriteString(l + "\r\n")
	}
	plain.WriteString(".\r\n")
	var z bytes.Buffer
	w, _ := zlib.NewWriterLevel(&z, rnd.Intn(9)+1)
	w.Write(plain.Bytes())
	w.Close()
	return z.Bytes(), lines
}

const dateLine = "111 20261228030000\r\n"

func TestInflaterFence(t *testing.T) {
	for _, noSum := range []bool{false, true} {
		t.Run(fmt.Sprintf("noSum=%v", noSum), func(t *testing.T) { inflaterFence(t, noSum) })
	}
}

func inflaterFence(t *testing.T, noSum bool) {
	rnd := rand.New(rand.NewSource(1))
	c := &Conn{r: bufio.NewReaderSize(nil, 64*1024), noSum: noSum}
	for round := range 300 {
		z, lines := stream(t, rnd, 1+rnd.Intn(3000))
		var data []byte
		cut := -1
		dup := false
		switch round % 3 {
		case 0: // whole
			data = append(append([]byte{}, z...), dateLine...)
		case 1: // cut by the server, anywhere
			cut = rnd.Intn(len(z))
			data = append(append([]byte{}, z[:cut]...), dateLine...)
		case 2: // the checksum twice
			dup = true
			data = append(append(append([]byte{}, z...), z[len(z)-4:]...), dateLine...)
		}
		data = append(data, "211 next\r\n"...)
		c.r.Reset(&chunky{data, rnd})
		c.broken = false
		var got []string
		err := c.readCompressed(func(l []byte) error { got = append(got, string(l)); return nil })
		if cut >= 0 {
			if !errors.Is(err, errTruncated) {
				t.Fatalf("round %d cut at %d of %d: %v", round, cut, len(z), err)
			}
		} else if err != nil || len(got) != len(lines) || got[len(got)-1] != lines[len(lines)-1] {
			t.Fatalf("round %d: %v, %d of %d lines", round, err, len(got), len(lines))
		}
		for i, l := range got {
			if l != lines[i] {
				t.Fatalf("round %d line %d: %q, want %q", round, i, l, lines[i])
			}
		}
		if dup && !bytes.Equal(c.lastSum, z[len(z)-4:]) {
			t.Fatalf("round %d: checksum %x, want %x", round, c.lastSum, z[len(z)-4:])
		}
		code, _, err := c.status()
		if err != nil || code != 111 {
			t.Fatalf("round %d: after the stream %d %v", round, code, err)
		}
		if l, _ := c.r.ReadString('\n'); l != "211 next\r\n" {
			t.Fatalf("round %d: then %q", round, l)
		}
		c.lastSum = nil
	}
}
