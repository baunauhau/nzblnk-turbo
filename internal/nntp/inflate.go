package nntp

import (
	"bufio"
	"errors"
	"io"

	"github.com/klauspost/compress/flate"
	"github.com/klauspost/compress/zlib"
)

// inflater decompresses the TERMINATOR streams of one connection. The decompressor reads
// from in, a bufio.Reader: given one, it takes its bytes with a fast path of its own
// (about three times the speed of a reader it can only ask byte by byte). in is filled by
// a fence from the connection's reader; the fence stops at DATE's answer, which ends a
// stream the server cut. The parts are kept for the next answer.
type inflater struct {
	f  fence
	in *bufio.Reader
	zr io.ReadCloser
	br *bufio.Reader // the lines
	// noSum: the stream's checksum is skipped, not computed (see Conn.noSum)
	noSum bool
	raw   *rawZlib
}

// inBuf: the size of in; with the 20 bytes of a DATE line it stays well within the
// connection's buffer, which the fence peeks into.
const inBuf = 16 * 1024

// fence hands the bytes r holds to in, up to where a DATE answer "111 yyyymmddhhmmss"
// starts. The bytes handed out stay in r until in has used them up: the ones in in holds
// at the end of a stream (a server may send the checksum twice) are still in r then, for
// the next status.
type fence struct {
	r    *bufio.Reader
	in   *bufio.Reader
	off  int // bytes handed to in, still in r
	hit  bool
	tail uint32 // the last four bytes taken from r
}

// take removes from r the bytes in has used.
func (f *fence) take() {
	n := f.off - f.in.Buffered()
	if n <= 0 {
		return
	}
	p, _ := f.r.Peek(f.off) // (all there: handed out of what r held)
	for _, b := range p[max(0, n-4):n] {
		f.tail = f.tail<<8 | uint32(b)
	}
	f.r.Discard(n)
	f.off -= n
}

func (f *fence) Read(p []byte) (int, error) {
	if f.hit {
		return 0, io.ErrUnexpectedEOF
	}
	f.take()
	for {
		if f.r.Buffered() <= f.off {
			if _, err := f.r.Peek(f.off + 1); err != nil { // (waits for data)
				return 0, err
			}
		}
		win, _ := f.r.Peek(f.r.Buffered())
		win = win[f.off:]
		end, wait := len(win), false
		for i := 0; ; {
			j := indexOne(win[i:])
			if j < 0 {
				break
			}
			j += i
			if len(win)-j < 20 {
				// too close to the end to tell: hand what comes before, or wait for more
				end, wait = j, j == 0
				break
			}
			if isDateLine(win[j : j+20]) {
				end = j
				if j == 0 {
					f.hit = true
					return 0, io.ErrUnexpectedEOF
				}
				break
			}
			i = j + 1
		}
		if wait {
			if _, err := f.r.Peek(f.off + 20); err != nil {
				return 0, err
			}
			continue
		}
		n := copy(p, win[:end])
		f.off += n
		return n, nil
	}
}

// indexOne finds the next '1' (where a DATE line could start).
func indexOne(p []byte) int {
	for i, b := range p {
		if b == '1' {
			return i
		}
	}
	return -1
}

// open starts a stream on r: the zlib header is read.
func (z *inflater) open(r *bufio.Reader) error {
	z.f = fence{r: r}
	if z.in == nil {
		z.in = bufio.NewReaderSize(&z.f, inBuf)
		z.br = bufio.NewReaderSize(nil, 64*1024)
	} else {
		z.in.Reset(&z.f)
	}
	z.f.in = z.in
	var err error
	switch {
	case z.noSum:
		if z.raw == nil {
			z.raw = &rawZlib{}
		}
		err = z.raw.reset(z.in)
		z.zr = z.raw
	case z.zr == nil:
		z.zr, err = zlib.NewReader(z.in)
	default:
		err = z.zr.(zlib.Resetter).Reset(z.in, nil)
	}
	if err != nil {
		z.zr = nil // (a reader whose header failed is not reused)
		return err
	}
	z.br.Reset(z.zr)
	return nil
}

// rawZlib reads a zlib stream without computing its Adler-32: the two header bytes, the
// deflate data, then the four checksum bytes are only read past (TLS guards the bytes).
type rawZlib struct {
	in   *bufio.Reader
	fr   io.ReadCloser
	done bool
}

var errZlibHeader = errors.New("zlib: invalid header")

func (z *rawZlib) reset(in *bufio.Reader) error {
	z.in, z.done = in, false
	var h [2]byte
	if _, err := io.ReadFull(in, h[:]); err != nil {
		return err
	}
	// deflate, no preset dictionary, header check
	if h[0]&0x0f != 8 || h[1]&0x20 != 0 || (uint16(h[0])<<8|uint16(h[1]))%31 != 0 {
		return errZlibHeader
	}
	if z.fr == nil {
		z.fr = flate.NewReader(in)
		return nil
	}
	return z.fr.(flate.Resetter).Reset(in, nil)
}

func (z *rawZlib) Read(p []byte) (int, error) {
	if z.done {
		return 0, io.EOF
	}
	n, err := z.fr.Read(p)
	if err == io.EOF {
		var sum [4]byte
		if _, err := io.ReadFull(z.in, sum[:]); err != nil {
			return n, io.ErrUnexpectedEOF
		}
		z.done = true
	}
	return n, err
}

func (z *rawZlib) Close() error { return nil }
