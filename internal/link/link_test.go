package link

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	l, err := Parse("nzblnk:?t=Some%20Title%20%26amp%3B%20more&h=abc123XYZ&p=s3cr%2Bt&g=a.b.test&g=alt.binaries.other,a.b.test;a.b.third&d=05.11.2022")
	if err != nil {
		t.Fatal(err)
	}
	if l.Header != "abc123XYZ" || l.Title != "Some Title & more" || l.Password != "s3cr+t" {
		t.Fatalf("%+v", l)
	}
	if fmt.Sprint(l.Groups) != "[alt.binaries.test alt.binaries.other alt.binaries.third]" {
		t.Fatalf("groups %v", l.Groups)
	}
	if want := time.Date(2022, 11, 5, 0, 0, 0, 0, time.Local); !l.Date.Equal(want) || l.Exact || len(l.Warnings) != 0 {
		t.Fatalf("date %v exact %v %v", l.Date, l.Exact, l.Warnings)
	}
	// nzblnk://, a timestamp, no title
	l, err = Parse("NZBLNK://?h=only&d=1700000000")
	if err != nil || l.Title != "only" || !l.Exact || l.Date.Unix() != 1700000000 || l.Groups != nil {
		t.Fatalf("%v %+v", err, l)
	}
}

func TestParseErrors(t *testing.T) {
	if _, err := Parse("nzblnk:?t=x&g=a.b.test"); !errors.Is(err, ErrNoHeader) {
		t.Fatalf("no header: %v", err)
	}
	if _, err := Parse("https://example.com/?h=x"); err == nil {
		t.Fatal("other scheme accepted")
	}
	if _, err := Parse("nzblnk:?h=x&p=%zz"); err == nil {
		t.Fatal("bad escape accepted")
	}
	for _, d := range []string{"31.02.2022", "2022-11-05", "123", "05.11.1899"} {
		l, err := Parse("nzblnk:?h=x&d=" + d)
		if err != nil || !l.Date.IsZero() || len(l.Warnings) != 1 {
			t.Fatalf("%s: %v %+v", d, err, l)
		}
	}
	if l, _ := Parse("nzblnk:?h=x&d=5.1.2023"); l.Date.Day() != 5 || l.Date.Month() != 1 {
		t.Fatalf("short day: %v", l.Date)
	}
}

func TestNoPasswordInLogs(t *testing.T) {
	l, _ := Parse("nzblnk:?h=x&p=TopSecret99")
	var buf bytes.Buffer
	slog.New(slog.NewTextHandler(&buf, nil)).Info("link", "link", l)
	fmt.Fprint(&buf, l, " ", fmt.Sprintf("%v %s", l, l))
	if strings.Contains(buf.String(), "TopSecret99") {
		t.Fatalf("password in log: %s", buf.String())
	}
}

func TestPrivateTitle(t *testing.T) {
	for _, c := range []struct {
		raw     string
		private bool
	}{
		{"nzblnk:?h=Some%20Post&t=Own%20Name&g=a.b.test&d=01.12.2026", true},
		{"nzblnk:?h=Some%20Post%20Part&t=Some%20Post&g=a.b.test&d=01.12.2026", false}, // within the header
		{"nzblnk:?h=Some%20Post&g=a.b.test&d=01.12.2026", false},                      // no title: the header
	} {
		l, err := Parse(c.raw)
		if err != nil {
			t.Fatal(err)
		}
		if l.PrivateTitle() != c.private {
			t.Fatalf("%s: private %v", c.raw, l.PrivateTitle())
		}
		if s := l.String(); c.private == strings.Contains(s, l.Title) {
			t.Fatalf("%s: %s", c.raw, s)
		}
	}
}

// TestDuplicateHeader: differing h= values give a warning; the first one is searched.
func TestDuplicateHeader(t *testing.T) {
	l, err := Parse("nzblnk:?h=first&h=second&g=a.b.test&d=01.12.2026")
	if err != nil || l.Header != "first" || len(l.Warnings) != 1 || !strings.Contains(l.Warnings[0], "2 different headers") {
		t.Fatalf("%v %q %v", err, l.Header, l.Warnings)
	}
	if l, _ := Parse("nzblnk:?h=same&h=same&g=a.b.test"); len(l.Warnings) != 0 {
		t.Fatalf("same header twice: %v", l.Warnings)
	}
}

// TestUnsafeLinks: line breaks and other control characters in a group name or the header
// refuse the link (they would reach the news server inside a command, or the terminal);
// in title and password they are dropped.
func TestUnsafeLinks(t *testing.T) {
	for _, uri := range []string{
		"nzblnk:?t=x&h=abc&g=a.b.test%0D%0AQUIT",
		"nzblnk:?t=x&h=abc&g=a.b.test%0APOST",
		"nzblnk:?t=x&h=abc&g=a.b.ok&g=a.b.x%00y",
		"nzblnk:?t=x&h=abc&g=a.b.x%0By",
		"nzblnk:?t=x&h=abc&g=a.b.x%C2%85y",
		"nzblnk:?t=x&h=abc&g=a.b.x%E2%80%A8y",
		"nzblnk:?t=x&h=abc&g=a.b.%C3%BCmlaut",
		"nzblnk:?t=x&h=ab%1B%5B2Jc&g=a.b.test",
		"nzblnk:?t=x&h=abc%0D%0AQUIT&g=a.b.test",
	} {
		if l, err := Parse(uri); !errors.Is(err, ErrUnsafe) || len(l.Groups) > 0 {
			t.Errorf("%s: %v %q", uri, err, l.Groups)
		}
	}
	l, err := Parse("nzblnk:?t=a%1B%5B31mred%E2%80%AEx&h=abc&p=pa%0D%0Ass&g=a.b.multimedia.anime.highspeed,a.b.ok_x%2By&g=alt.binaries.b%26w")
	if err != nil {
		t.Fatal(err)
	}
	if l.Title != "a[31mredx" || l.Password != "pass" {
		t.Fatalf("title %q password %q", l.Title, l.Password)
	}
	if want := []string{"alt.binaries.multimedia.anime.highspeed", "alt.binaries.ok_x+y", "alt.binaries.b&w"}; !slices.Equal(l.Groups, want) {
		t.Fatalf("groups %q", l.Groups)
	}
	if g := Groups([]string{"a.b.x\r\nquit", "a.b.y"}); !slices.Equal(g, []string{"alt.binaries.y"}) {
		t.Fatalf("Groups %q", g)
	}
}

// TestGroupsDoubledPrefix: the short form written in front of the whole name, or the whole
// prefix twice, still names the group.
func TestGroupsDoubledPrefix(t *testing.T) {
	got := Groups([]string{"a.b.alt.binaries.test", "alt.binaries.alt.binaries.other", "A.B.A.B.third", "alt.binaries.alternative"})
	if want := "[alt.binaries.test alt.binaries.other alt.binaries.third alt.binaries.alternative]"; fmt.Sprint(got) != want {
		t.Fatalf("%v, want %s", got, want)
	}
}
