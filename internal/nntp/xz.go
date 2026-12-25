package nntp

// XZHDR and XZVER: compressed variants of XHDR and XOVER that some servers offer instead
// of (or as well as) XFEATURE COMPRESS. They were never standardised; two formats exist:
//
//   - zlib (Diablo): a zlib stream holding the lines and the final ".\r\n", as with
//     XFEATURE COMPRESS GZIP TERMINATOR. Read by readCompressed.
//   - yEnc (documented by Astraweb): the lines as raw deflate, yEnc encoded between an
//     "=ybegin" and an "=yend" line (with the CRC of the deflate bytes), then the plain
//     ".". Read by readYEnc.
//
// They are used only when the server refuses XFEATURE COMPRESS GZIP TERMINATOR and lists
// them in CAPABILITIES. The answer is followed by DATE as with TERMINATOR, so a stream the
// server never finishes is recognised at once (the 4,096-byte bug hits XZHDR and XZVER on
// the same provider as well).

import (
	"bufio"
	"bytes"
	"compress/flate"
	"hash/crc32"
	"strconv"
	"strings"
)

// xzCapabilities asks CAPABILITIES whether XZHDR and XZVER are offered.
func (c *Conn) xzCapabilities() error {
	code, _, err := c.cmd("CAPABILITIES")
	if err != nil {
		return err
	}
	if code != 101 {
		return nil // no list, no fallback
	}
	return c.readPlain(func(line []byte) error {
		switch strings.ToUpper(strings.Fields(string(line) + " ")[0]) {
		case "XZHDR":
			c.xzhdr = true
		case "XZVER":
			c.xzver = true
		}
		return nil
	})
}

// yEncNext: the answer body starts with "=ybegin" (the yEnc format).
func (c *Conn) yEncNext() bool {
	p, err := c.r.Peek(7)
	return err == nil && string(p) == "=ybegin"
}

// readYEnc reads an answer in the yEnc format and passes each decompressed line to fn.
// An answer the server never finished (DATE's answer arrives before "=yend"), or one whose
// CRC or size does not match, gives errTruncated; the complete lines decoded so far are
// delivered first.
func (c *Conn) readYEnc(fn func([]byte) error) error {
	var raw []byte
	var long []byte
	cut := false
	size, crc, haveCRC := -1, uint32(0), false
	for {
		if p, _ := c.r.Peek(20); isDateLine(p) {
			cut = true // the server stopped in the middle; DATE's answer is left for readAnswer
			break
		}
		line, err := readLine(c.r, &long)
		if err != nil {
			return c.fail(err)
		}
		if bytes.HasPrefix(line, []byte("=ybegin")) || bytes.HasPrefix(line, []byte("=ypart")) {
			continue
		}
		if bytes.HasPrefix(line, []byte("=yend")) {
			size, crc, haveCRC = yEndFields(line)
			break
		}
		if len(line) > 1 && line[0] == '.' && line[1] == '.' {
			line = line[1:] // NNTP dot stuffing
		}
		raw = yDecode(raw, line)
	}
	if !cut {
		line, err := readLine(c.r, &long)
		if err != nil {
			return c.fail(err)
		}
		if len(line) != 1 || line[0] != '.' {
			return c.fail(&ProtocolError{224, "after =yend: " + string(line)})
		}
		if (size >= 0 && size != len(raw)) || (haveCRC && crc32.ChecksumIEEE(raw) != crc) {
			return errTruncated // damaged: asked for again
		}
	}
	br := bufio.NewReaderSize(flate.NewReader(bytes.NewReader(raw)), 64*1024)
	var cbErr error
	for {
		line, err := readLine(br, &long)
		if err != nil {
			break // end of the stream (the "." is outside it), or where it was cut
		}
		if len(line) == 1 && line[0] == '.' {
			break // some servers put the terminator inside as well
		}
		if len(line) > 0 && line[0] == '.' {
			line = line[1:]
		}
		if cbErr == nil {
			cbErr = fn(line)
		}
	}
	if cut {
		return errTruncated
	}
	return cbErr
}

// yDecode appends the yEnc decoding of one line to dst.
func yDecode(dst, line []byte) []byte {
	for i := 0; i < len(line); i++ {
		b := line[i]
		if b == '=' && i+1 < len(line) {
			i++
			b = line[i] - 64
		}
		dst = append(dst, b-42)
	}
	return dst
}

// yEndFields reads size= and crc32= (or pcrc32=) of an "=yend" line.
func yEndFields(line []byte) (size int, crc uint32, haveCRC bool) {
	size = -1
	for _, f := range strings.Fields(string(line)) {
		k, v, _ := strings.Cut(f, "=")
		switch k {
		case "size":
			if n, err := strconv.Atoi(v); err == nil {
				size = n
			}
		case "crc32", "pcrc32":
			if n, err := strconv.ParseUint(v, 16, 32); err == nil {
				crc, haveCRC = uint32(n), true
			}
		}
	}
	return size, crc, haveCRC
}
