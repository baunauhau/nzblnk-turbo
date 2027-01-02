package nzb

import (
	"fmt"
	"testing"
	"time"
)

func TestParseOverviewAndDate(t *testing.T) {
	o, err := ParseOverview("123\tSubj &amp; x\tme <a@b>\tMon, 02 Jan 2006 15:04:05 -0800 (UTC)\t<id@x>\t\t1000\t20\tXref: a")
	if err != nil || o.Number != 123 || o.Bytes != 1000 || o.Lines != 20 || o.MessageID != "<id@x>" {
		t.Fatalf("%+v %v", o, err)
	}
	if o.Date.UTC() != time.Date(2006, 1, 2, 23, 4, 5, 0, time.UTC) {
		t.Fatalf("date %v", o.Date)
	}
	if _, err := ParseOverview("1\tshort"); err == nil {
		t.Fatal("short line accepted")
	}
}

func TestBuilder(t *testing.T) {
	b := NewBuilder("alt.binaries.test", "My Post")
	line := func(n, file, seg int) string {
		return "" + itoa(n) + "\tMy Post [" + itoa(file) + "/2] - \"my.part" + itoa(file) + ".rar\" yEnc (" + itoa(seg) + "/2)\tposter\t02 Jan 2006 15:04 -0700\t<" + itoa(n) + "@x>\t\t500\t10"
	}
	b.Add(line(5, 2, 2))
	b.Add(line(1, 1, 1))
	b.Add(line(2, 1, 2))
	b.Add(line(2, 1, 2)) // duplicate
	b.Add(line(4, 2, 1))
	if b.Add("9\tOther post\tposter\t02 Jan 2006 15:04 -0700\t<9@x>\t\t1\t1") {
		t.Fatal("other post kept")
	}
	n := b.NZBs()
	if len(n) != 1 || n[0].Files.Len() != 2 || n[0].Segments != 4 || !Complete(n[0]) {
		t.Fatalf("%+v", n)
	}
	if n[0].Files[0].Number != 1 || n[0].Files[0].Segments[0].Id != "1@x" {
		t.Fatalf("order: %+v", n[0].Files[0])
	}
}

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return itoa(n/10) + string(rune('0'+n%10))
}

// TestBuilderGluedOf: digits around "of" inside a file name are no file counter: a post
// without one has the files it has, and is complete when they are.
func TestBuilderGluedOf(t *testing.T) {
	b := NewBuilder("alt.binaries.test", "name12of34")
	n := 0
	for file := 1; file <= 3; file++ {
		for seg := 1; seg <= 2; seg++ {
			n++
			b.Add(fmt.Sprintf("%d\txy \"name12of34.part%d.rar\" yEnc (%d/2)\tp@x\tMon, 01 Jun 2026 10:00:00 GMT\t<%d@x>\t\t1000\t10", n, file, seg, n))
		}
	}
	nzbs := b.NZBs()
	if len(nzbs) != 1 || nzbs[0].TotalFiles != 3 || !Complete(nzbs[0]) {
		t.Fatalf("%d NZBs, total files %d", len(nzbs), nzbs[0].TotalFiles)
	}
}

// BenchmarkBuilderAdd: the overview lines of a post of 50 files of 2,000 segments (a large
// post has 100,000s).
func BenchmarkBuilderAdd(b *testing.B) {
	var lines []string
	for f := 1; f <= 50; f++ {
		for s := 1; s <= 2000; s++ {
			lines = append(lines, fmt.Sprintf("%d\t[%02d/50] - \"My.Post.2026.part%02d.rar\" yEnc (%d/2000)\tposter <p@x>\tSat, 26 Dec 2026 10:00:00 +0000\t<%d.%d@x>\t\t716800\t5500",
				f*2000+s, f, f, s, f, s))
		}
	}
	b.ResetTimer()
	for b.Loop() {
		bl := NewBuilder("alt.binaries.test", "My.Post.2026")
		for _, l := range lines {
			bl.Add(l)
		}
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/float64(len(lines)), "ns/line")
}
