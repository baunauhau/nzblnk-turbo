package nntp

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"os"
	"testing"

	"github.com/baunauhau/nzblnk-turbo/internal/match"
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

// The client's cost of a scan read as subjects (XHDR) or as whole overview lines (XOVER):
// inflating, splitting and testing each subject, on saved overview lines (private, not in
// the repository): NZBL_OV_FILE=file.ov. Reports ns and wire bytes per line.
func BenchmarkScanFormsSample(b *testing.B) {
	f := os.Getenv("NZBL_OV_FILE")
	if f == "" {
		b.Skip()
	}
	raw, _ := os.ReadFile(f)
	lines := bytes.SplitN(raw, []byte("\n"), 100_001)[:100_000]
	m := match.NewMatcher("Some.Post.Name.2021.Part")
	for _, form := range []string{"XHDR", "XOVER"} {
		var plain bytes.Buffer
		for _, l := range lines {
			l = bytes.TrimRight(l, "\r")
			if form == "XHDR" {
				p := bytes.SplitN(l, []byte("\t"), 3)
				if len(p) < 3 {
					continue
				}
				plain.Write(p[0])
				plain.WriteByte(' ')
				plain.Write(p[1])
			} else {
				plain.Write(l)
			}
			plain.WriteString("\r\n")
		}
		plain.WriteString(".\r\n")
		var z bytes.Buffer
		w, _ := zlib.NewWriterLevel(&z, 6)
		w.Write(plain.Bytes())
		w.Close()
		data := append(z.Bytes(), "211 next\r\n"...)
		b.Run(form, func(b *testing.B) {
			c := &Conn{r: bufio.NewReaderSize(nil, 64*1024)}
			hits := 0
			for i := 0; i < b.N; i++ {
				c.r.Reset(bytes.NewReader(data))
				err := c.readCompressed(func(l []byte) error {
					var subj []byte
					if form == "XHDR" {
						if i := bytes.IndexByte(l, ' '); i >= 0 {
							subj = l[i+1:]
						}
					} else if i := bytes.IndexByte(l, '\t'); i >= 0 {
						subj = l[i+1:]
						if j := bytes.IndexByte(subj, '\t'); j >= 0 {
							subj = subj[:j]
						}
					}
					if m.Match(subj) {
						hits++
					}
					return nil
				})
				if err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/1e5, "ns/line")
			b.ReportMetric(float64(len(z.Bytes()))/1e5, "wireB/line")
			b.ReportMetric(float64(plain.Len())/1e5, "plainB/line")
		})
	}
}
