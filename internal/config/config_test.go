package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func write(t *testing.T, text string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "x.conf")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoad(t *testing.T) {
	p := write(t, "\ufeff# comment\n[General]\ntarget = sabnzbd ; inline\n[SABNZBD]\napi_key = \"k#y;1\"\nport = 9090\n"+
		"[sources]\norder = binsearch, directsearch\n[directsearch]\nhost = news.example.com\nssl = TRUE\nconnections = 40\n")
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.General.Target != "sabnzbd" || c.SABnzbd.APIKey != "k#y;1" || c.SABnzbd.Port != 9090 || !c.DirectSearch.SSL ||
		c.DirectSearch.Connections != 40 || !reflect.DeepEqual(c.Sources, []string{"binsearch", "directsearch"}) {
		t.Fatalf("%+v", c)
	}
	if c.DirectSearch.Hours != 72 || c.Check.MaxMissingFiles != 1 { // defaults kept
		t.Fatalf("%+v", c)
	}
}

func TestLoadErrors(t *testing.T) {
	for text, want := range map[string]string{
		"[general]\ntarget = nzbget\n":                "target must be folder or sabnzbd",
		"[general]\ntarget = sabnzbd\n":               "api_key is empty",
		"[sources]\norder = nzbking\n":                "unknown source",
		"[sources]\norder = binsearch, binsearch\n":   "listed twice",
		"[sources]\norder = easynews\n":               "unknown source",
		"[sources]\norder = directsearch\n":           "host and port are needed",
		"[directsearch]\nconnections = many\n":        "not a number",
		"[general]\ndebug = maybe\n":                  "not true or false",
		"[check]\nmax_missing_segments_percent = x\n": "not a number",
		"[general\n":                     "unclosed section",
		"[general]\ntarget\n":            "expected key = value",
		"[general]\ntarget = \"folder\n": "unclosed quote",
		"[sources]\norder = directsearch\n[directsearch]\nhost = h\nconnections = 0\n": "connections must be",
	} {
		_, err := Load(write(t, text))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: want %q, got %v", text, want, err)
		}
	}
	if _, err := Load(filepath.Join(t.TempDir(), "missing.conf")); err == nil {
		t.Error("missing file loaded")
	}
}

func TestWriteRoundTrip(t *testing.T) {
	c := Default()
	c.General.Target, c.SABnzbd.APIKey, c.Check.MaxMissingSegmentsPercent = "sabnzbd", `a"b\c`, 0.5
	c.Folder.Path = `C:\Users\x\nzb`
	c.Sources = []string{"directsearch", "nzbindex"}
	c.DirectSearch.Host, c.DirectSearch.Password = "news.example.com", "pw with # and ;"
	p := filepath.Join(t.TempDir(), "sub", "n.conf")
	if err := c.Write(p); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	if err := c.Write(p); err == nil {
		t.Fatal("existing file overwritten")
	}
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, c) {
		t.Fatalf("round trip:\n%+v\n%+v", got, c)
	}
}

func TestImport(t *testing.T) {
	old := `[GENERAL]
target = "EXECUTE"
categorize = "auto"
success_wait_time = 5
[EXECUTE]
nzbsavepath = "~/nzbs"
passtoclipboard = true
[SABNZBD]
nzbkey = "abcdef"
addpaused = true
[NZBCheck]
max_missing_segments_percent = 2
[SEARCHENGINES]
nzbindex = 2
nzbking = 1
binsearch = 3
easynews = 4
directsearch = 1
[DIRECTSEARCH]
host = "news.example.com"
username = "user1"
password = "secret1"
connections = 40
`
	c, notes, err := Import(write(t, old))
	if err != nil {
		t.Fatal(err)
	}
	if c.General.Target != "folder" || c.General.SuccessWait != 5 || c.SABnzbd.APIKey != "abcdef" || !c.SABnzbd.AddPaused ||
		c.Check.MaxMissingSegmentsPercent != 2 || c.DirectSearch.Connections != 40 || !strings.HasSuffix(c.Folder.Path, "nzbs") {
		t.Fatalf("%+v", c)
	}
	if !reflect.DeepEqual(c.Sources, []string{"directsearch", "nzbindex", "binsearch"}) {
		t.Fatalf("sources %v", c.Sources)
	}
	all := strings.Join(notes, "\n")
	for _, want := range []string{"nzbking", "categorize", "passtoclipboard", "search engine easynews is not supported"} {
		if !strings.Contains(all, want) {
			t.Errorf("note %q missing:\n%s", want, all)
		}
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c, notes, _ := Import(write(t, "[GENERAL]\ntarget = NZBGET\n[SEARCHENGINES]\ndirectsearch = 1\n")); c.General.Target != "folder" ||
		len(notes) != 3 || !reflect.DeepEqual(c.Sources, []string{"nzbindex", "binsearch"}) {
		t.Fatalf("%+v %v", c, notes)
	}
}

func TestSecrets(t *testing.T) {
	c := Default()
	c.DirectSearch.Username, c.DirectSearch.Password, c.SABnzbd.APIKey, c.SABnzbd.BasicAuthPass = "user1", "longer-secret", "ab", "pw3"
	if got := c.Secrets(); !reflect.DeepEqual(got, []string{"longer-secret", "user1", "pw3"}) {
		t.Fatalf("%v", got)
	}
}

func TestPath(t *testing.T) {
	p, err := Path()
	if err != nil || !strings.HasSuffix(p, filepath.Join("nzblnk-turbo", "nzblnk-turbo.conf")) {
		t.Fatalf("%q %v", p, err)
	}
}
