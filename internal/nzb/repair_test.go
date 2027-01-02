package nzb

import (
	"testing"

	"github.com/Tensai75/nzbparser"
)

func TestRepairable(t *testing.T) {
	post := func(missing, par, files int) *nzbparser.Nzb {
		n := &nzbparser.Nzb{TotalFiles: 3, TotalSegments: 10_000, Segments: 10_000 - missing}
		n.Files = nzbparser.NzbFiles{
			{Filename: "a.rar", Segments: make(nzbparser.NzbSegments, 9_000)},
			{Filename: "a.par2", Segments: make(nzbparser.NzbSegments, 1)},
			{Subject: `[3/3] - "a.vol00+10.PAR2" yEnc (1/50)`, Segments: make(nzbparser.NzbSegments, par)},
		}[:files]
		return n
	}
	for _, c := range []struct {
		name                string
		missing, par, files int
		limit               float64
		want                bool
	}{
		{"a few segments, par2 there", 8, 100, 3, 0.5, true},
		{"complete", 0, 100, 3, 0.5, false},
		{"at the limit", 50, 1000, 3, 0.5, false},
		{"just below it", 49, 1000, 3, 0.5, true},
		{"too little par2", 49, 98, 3, 0.5, false},
		{"just enough par2", 49, 99, 3, 0.5, true},
		{"a file missing", 8, 100, 2, 0.5, false},
		{"switched off", 8, 100, 3, 0, false},
	} {
		if got, _, _ := Repairable(post(c.missing, c.par, c.files), c.limit); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	// the index file alone holds no recovery data
	n := post(1, 0, 2)
	n.TotalFiles = 2
	if ok, _, rec := Repairable(n, 0.5); ok || rec != 0 {
		t.Errorf("index file counted: %v %d", ok, rec)
	}
}
