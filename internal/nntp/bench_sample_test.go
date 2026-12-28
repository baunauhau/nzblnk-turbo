package nntp

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"os"
	"testing"
)

// Reading a compressed answer of saved overview lines (private, not in the repository):
// NZBL_OV_FILE=file.ov.
func BenchmarkReadCompressedSample(b *testing.B) {
	f := os.Getenv("NZBL_OV_FILE")
	if f == "" {
		b.Skip()
	}
	raw, _ := os.ReadFile(f)
	lines := bytes.SplitN(raw, []byte("\n"), 100_001)[:100_000]
	var plain bytes.Buffer
	for _, l := range lines {
		plain.Write(bytes.TrimRight(l, "\r"))
		plain.WriteString("\r\n")
	}
	plain.WriteString(".\r\n")
	var z bytes.Buffer
	w, _ := zlib.NewWriterLevel(&z, 6)
	w.Write(plain.Bytes())
	w.Close()
	data := append(z.Bytes(), "211 next\r\n"...)
	b.SetBytes(int64(plain.Len()))
	b.ResetTimer()
	c := &Conn{r: bufio.NewReaderSize(nil, 64*1024)} // (one connection: its inflater is reused)
	for i := 0; i < b.N; i++ {
		c.r.Reset(bytes.NewReader(data))
		n := 0
		if err := c.readCompressed(func([]byte) error { n++; return nil }); err != nil || n != 100_000 {
			b.Fatal(err, n)
		}
		if l, _ := c.r.ReadString('\n'); l != "211 next\r\n" {
			b.Fatalf("%q", l)
		}
	}
}
