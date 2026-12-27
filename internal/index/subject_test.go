package index

import (
	"math/rand"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The expressions the hand-written functions replace: they define the behaviour, and the
// stored index depends on the names staying exactly the same.
var (
	refQuoted      = regexp.MustCompile(`"([^"]+)"`)
	refNameSuffix  = regexp.MustCompile(`(?i)(\.vol\d+[+-]\d+\.par2|\.part\d+\.rar|\.(7z|zip|rar)\.\d+|\.r\d{2,3}|\.\d{3}|\.par2|\.rar|\.7z|\.zip|\.nfo|\.sfv|\.srr|\.nzb|\.mkv|\.mp4|\.avi|\.iso|\.bin|\.exe|\.jpg|\.png|\.txt)$`)
	refSegCounter  = regexp.MustCompile(`\s*\(\d+/\d+\)`)
	refFileCounter = regexp.MustCompile(`[\[(]\s*\d+\s*(/|of)\s*\d+\s*[\])]`)
	refYenc        = regexp.MustCompile(`(?i)\byenc\b`)
	refEnding      = regexp.MustCompile(`\.[A-Za-z0-9]{1,8}$`) // once, when no suffix was cut
)

func refStrip(name string) string {
	orig := name
	for {
		n := refNameSuffix.ReplaceAllString(name, "")
		if n == name {
			break
		}
		name = n
	}
	if name != orig {
		return name
	}
	if loc := refEnding.FindStringIndex(name); loc != nil && loc[0] > 0 {
		return name[:loc[0]]
	}
	return name
}

func refKeys(subject string) []string {
	var keys []string
	if loc := refQuoted.FindStringSubmatchIndex(subject); loc != nil {
		if k := normName(refStrip(subject[loc[2]:loc[3]])); len(k) >= 4 {
			keys = append(keys, k)
		}
		prefix := strings.Trim(refFileCounter.ReplaceAllString(subject[:loc[0]], ""), " -[]")
		if k := normName(prefix); len(k) >= 4 {
			keys = append(keys, k)
		}
		return keys
	}
	s := refSegCounter.ReplaceAllString(subject, "")
	s = refFileCounter.ReplaceAllString(s, "")
	s = refYenc.ReplaceAllString(s, "")
	if k := normName(strings.Trim(s, " -")); len(k) >= 4 {
		keys = append(keys, k)
	}
	return keys
}

func checkSame(t *testing.T, s string) {
	t.Helper()
	if a, b := refStrip(s), stripSuffixes(s); a != b {
		t.Fatalf("strip %q: want %q, got %q", s, a, b)
	}
	if a, b := refSegCounter.ReplaceAllString(s, ""), removeSegCounters(s); a != b {
		t.Fatalf("seg %q: want %q, got %q", s, a, b)
	}
	if a, b := refFileCounter.ReplaceAllString(s, ""), removeFileCounters(s); a != b {
		t.Fatalf("file %q: want %q, got %q", s, a, b)
	}
	if a, b := refYenc.ReplaceAllString(s, ""), removeYenc(s); a != b {
		t.Fatalf("yenc %q: want %q, got %q", s, a, b)
	}
	if a, b := strings.Join(refKeys(s), "|"), strings.Join(subjectKeys(s), "|"); a != b {
		t.Fatalf("keys %q: want %q, got %q", s, a, b)
	}
}

var subjectCases = []string{
	`[12/75] - "Some.Name.German.1080p.part12.rar" yEnc (3/213)`,
	`xyz - [01/14] - "abc.vol003+04.PAR2" yEnc (1/12)`,
	`"a.rar.001"`, `"a.7Z.12"`, `"name.r00"`, `"name.R123"`, `"name.r1234"`, `"name.001"`, `"name.0001"`,
	`"x.part1.rar.par2"`, `"x.mkv.par2"`, `""`, `"" "abcd"`, `"abc`, `a "b" c "d"`,
	`Post (1/2) (3/4)  (5/6)`, `Post  ( 1/2)`, `Post [1 of 3] (1/2)`, `Post (1 of 3]`, `[ 1 / 2 ]x`,
	`yEnc yenc_ xyenc YENC. -yEnc-`, `File 1 of 30 - yEnc (12/150)`, `ab(1/2)(3/4)`, "tab\t(1/2)",
	`[1/2][3/4] - "x.nfo"`, `"Grüße.Männer.part01.rar"`, `"x.vol1+2.par2.par2"`, `"x.+1.par2"`, `".rar"`, `"r00"`,
	`"a.part.rar"`, "\"name.m\u212Av\"", "\"name.\u017Ffv\"", "\"x.PAR\u212A.\u017Ffv\"", `"a.vol+1.par2"`, `"a.zip.1"`, `"a.zip."`, `"a..001"`,
}

func TestSubjectFunctionsMatchExpressions(t *testing.T) {
	for _, s := range subjectCases {
		checkSame(t, s)
	}
	parts := []string{`"`, " ", "\t", "(", ")", "[", "]", "/", "of", "+", ".", "-", "_", "1", "23", "007",
		"vol", "part", "rar", "RAR", "r", "R", "par2", "7z", "zip", "nfo", "mkv", "yenc", "yEnc", "x", "ab", "ü", "\u212A", "\u017F"}
	rng := rand.New(rand.NewSource(1))
	for n := 0; n < 300_000; n++ {
		var b strings.Builder
		for k := rng.Intn(14); k >= 0; k-- {
			b.WriteString(parts[rng.Intn(len(parts))])
		}
		checkSame(t, b.String())
	}
}

func FuzzSubjectFunctions(f *testing.F) {
	for _, s := range subjectCases {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) { checkSame(t, s) })
}

func TestOneSegment(t *testing.T) {
	for s, want := range map[string]bool{
		`[1/3] - "a book.epub" yEnc (1/1) 51234`: true,
		`"a book.epub" yEnc (01/001)`:            true,
		`[2/9] - "show.part01.rar" yEnc (1/120)`: false,
		`(1/1) "x.nfo" yEnc (3/7)`:               false,
		`Xk3PqzL0aR8vTn2WsY5dE9`:                 false,
		`"x.nfo" yEnc`:                           false,
	} {
		if got := OneSegment(s); got != want {
			t.Errorf("%q: %v", s, got)
		}
	}
}

// TestNameRules2026: the rules of 27.12.2026 on the cases they were decided on.
func TestNameRules2026(t *testing.T) {
	for s, want := range map[string]string{
		"kE6uBCRDLsbq3BcnNCH1rnbS1h90sSM0.hbRejNER":        "kE6uBCRDLsbq3BcnNCH1rnbS1h90sSM0", // random ending (6)
		"39536b3216fdaeeb975729fae923d5a4.vol01-03.par2":   "39536b3216fdaeeb975729fae923d5a4", // vol with minus (7)
		"pNbvcyrS5kWlTPsZocCIpwvCBX4uS7J6.vol056+053.par2": "pNbvcyrS5kWlTPsZocCIpwvCBX4uS7J6",
		"VL0olfTDPbGy4E3M6p.r0kTzQa":                       "VL0olfTDPbGy4E3M6p", // looks like .r00 (8)
		"Some.Movie.2020.7z.097":                           "Some.Movie.2020",    // a known suffix: no more cut
		"Name.720p":                                        "Name",
		"Some.Movie.2016.1080p.BluRay.x264-GRP":            "Some.Movie.2016.1080p.BluRay.x264-GRP", // "-" in it
		"ending.toolongforit":                              "ending.toolongforit",
		".hidden":                                          ".hidden",
	} {
		if got := stripSuffixes(s); got != want {
			t.Errorf("%q: %q, want %q", s, got, want)
		}
	}
	for s, want := range map[string]bool{
		`"25ec84d8dbc74254770f58904dba41ec" yEnc (1/68)`:                       true,
		`"25ec84d8dbc74254770f58904dba41ec" yEnc (30/68)`:                      false,
		`[48/62] "6MmdpuM0GCGOfDKtBd0S2rdlTAc3TMEu" yEnc (0001/1329)`:          true,
		`[48/62] "6MmdpuM0GCGOfDKtBd0S2rdlTAc3TMEu" yEnc (0402/1329)`:          false,
		`[276/299] - "iLTLPdDpOppjCE1xkxip2qag8leWRayq.par2" yEnc (1/1) 22056`: true,
		`928b5b7a767c76fb`: false,
	} {
		if got := FirstSegment(s); got != want {
			t.Errorf("FirstSegment %q: %v", s, got)
		}
	}
	// a header finds names stored before endings were cut, and after
	ks := headerKeys("kE6uBCRDLsbq3BcnNCH1rnbS1h90sSM0.hbRejNER")
	if !slices.Contains(ks, "ke6ubcrdlsbq3bcnnch1rnbs1h90ssm0") || !slices.Contains(ks, "ke6ubcrdlsbq3bcnnch1rnbs1h90ssm0.hbrejner") {
		t.Errorf("headerKeys: %q", ks)
	}
}
