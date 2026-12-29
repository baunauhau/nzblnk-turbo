package app

import (
	"strings"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/engines"
)

// TestNotKeptAnywhere: the closing line only when every server read back to the oldest
// articles it keeps, with the oldest date of them all.
func TestNotKeptAnywhere(t *testing.T) {
	a, b := &engines.Direct{}, &engines.Direct{Label: "second"}
	list := []engines.Engine{a, b}
	d1, d2 := time.Date(2009, 7, 1, 0, 0, 0, 0, time.UTC), time.Date(2009, 6, 20, 0, 0, 0, 0, time.UTC)
	nk := map[string]*engines.NotKept{a.Name(): {Groups: []string{"alt.binaries.x"}, Oldest: []time.Time{d1}}}
	if s := notKeptAnywhere(list, nk); s != "" {
		t.Fatalf("one of two servers: %q", s)
	}
	nk[b.Name()] = &engines.NotKept{Groups: []string{"alt.binaries.x"}, Oldest: []time.Time{d2}}
	s := notKeptAnywhere(list, nk)
	if !strings.Contains(s, "None of the 2 servers") || !strings.Contains(s, "alt.binaries.x from before 20.06.2009") {
		t.Fatalf("%q", s)
	}
	if s := notKeptAnywhere(list[:1], map[string]*engines.NotKept{a.Name(): nk[a.Name()]}); !strings.HasPrefix(s, "The server keeps nothing of alt.binaries.x from before 01.07.2009") {
		t.Fatalf("%q", s)
	}
}
