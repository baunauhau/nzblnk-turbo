package nzb

import (
	"fmt"
	"math/rand"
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
