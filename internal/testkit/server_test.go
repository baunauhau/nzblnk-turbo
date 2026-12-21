package testkit

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

// client is a minimal raw NNTP client for testing the fake server itself.
type client struct {
	t *testing.T
	c net.Conn
	r *bufio.Reader
}

func dial(t *testing.T, s *Server) *client {
	t.Helper()
	c, err := net.Dial("tcp", s.Addr())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	cl := &client{t: t, c: c, r: bufio.NewReader(c)}
	if st := cl.status(); !strings.HasPrefix(st, "200") {
		t.Fatalf("greeting %q", st)
	}
	return cl
}

func (cl *client) status() string {
	cl.c.SetReadDeadline(time.Now().Add(2 * time.Second))
	l, err := cl.r.ReadString('\n')
	if err != nil {
		cl.t.Fatalf("status: %v", err)
	}
	return strings.TrimRight(l, "\r\n")
}

func (cl *client) cmd(c string) string {
	fmt.Fprintf(cl.c, "%s\r\n", c)
	return cl.status()
}

// plainBody reads an uncompressed multi-line body.
func (cl *client) plainBody() []string {
	var out []string
	for {
		l := cl.status()
		if l == "." {
			return out
		}
		out = append(out, l)
	}
}

// terminatedBody reads a TERMINATOR stream; finished=false if it never ends.
func (cl *client) terminatedBody(wait time.Duration) (lines []string, finished bool) {
	cl.c.SetReadDeadline(time.Now().Add(wait))
	zr, err := zlib.NewReader(cl.r)
	if err != nil {
		return nil, false
	}
	data, err := io.ReadAll(zr)
	text := strings.TrimSuffix(string(data), ".\r\n")
	for _, l := range strings.Split(text, "\r\n") {
		if l != "" {
			lines = append(lines, l)
		}
	}
	return lines, err == nil && strings.HasSuffix(string(data), "\r\n.\r\n")
}

func testGroup() Group { return Group{Name: "alt.binaries.test", First: 1000, Last: 9000} }

func TestPlainAnswers(t *testing.T) {
	s := Start(t, Options{User: "u", Pass: "p", Groups: []Group{testGroup()}})
	cl := dial(t, s)
	if st := cl.cmd("GROUP alt.binaries.test"); !strings.HasPrefix(st, "480") {
		t.Fatalf("no login: %q", st)
	}
	cl.cmd("AUTHINFO USER u")
	if st := cl.cmd("AUTHINFO PASS wrong"); !strings.HasPrefix(st, "481") {
		t.Fatalf("wrong password: %q", st)
	}
	cl.cmd("AUTHINFO USER u")
	if st := cl.cmd("AUTHINFO PASS p"); !strings.HasPrefix(st, "281") {
		t.Fatalf("login: %q", st)
	}
	if st := cl.cmd("GROUP alt.binaries.test"); st != "211 8001 1000 9000 alt.binaries.test" {
		t.Fatalf("group: %q", st)
	}
	if st := cl.cmd("XHDR Subject 1000-1009"); !strings.HasPrefix(st, "221") {
		t.Fatalf("xhdr: %q", st)
	}
	if lines := cl.plainBody(); len(lines) != 10 || !strings.HasPrefix(lines[0], "1000 ") {
		t.Fatalf("xhdr lines: %d %q", len(lines), lines)
	}
	cl.cmd("XOVER 8995-")
	if lines := cl.plainBody(); len(lines) != 6 || strings.Count(lines[0], "\t") != 7 {
		t.Fatalf("xover: %q", lines)
	}
	if st := cl.cmd("DATE"); !strings.HasPrefix(st, "111 ") || len(st) != 18 {
		t.Fatalf("date: %q", st)
	}
	if s.Count("XHDR") != 1 || s.Count("XOVER") != 1 {
		t.Fatalf("counts: %d %d", s.Count("XHDR"), s.Count("XOVER"))
	}
}

func TestConnectionLimit(t *testing.T) {
	s := Start(t, Options{MaxConns: 1, Groups: []Group{testGroup()}})
	dial(t, s)
	c, err := net.Dial("tcp", s.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	l, _ := bufio.NewReader(c).ReadString('\n')
	if !strings.HasPrefix(l, "502") {
		t.Fatalf("second connection: %q", l)
	}
}

// TestCompress4K replays the provider fault measured on 21 December 2026: an answer whose
// compressor input is a multiple of 4,096 bytes never ends; the next command is answered.
func TestCompress4K(t *testing.T) {
	g := testGroup()
	for _, cmd := range []string{"XHDR", "XOVER"} {
		for _, term := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s-terminator=%v", cmd, term), func(t *testing.T) {
				a, b, ok := g.Find4K(cmd, 2000, 2600, term, 8192)
				if !ok {
					t.Fatal("no 4 KiB range found")
				}
				s := Start(t, Options{Groups: []Group{g}, Faults: Faults{Compress4K: true}})
				cl := dial(t, s)
				cl.cmd("GROUP alt.binaries.test")
				mode := "XFEATURE COMPRESS GZIP"
				if term {
					mode += " TERMINATOR"
				}
				if st := cl.cmd(mode); !strings.HasPrefix(st, "290") {
					t.Fatalf("compress: %q", st)
				}
				req := func(x, y int) string {
					if cmd == "XHDR" {
						return fmt.Sprintf("XHDR Subject %d-%d", x, y)
					}
					return fmt.Sprintf("XOVER %d-%d", x, y)
				}
				// one article more: complete
				if st := cl.cmd(req(a, b+1)); !strings.Contains(st, "[COMPRESS=GZIP]") {
					t.Fatalf("status %q", st)
				}
				if term {
					if lines, fin := cl.terminatedBody(2 * time.Second); !fin || len(lines) != b+1-a+1 {
						t.Fatalf("control range: finished=%v, %d lines", fin, len(lines))
					}
				} else {
					raw := readUntilStatus(t, cl, "DATE")
					if !finished(raw) {
						t.Fatal("control range not finished")
					}
				}
				// the exact 4 KiB range: unfinished; the next command is still answered
				cl.cmd(req(a, b))
				raw := readUntilStatus(t, cl, "DATE")
				if finished(raw) {
					t.Fatalf("range %d-%d (%d bytes) was finished", a, b, g.AnswerLen(cmd, a, b, term))
				}
			})
		}
	}
}

// readUntilStatus sends cmd and returns the bytes received before its status line.
func readUntilStatus(t *testing.T, cl *client, cmd string) []byte {
	t.Helper()
	fmt.Fprintf(cl.c, "%s\r\n", cmd)
	cl.c.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
	data, err := io.ReadAll(cl.r)
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("read: %v", err)
	}
	i := bytes.LastIndex(data, []byte("111 "))
	if i < 0 || !bytes.HasSuffix(data, []byte("\r\n")) {
		t.Fatalf("no answer to %s after the stream: %q", cmd, data[max(0, len(data)-40):])
	}
	return data[:i]
}

// finished reports whether raw holds a complete zlib stream (plus an optional ".\r\n").
func finished(raw []byte) bool {
	zr, err := zlib.NewReader(bytes.NewReader(raw))
	if err != nil {
		return false
	}
	_, err = io.Copy(io.Discard, zr)
	return err == nil
}

func TestStall(t *testing.T) {
	s := Start(t, Options{Groups: []Group{testGroup()}, Faults: Faults{
		Stall: func(cmd string, first, last int) (int, bool) { return 3, first == 5000 },
	}})
	cl := dial(t, s)
	cl.cmd("GROUP alt.binaries.test")
	cl.cmd("XHDR Subject 5000-5099")
	var got []string
	cl.c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	for {
		l, err := cl.r.ReadString('\n')
		if err != nil {
			break
		}
		got = append(got, l)
	}
	if len(got) != 3 {
		t.Fatalf("want 3 lines before the stall, got %d", len(got))
	}
	// other ranges are fine on a new connection
	cl2 := dial(t, s)
	cl2.cmd("GROUP alt.binaries.test")
	cl2.cmd("XHDR Subject 6000-6099")
	if n := len(cl2.plainBody()); n != 100 {
		t.Fatalf("other range: %d lines", n)
	}
}

func TestParseRange(t *testing.T) {
	for _, tc := range []struct {
		in   string
		a, b int
	}{{"5", 5, 5}, {"5-9", 5, 9}, {"5-", 5, 100}} {
		a, b, err := ParseRange(tc.in, 100)
		if err != nil || a != tc.a || b != tc.b {
			t.Fatalf("%s: %d %d %v", tc.in, a, b, err)
		}
	}
	if _, _, err := ParseRange("x-1", 100); err == nil {
		t.Fatal("bad range accepted")
	}
}
