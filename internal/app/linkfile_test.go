package app

import (
	"slices"
	"testing"
)

func TestLinksIn(t *testing.T) {
	text := "1. nzblnk:?t=A&h=a&g=x\n[url=nzblnk:?h=b&g=x]B[/url] (nzblnk:?h=c&g=x).\n" +
		`<a href="NZBLNK:?h=d&amp;g=x">D</a> again nzblnk:?t=A&h=a&g=x, no link: nzblnk-turbo.exe`
	want := []string{"nzblnk:?t=A&h=a&g=x", "nzblnk:?h=b&g=x", "nzblnk:?h=c&g=x", "NZBLNK:?h=d&g=x"}
	if got := LinksIn(text); !slices.Equal(got, want) {
		t.Fatalf("got %q", got)
	}
	for arg, want := range map[string]bool{"links.txt": true, `C:\x\L.TXT`: true, "links.list": false, "nzblnk:?h=a.txt": false} {
		if isLinkFile(arg) != want {
			t.Errorf("isLinkFile(%q) = %v", arg, !want)
		}
	}
	if got := withoutFile([]string{"--dry-run", "--file", "f", "--file=g", "-c", "tv", "l.txt"}, "l.txt"); !slices.Equal(got, []string{"--dry-run", "-c", "tv"}) {
		t.Fatalf("withoutFile %q", got)
	}
}
