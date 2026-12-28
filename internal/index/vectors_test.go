package index

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// The test vectors of the name rules (docs/tiles.md): what a subject is stored under and
// what a header from a link is looked up under. Another program that reads or writes
// tiles has to give the same keys and hashes for these inputs. They are part of the tile
// format: a change here makes earlier tiles find less, so it needs a new format version.
//
//	go test ./internal/index -run TestNameVectors -update   (writes testdata/name-vectors.json)
var updateVectors = flag.Bool("update", false, "rewrite testdata/name-vectors.json")

// vector is one input and what the rules make of it.
type vector struct {
	Kind  string   `json:"kind"` // "subject" (a line read from the server) or "header" (from a link)
	Input string   `json:"input"`
	Keys  []string `json:"keys"`                    // the normalised names
	FNV   []string `json:"fnv1a"`                   // their FNV-1a 64 hashes, 16 hex digits
	First *bool    `json:"first_segment,omitempty"` // subject: the first segment of a file
	One   *bool    `json:"one_segment,omitempty"`   // subject: a file of one segment
}

// vectorInputs: made-up names only (no real posts), covering each rule once or more.
var vectorSubjects = []string{
	`abcdefghij - [01/14] - "SecretName123.par2" - 126,06 MB - yEnc (1/1)`,
	`abcdefghij - [02/14] - "SecretName123.part01.rar" - 126,06 MB - yEnc (3/69)`,
	`[097/182] "Some.Movie.2020.7z.097" (669/732)`,
	`[03/40] "SecretName123.vol07+08.par2" yEnc (1/9)`,
	`[04/40] "39536b3216fdaeeb975729fae923d5a4.vol01-03.par2" yEnc (1/9)`,
	`RandomSubjectWithoutQuotes yEnc (12/99)`,
	`[12/75] - "Some.Name.German.1080p.part12.rar" yEnc (3/213)`,
	`xyz - [01/14] - "abc.vol003+04.PAR2" yEnc (1/12)`,
	`[1/3] - "a book.epub" yEnc (1/1) 51234`,
	`"25ec84d8dbc74254770f58904dba41ec" yEnc (1/68)`,
	`[48/62] "6MmdpuM0GCGOfDKtBd0S2rdlTAc3TMEu" yEnc (0402/1329)`,
	`[1/9] "kE6uBCRDLsbq3BcnNCH1rnbS1h90sSM0.hbRejNER" yEnc (1/5)`,
	`[2/9] "VL0olfTDPbGy4E3M6p.r0kTzQa" yEnc (1/5)`,
	`[3/9] "Name.720p" yEnc (1/5)`,
	`[4/9] "Some.Movie.2016.1080p.BluRay.H265-GRP.mkv" yEnc (1/500)`,
	`"Grüße.Männer.part01.rar" yEnc (1/50)`,
	`File 1 of 30 - Some  Post   Name - yEnc (12/150)`,
	`Post [1 of 3] (1/2)`,
	"Tab\tSeparated\tName (1/2)",
	`[1/2][3/4] - "x.nfo"`,
	`"name.r00" yEnc (1/9)`,
	`"a.rar.001" yEnc (1/9)`,
	`(1/2)`,
	`""`,
}

var vectorHeaders = []string{
	"SecretName123",
	"Some.Movie.2020",
	"Some.Movie.2016.1080p.BluRay.H265-GRP",
	"Some.Movie.2016.1080p.BluRay.H265-GRP.mkv",
	"kE6uBCRDLsbq3BcnNCH1rnbS1h90sSM0.hbRejNER",
	"SecretName123.vol07+08.par2",
	"  Mixed   CASE  name  ",
	"Grüße.Männer",
	"Gr??e.M?nner",
	"(1/2)",
	"abc",
}

func makeVectors() []vector {
	hexes := func(hs []uint64) []string {
		out := []string{}
		for _, h := range hs {
			out = append(out, fmt.Sprintf("%016x", h))
		}
		return out
	}
	keyed := func(ks []string) []string {
		var hs []uint64
		for _, k := range ks {
			hs = append(hs, keyHash(k))
		}
		return hexes(hs)
	}
	var out []vector
	for _, s := range vectorSubjects {
		ks := subjectKeys(s)
		if ks == nil {
			ks = []string{}
		}
		first, one := FirstSegment(s), OneSegment(s)
		out = append(out, vector{Kind: "subject", Input: s, Keys: ks, FNV: keyed(ks), First: &first, One: &one})
	}
	for _, h := range vectorHeaders {
		ks := headerKeys(h)
		if ks == nil {
			ks = []string{}
		}
		out = append(out, vector{Kind: "header", Input: h, Keys: ks, FNV: hexes(NameHashes(h))})
	}
	return out
}

func TestNameVectors(t *testing.T) {
	vs := makeVectors()
	// the fast forms agree with the keys: SubjectHashes with subjectKeys, NameHashes with
	// headerKeys (the file is only worth something if both paths give it)
	for _, v := range vs {
		if v.Kind == "subject" {
			if got := fmt.Sprint(hexesOf(SubjectHashes(v.Input))); got != fmt.Sprint(v.FNV) {
				t.Errorf("SubjectHashes(%q) = %s, keys give %s", v.Input, got, v.FNV)
			}
		}
	}
	data, err := json.MarshalIndent(vs, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	path := filepath.Join("testdata", "name-vectors.json")
	if *updateVectors {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, want) {
		var old []vector
		json.Unmarshal(want, &old)
		for i := range vs {
			a, _ := json.Marshal(vs[i])
			var b []byte
			if i < len(old) {
				b, _ = json.Marshal(old[i])
			}
			if !bytes.Equal(a, b) {
				t.Errorf("%s %q: now %q %v, the file has another result: the name rules changed (a new tile format version?)", vs[i].Kind, vs[i].Input, vs[i].Keys, vs[i].FNV)
			}
		}
		if len(old) != len(vs) {
			t.Errorf("%d vectors, the file has %d (run with -update after adding inputs)", len(vs), len(old))
		}
	}
}

func hexesOf(hs []uint64) []string {
	out := []string{}
	for _, h := range hs {
		out = append(out, fmt.Sprintf("%016x", h))
	}
	return out
}
