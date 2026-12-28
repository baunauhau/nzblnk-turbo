package nzb

import (
	"bufio"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestFastDate: the hand-written parser gives the instant the layouts give, or leaves the
// string to them.
func TestFastDate(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	zones := []string{"+0000", "-0700", "+0530", "+1400", "-1200", "GMT", "UTC"}
	var cases []string
	for i := 0; i < 20000; i++ {
		tm := time.Unix(rng.Int63n(2_000_000_000), 0).UTC()
		f := []string{"Mon, 02 Jan 2006 15:04:05", "2 Jan 2006 15:04:05", "Mon, 2 Jan 2006 15:04", "02 Jan 2006 15:04", "Mon, 02 Jan 06 15:04:05"}[rng.Intn(5)]
		cases = append(cases, tm.Format(f)+" "+zones[rng.Intn(len(zones))])
	}
	cases = append(cases, "Sat, 27 Dec 2026 14:03:11 +0000", "Sun, 31 Feb 2016 10:00:00 +0000", "Xyz, 27 Dec 2026 14:03:11 +0000",
		"27 Dec 26 14:03:11 +0000", "Sat, 27 Dec 69 14:03:11 UTC", "Sat, 27 Dec 68 14:03:11 UTC", "27 Dec 2 14:03:11 UTC", "27 Dec 2026 14:03:11 EST", "27 Dec 2026 24:03:11 +0000", "27 Dez 2026 14:03:11 +0000",
		"27 Dec 2026 14:03:11 +0060", "27 Dec 2026 14:03:11 +00", "", "garbage", "Sat, 27 Dec 2026 14:03:11")
	fast := 0
	for _, c := range cases {
		want, werr := slowDate(c)
		got, ok := fastDate(c)
		if ok {
			fast++
			if werr != nil || !got.Equal(want) {
				t.Fatalf("%q: fast %v, layouts %v %v", c, got, want, werr)
			}
		}
		if g, err := ParseDate(c); (err == nil) != (werr == nil) || !g.Equal(want) {
			t.Fatalf("%q: ParseDate %v %v, layouts %v %v", c, g, err, want, werr)
		}
	}
	if fast < 20000 {
		t.Fatalf("only %d of the usual forms read fast", fast)
	}
}

func BenchmarkParseDate(b *testing.B) {
	for _, d := range []string{"Sat, 27 Dec 2026 14:03:11 +0000", "27 Dec 2026 14:03:11 EST"} {
		b.Run(fmt.Sprint(len(d)), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				ParseDate(d)
			}
		})
	}
}

// orderedDate is slowDate as it was: the layouts in their order, the first that fits.
func orderedDate(date string) (time.Time, error) {
	for _, layout := range dateLayouts {
		if t, err := time.Parse(layout, date); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("no layout")
}

// TestSlowDateOrder: the layout remembered from the last date gives what the first
// fitting layout gives, for dates of every form in random order.
func TestSlowDateOrder(t *testing.T) {
	rng := rand.New(rand.NewSource(2))
	zones := []string{"+0000", "-0700", "GMT", "UTC", "CEST", "EST", "PST", "Z", "+0100 (CET)"}
	for i := 0; i < 50000; i++ {
		tm := time.Unix(rng.Int63n(2_000_000_000), 0).UTC()
		l := dateLayouts[rng.Intn(len(dateLayouts))]
		l = strings.NewReplacer(" -0700 (MST)", "", " -0700", "", " MST", "").Replace(l)
		d := tm.Format(l) + " " + zones[rng.Intn(len(zones))]
		want, werr := orderedDate(d)
		got, err := slowDate(d)
		if (err == nil) != (werr == nil) || !got.Equal(want) || got.Location().String() != want.Location().String() {
			t.Fatalf("%q: %v %v, in order %v %v", d, got, err, want, werr)
		}
	}
}

// parseOverviewSplit is ParseOverview as it was, with strings.SplitN.
func parseOverviewSplit(line string) (Overview, error) {
	f := strings.SplitN(strings.TrimSpace(line), "\t", 9)
	if len(f) < 8 {
		return Overview{}, ErrOverview
	}
	var o Overview
	var err error
	if o.Number, err = strconv.Atoi(f[0]); err != nil {
		return Overview{}, ErrOverview
	}
	o.Subject, o.From, o.MessageID = f[1], f[2], f[4]
	o.Date, _ = ParseDate(f[3])
	if f[6] != "" {
		if o.Bytes, err = strconv.Atoi(f[6]); err != nil {
			return Overview{}, ErrOverview
		}
	}
	if f[7] != "" {
		if o.Lines, err = strconv.Atoi(f[7]); err != nil {
			return Overview{}, ErrOverview
		}
	}
	return o, nil
}

func TestParseOverviewFields(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	parts := []string{"1", "12", "x", "", "a b", "Sat, 27 Dec 2026 14:03:11 +0000", "<m@id>", "123"}
	for i := 0; i < 100000; i++ {
		n := rng.Intn(12)
		fs := make([]string, n)
		for k := range fs {
			fs[k] = parts[rng.Intn(len(parts))]
		}
		line := []string{"", " ", "\r\n"}[rng.Intn(3)] + strings.Join(fs, "\t") + []string{"", "\t", " \r\n"}[rng.Intn(3)]
		got, gerr := ParseOverview(line)
		want, werr := parseOverviewSplit(line)
		if got != want || (gerr == nil) != (werr == nil) {
			t.Fatalf("%q: %+v %v, split %+v %v", line, got, gerr, want, werr)
		}
	}
	if f := os.Getenv("NZBL_OV_SAMPLE"); f != "" {
		files, _ := filepath.Glob(filepath.Join(f, "*.ov"))
		n := 0
		for _, f := range files {
			fh, _ := os.Open(f)
			sc := bufio.NewScanner(fh)
			sc.Buffer(make([]byte, 1<<20), 1<<20)
			for sc.Scan() {
				got, gerr := ParseOverview(sc.Text())
				want, werr := parseOverviewSplit(sc.Text())
				if got != want || (gerr == nil) != (werr == nil) {
					t.Fatalf("%q: %+v, split %+v", sc.Text(), got, want)
				}
				n++
			}
			fh.Close()
		}
		t.Logf("%d saved lines the same", n)
	}
}
