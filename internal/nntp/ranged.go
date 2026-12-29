package nntp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// ErrCut is returned when the server cuts the compressed answer for a single article
// (its line alone hits the 4 KiB fault); the caller may treat that article as missing.
var ErrCut = errors.New("nntp: server cut the compressed answer")

// errTruncated: the server ended a compressed answer without finishing the stream. One
// large provider does this when the uncompressed answer is an exact multiple of 4,096
// bytes; the next command is answered normally.
var errTruncated = errors.New("nntp: compressed answer not finished")

// maxRecoveries limits re-requests after cut answers per call (each cut costs ~1/4096).
const maxRecoveries = 32

// Headers reads the Subject header of the articles first..last (XHDR) and calls fn for
// each line in ascending order, exactly once per article. Cut compressed answers are
// re-requested. An error from fn stops the call after the current answer has been read.
func (c *Conn) Headers(ctx context.Context, first, last int, fn func(num int, subject []byte) error) error {
	return c.Header(ctx, "Subject", first, last, fn)
}

// Header is Headers for any header field (e.g. "Date").
func (c *Conn) Header(ctx context.Context, name string, first, last int, fn func(num int, value []byte) error) error {
	return c.ranged(ctx, "XHDR "+name, first, last, func(num int, line []byte) error {
		_, rest, _ := bytes.Cut(line, []byte{' '})
		return fn(num, rest)
	})
}

// Overview reads the overview lines of the articles first..last (XOVER); fn gets the whole
// line including the article number.
func (c *Conn) Overview(ctx context.Context, first, last int, fn func(num int, line []byte) error) error {
	return c.ranged(ctx, "XOVER", first, last, fn)
}

type span struct{ a, b int }

// Range is an inclusive range of article numbers.
type Range struct{ First, Last int }

// HeadersPipelined requests the Subject header of several ranges at once and reads the
// answers in order, so the server works on the next while the current one arrives. fn
// gets the index of the range. Cut answers are completed afterwards, one at a time.
func (c *Conn) HeadersPipelined(ctx context.Context, ranges []Range, fn func(i, num int, subject []byte) error) error {
	return c.pipelined(ctx, "XHDR Subject", ranges, func(i, num int, line []byte) error {
		_, rest, _ := bytes.Cut(line, []byte{' '})
		return fn(i, num, rest)
	}, nil)
}

// OverviewPipelined is HeadersPipelined for XOVER; fn gets whole lines.
func (c *Conn) OverviewPipelined(ctx context.Context, ranges []Range, fn func(i, num int, line []byte) error) error {
	return c.pipelined(ctx, "XOVER", ranges, fn, nil)
}

// OverviewEach is OverviewPipelined that calls done(i) as soon as range i has been read
// completely (cut answers completed included), before the call returns.
func (c *Conn) OverviewEach(ctx context.Context, ranges []Range, fn func(i, num int, line []byte) error, done func(i int)) error {
	return c.pipelined(ctx, "XOVER", ranges, fn, done)
}

func (c *Conn) pipelined(ctx context.Context, cmd string, ranges []Range, fn func(int, int, []byte) error, done func(int)) (err error) {
	defer c.abortOnDone(ctx, &err)()
	wire, xz := c.wire(cmd)
	var cmds []string
	for _, r := range ranges {
		if r.First <= r.Last {
			cmds = append(cmds, fmt.Sprintf("%s %d-%d", wire, r.First, r.Last))
			if c.sentinel(xz) {
				cmds = append(cmds, "DATE")
			}
		}
	}
	if err := c.send(cmds...); err != nil {
		return err
	}
	type rest struct {
		i    int
		a, b int
	}
	var cut []rest
	var cbErr error
	finish := func(i int) {
		if done != nil && cbErr == nil {
			done(i)
		}
	}
	for i, r := range ranges {
		if r.First > r.Last {
			finish(i)
			continue
		}
		cuts := len(cut)
		seen := r.First - 1
		err := c.readAnswer(xz, func(line []byte) error {
			n, ok := leadingNumber(line)
			if !ok || n <= seen || n > r.Last {
				return nil
			}
			seen = n
			if cbErr != nil {
				return nil
			}
			cbErr = fn(i, n, line)
			return nil
		})
		switch {
		case errors.Is(err, errTruncated):
			switch {
			case seen >= r.Last:
			case seen < r.First && r.First < r.Last:
				// nothing came: the same range would be cut again (the fault goes by the
				// answer's size), so its halves are asked for at once
				mid := r.First + (r.Last-r.First)/2
				cut = append(cut, rest{i, r.First, mid}, rest{i, mid + 1, r.Last})
			default:
				cut = append(cut, rest{i, seen + 1, r.Last})
			}
		case err != nil:
			return err
		}
		if len(cut) == cuts {
			finish(i)
		}
	}
	if cbErr != nil {
		return cbErr
	}
	for k, r := range cut {
		i := r.i
		if err := c.ranged(ctx, cmd, r.a, r.b, func(n int, line []byte) error { return fn(i, n, line) }); err != nil {
			return err
		}
		if k+1 == len(cut) || cut[k+1].i != i {
			finish(i)
		}
	}
	return nil
}

func (c *Conn) ranged(ctx context.Context, cmd string, first, last int, fn func(int, []byte) error) (err error) {
	if first > last {
		return nil
	}
	defer c.abortOnDone(ctx, &err)()
	wire, xz := c.wire(cmd)
	todo := []span{{first, last}}
	recoveries := 0
	for len(todo) > 0 {
		s := todo[0]
		todo = todo[1:]
		seen := s.a - 1
		err := c.fetch(fmt.Sprintf("%s %d-%d", wire, s.a, s.b), xz, func(line []byte) error {
			n, ok := leadingNumber(line)
			if !ok || n <= seen || n > s.b {
				return nil // not ours or already delivered
			}
			seen = n
			return fn(n, line)
		})
		if !errors.Is(err, errTruncated) {
			if err != nil {
				return err
			}
			continue
		}
		if recoveries++; recoveries > maxRecoveries {
			return fmt.Errorf("%w: %d times in %s %d-%d", ErrCut, recoveries, cmd, first, last)
		}
		switch {
		case seen >= s.b:
		case seen >= s.a: // progress: ask for the rest (a different length)
			todo = append([]span{{seen + 1, s.b}}, todo...)
		case s.a == s.b:
			return fmt.Errorf("%w: %s %d", ErrCut, cmd, s.a)
		default: // nothing came: the same range would be cut again, so halve it
			mid := s.a + (s.b-s.a)/2
			todo = append([]span{{s.a, mid}, {mid + 1, s.b}}, todo...)
		}
	}
	return nil
}

// wire is the command sent for cmd ("XHDR <field>" or "XOVER"): its compressed XZ variant
// where that replaces XFEATURE (xz true), else cmd itself.
func (c *Conn) wire(cmd string) (string, bool) {
	switch {
	case c.terminator:
	case c.xzhdr && strings.HasPrefix(cmd, "XHDR "):
		return "XZHDR " + cmd[5:], true
	case c.xzver && cmd == "XOVER":
		return "XZVER", true
	}
	return cmd, false
}

// sentinel: a request is followed by DATE when its answer comes compressed.
func (c *Conn) sentinel(xz bool) bool { return c.terminator || xz }

// fetch sends one multi-line request and passes each line to fn. A compressed request is
// followed by DATE: if its answer shows up before the stream has ended, the server cut
// the answer (errTruncated).
func (c *Conn) fetch(cmdline string, xz bool, fn func([]byte) error) error {
	var err error
	if c.sentinel(xz) {
		err = c.send(cmdline, "DATE")
	} else {
		err = c.send(cmdline)
	}
	if err != nil {
		return err
	}
	return c.readAnswer(xz, fn)
}

// readAnswer reads one answer to a request sent by fetch or pipelined, including the
// DATE answer that follows it on a compressing connection. xz: the request was XZHDR or
// XZVER, whose answers are compressed even without the [COMPRESS=GZIP] mark.
func (c *Conn) readAnswer(xz bool, fn func([]byte) error) error {
	code, line, err := c.status()
	if err != nil {
		return err
	}
	var bodyErr error
	switch code {
	case 221, 224:
		switch {
		case xz && c.yEncNext():
			bodyErr = c.readYEnc(fn)
		case xz, strings.Contains(line, "[COMPRESS=GZIP]"):
			bodyErr = c.readCompressed(fn)
		default:
			bodyErr = c.readPlain(fn)
		}
	case 423, 420: // no articles in the range
	default:
		bodyErr = &ProtocolError{code, line}
	}
	if !c.Usable() {
		return bodyErr
	}
	if c.sentinel(xz) {
		if code, line, err := c.status(); err != nil {
			return err
		} else if code != 111 {
			return c.fail(fmt.Errorf("expected the DATE answer, got %q", line))
		}
	}
	return bodyErr
}

// readPlain reads a dot-terminated body.
func (c *Conn) readPlain(fn func([]byte) error) error {
	var cbErr error
	var long []byte
	for {
		line, err := readLine(c.r, &long)
		if err != nil {
			return c.fail(err)
		}
		if len(line) == 1 && line[0] == '.' {
			return cbErr
		}
		if len(line) > 0 && line[0] == '.' {
			line = line[1:]
		}
		if cbErr == nil {
			cbErr = fn(line)
		}
	}
}

// readCompressed reads a TERMINATOR stream: zlib data containing the lines and the final
// ".\r\n". The inflater's fence makes the decompressor stop where DATE's answer begins.
func (c *Conn) readCompressed(fn func([]byte) error) error {
	if c.inf == nil {
		c.inf = &inflater{noSum: c.noSum}
	}
	z := c.inf
	defer z.f.take() // the bytes used leave c.r before anyone reads on
	if err := z.open(c.r); err != nil {
		if z.f.hit {
			return errTruncated
		}
		return c.fail(err)
	}
	br := z.br
	var cbErr error
	var long []byte
	for {
		line, err := readLine(br, &long)
		if err != nil {
			if z.f.hit {
				return errTruncated // a cut last line is dropped
			}
			return c.fail(err)
		}
		if len(line) == 1 && line[0] == '.' {
			break
		}
		if len(line) > 0 && line[0] == '.' {
			line = line[1:]
		}
		if cbErr == nil {
			cbErr = fn(line)
		}
	}
	// the rest of the stream: end block and checksum
	if _, err := io.Copy(io.Discard, br); err != nil {
		if z.f.hit {
			return errTruncated
		}
		return c.fail(err)
	}
	z.zr.Close()
	z.f.take()
	// some servers send the stream's Adler-32 checksum twice (seen 2026-12): status drops
	// the copy before the next answer. The stream ends with it (zlib checked it): the last
	// four bytes taken
	t := z.f.tail
	c.lastSum = []byte{byte(t >> 24), byte(t >> 16), byte(t >> 8), byte(t)}
	return cbErr
}

// guard hands the compressed bytes to the decompressor one at a time (flate reads no
// further than its stream then: the next answer stays in c.r) and stops at DATE's answer
// "111 yyyymmddhhmmss": a server that cut the stream sends it next. The bytes come from a
// window of what c.r holds (asking c.r for each byte was an eighth of the program's CPU);
// sync takes those handed out from c.r, before anyone else reads from it.
type guard struct {
	r    *bufio.Reader
	hit  bool
	win  []byte // peeked from r; win[:pos] handed out but still in r
	pos  int
	tail uint32 // the last four bytes handed out
}

// sync removes the bytes handed out from r.
func (g *guard) sync() {
	if g.pos > 0 {
		g.r.Discard(g.pos)
	}
	g.win, g.pos = nil, 0
}

func (g *guard) ReadByte() (byte, error) {
	if g.hit {
		return 0, io.ErrUnexpectedEOF
	}
	if g.pos == len(g.win) {
		g.sync()
		if _, err := g.r.Peek(1); err != nil { // (waits for data)
			return 0, err
		}
		g.win, _ = g.r.Peek(g.r.Buffered())
	}
	b := g.win[g.pos]
	if b == '1' {
		p := g.win[g.pos:]
		if len(p) < 20 {
			// too few bytes in the window to tell: wait for 20 (as before), then go on
			// with a new window from here
			g.sync()
			p, _ = g.r.Peek(20)
			g.win, _ = g.r.Peek(g.r.Buffered())
		}
		if isDateLine(p[:min(len(p), 20)]) {
			g.hit = true
			return 0, io.ErrUnexpectedEOF
		}
	}
	g.pos++
	g.tail = g.tail<<8 | uint32(b)
	return b, nil
}

func (g *guard) Read(p []byte) (int, error) {
	for i := range p {
		b, err := g.ReadByte()
		if err != nil {
			return i, err
		}
		p[i] = b
	}
	return len(p), nil
}

func isDateLine(p []byte) bool {
	if len(p) != 20 || string(p[:4]) != "111 " || p[18] != '\r' || p[19] != '\n' {
		return false
	}
	for _, b := range p[4:18] {
		if b < '0' || b > '9' {
			return false
		}
	}
	return true
}

// readLine returns the next line without "\r\n". Lines longer than the buffer are
// collected in *long. The slice is valid until the next call.
func readLine(r *bufio.Reader, long *[]byte) ([]byte, error) {
	line, err := r.ReadSlice('\n')
	if err == bufio.ErrBufferFull {
		*long = append((*long)[:0], line...)
		for err == bufio.ErrBufferFull {
			line, err = r.ReadSlice('\n')
			*long = append(*long, line...)
		}
		line = *long
	}
	if err != nil {
		if err == io.EOF && len(line) > 0 {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	line = line[:len(line)-1]
	if n := len(line); n > 0 && line[n-1] == '\r' {
		line = line[:n-1]
	}
	return line, nil
}

func leadingNumber(line []byte) (int, bool) {
	i := 0
	for i < len(line) && line[i] >= '0' && line[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, false
	}
	n, err := strconv.Atoi(string(line[:i]))
	return n, err == nil
}

// abortOnDone aborts the connection when ctx is done while a request runs. The returned
// function ends the watch; if the abort has already started, it sets *err (when nil) to
// ErrAborted, so the caller discards the connection instead of reusing a dying one.
func (c *Conn) abortOnDone(ctx context.Context, err *error) func() {
	stop := context.AfterFunc(ctx, c.Abort)
	return func() {
		if !stop() && *err == nil {
			*err = ErrAborted
		}
	}
}
