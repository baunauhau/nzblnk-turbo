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
	if c.DirectSearch.Hours != 30 || c.DirectSearch.ForwardHours != 12 || c.Check.MaxMissingFiles != 1 || c.Check.EnoughMissingPercent != 0.5 { // defaults kept
		t.Fatalf("%+v", c)
	}
}

func TestLoadErrors(t *testing.T) {
	for text, want := range map[string]string{
		"[general]\ntarget = synology\n":                          "target must be folder, sabnzbd or nzbget",
		"[general]\ntarget = nzbget\n[nzbget]\nhost = \"\"\n":     "[nzbget] host and port are needed",
		"[general]\ntarget = nzbget\n[nzbget]\npriority = 1000\n": "priority must be between",
		"[general]\ntarget = sabnzbd\n":                           "api_key is empty",
		"[sources]\norder = nzbcastle\n":                          "unknown source",
		"[sources]\norder = nzbking\n":                            "[nzbking] username and password",
		"[sources]\norder = binsearch, binsearch\n":               "listed twice",
		"[sources]\norder = easynews\n":                           "[easynews] username and password are needed",
		"[sources]\norder = directsearch\n":                       "host and port are needed",
		"[directsearch]\nconnections = many\n":                    "not a number",
		"[general]\ndebug = maybe\n":                              "not true or false",
		"[check]\nmax_missing_segments_percent = x\n":             "not a number",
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
	c.Check.EnoughMissingPercent = 0 // (switched off, and kept so)
	c.Folder.Path = `C:\Users\x\nzb`
	c.Sources = []string{"directsearch", "nzbindex"}
	c.DirectSearch.Host, c.DirectSearch.Password = "news.example.com", "pw with # and ;"
	c.NZBGet = NZBGet{Host: "nas.local", Port: 16789, SSL: true, SkipCheck: true, Username: "adder", Password: "p#w;2",
		BasePath: "nzbget", Category: "movies", AddPaused: true, Priority: -50}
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
	for _, want := range []string{"nzbking", "categorize", "passtoclipboard", "easynews has no login and was dropped"} {
		if !strings.Contains(all, want) {
			t.Errorf("note %q missing:\n%s", want, all)
		}
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c, notes, _ := Import(write(t, "[GENERAL]\ntarget = SYNOLOGYDLS\n[SEARCHENGINES]\ndirectsearch = 1\n")); c.General.Target != "folder" ||
		len(notes) != 3 || !reflect.DeepEqual(c.Sources, []string{"nzbindex", "binsearch"}) {
		t.Fatalf("%+v %v", c, notes)
	}
}

func TestImportNZBGet(t *testing.T) {
	c, _, err := Import(write(t, `[GENERAL]
target = "NZBGET"
[NZBGET]
host = "nas.local"
port = 6790
ssl = true
user = "nzbget"
pass = "tegbzn6789"
basepath = "/ng/"
category = "Movies"
addpaused = true
[SEARCHENGINES]
directsearch = 0
nzbindex = 1
`))
	if err != nil {
		t.Fatal(err)
	}
	want := NZBGet{Host: "nas.local", Port: 6790, SSL: true, Username: "nzbget", Password: "tegbzn6789", BasePath: "/ng/",
		Category: "Movies", AddPaused: true}
	if c.General.Target != "nzbget" || c.NZBGet != want {
		t.Fatalf("%q %+v", c.General.Target, c.NZBGet)
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if s := strings.Join(c.Secrets(), " "); !strings.Contains(s, "tegbzn6789") || !strings.Contains(s, "nzbget") {
		t.Fatalf("secrets %v", c.Secrets())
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

// TestMoreServers: [directsearch.<name>] sections, what they take from [directsearch],
// the order and the checks.
func TestMoreServers(t *testing.T) {
	main := "[directsearch]\nhost = news.example.com\nport = 443\nusername = mainuser\npassword = mainpass\nconnections = 40\nhours = 48\n"
	p := write(t, main+"[DirectSearch.Block]\nhost = block.example.com\nusername = blockuser\npassword = blockpass\nconnections = 8\n"+
		"[directsearch.third]\nhost = third.example.com\nssl = false\n"+
		"[sources]\norder = directsearch.block, nzbindex, directsearch\n")
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c.Sources, []string{"directsearch.block", "nzbindex", "directsearch"}) {
		t.Fatalf("order %v", c.Sources)
	}
	if len(c.MoreServers) != 2 {
		t.Fatalf("servers %+v", c.MoreServers)
	}
	b, ok := c.Server("directsearch.block")
	if !ok || b.Host != "block.example.com" || b.Username != "blockuser" || b.Connections != 8 ||
		b.Port != 443 || b.Hours != 48 || !b.SSL || !b.DateCache { // port, hours, ssl from [directsearch]
		t.Fatalf("block %+v", b)
	}
	third := c.MoreServers[1]
	if third.Source != "directsearch.third" || third.SSL || third.Username != "" || third.Password != "" || third.Connections != 40 {
		t.Fatalf("third %+v (login must not come from [directsearch])", third)
	}
	if len(c.Warnings) != 1 || !strings.Contains(c.Warnings[0], "[directsearch.third] is not in [sources] order") {
		t.Fatalf("warnings %v", c.Warnings)
	}
	for _, s := range []string{"mainuser", "mainpass", "blockuser", "blockpass"} {
		if !contains(c.Secrets(), s) {
			t.Errorf("secret %s not masked", s)
		}
	}

	// without an order: the defaults, then the servers in the order of the file
	c, err = Load(write(t, main+"[directsearch.b]\nhost = b.example.com\n[directsearch.a]\nhost = a.example.com\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"nzbindex", "binsearch", "directsearch", "directsearch.b", "directsearch.a"}; !reflect.DeepEqual(c.Sources, want) || len(c.Warnings) > 0 {
		t.Fatalf("order %v warnings %v", c.Sources, c.Warnings)
	}

	// reading for the index: a server's own choice, never from [directsearch]
	c, err = Load(write(t, "[directsearch]\nhost = news.example.com\nindex = true\nindex_budget_mb = 5\nindex_chunk = 3000\nindex_compress = false\n"+
		"[directsearch.b]\nhost = b.example.com\n[directsearch.a]\nhost = a.example.com\nindex = true\nindex_budget_mb = 2000\nindex_from = 2023-09\nindex_chunk = 5000\nindex_compress = false\n"+
		"[directsearch.c]\nhost = c.example.com\nindex = true\nindex_from = soon\n"))
	if err != nil {
		t.Fatal(err)
	}
	if b, a := c.MoreServers[0], c.MoreServers[1]; b.Index || b.IndexBudgetMB != 0 || !a.Index || a.IndexBudgetMB != 2000 ||
		a.IndexFrom != "2023-09" || c.MoreServers[2].IndexFrom != "" || c.MoreServers[0].IndexFrom != "" {
		t.Fatalf("index keys: b %+v a %+v", b, a)
	}
	if b, a := c.MoreServers[0], c.MoreServers[1]; c.DirectSearch.IndexChunk != 3000 || b.IndexChunk != 0 || a.IndexChunk != 5000 {
		t.Fatalf("index_chunk: main %d b %d a %d", c.DirectSearch.IndexChunk, b.IndexChunk, a.IndexChunk)
	}
	if b, a := c.MoreServers[0], c.MoreServers[1]; c.DirectSearch.IndexCompress || !b.IndexCompress || a.IndexCompress {
		t.Fatalf("index_compress: main %v b %v a %v", c.DirectSearch.IndexCompress, b.IndexCompress, a.IndexCompress)
	}
	if d, _ := Load(write(t, "[directsearch]\nhost = news.example.com\n")); !d.DirectSearch.IndexCompress || !d.DirectSearch.Index {
		t.Fatal("index and index_compress are on by default in [directsearch]")
	}
	// every section the same keys: [directsearch] may leave the index or read only some
	// months, a further server reads the rest; none of it is inherited
	c, err = Load(write(t, "[directsearch]\nhost = news.example.com\nindex = true\nindex_until = 2023-08\nindex_budget_mb = 700\ndates_as = alt.example.com\nindex_renew_minutes = 3\n"+
		"[directsearch.b]\nhost = b.example.com\nindex = true\nindex_from = 2023-09\n[directsearch.c]\nhost = c.example.com\n"+
		"[directsearch.d]\nhost = d.example.com\nindex = true\nindex_until = soon\n"))
	if err != nil {
		t.Fatal(err)
	}
	if d, b := c.DirectSearch, c.MoreServers[0]; d.IndexRenewMinutes != 3 || b.IndexRenewMinutes != 0 {
		t.Fatalf("index_renew_minutes: %d %d", d.IndexRenewMinutes, b.IndexRenewMinutes)
	}
	if d, b, cc := c.DirectSearch, c.MoreServers[0], c.MoreServers[1]; !d.Index || d.IndexUntil != "2023-08" || d.IndexBudgetMB != 700 ||
		b.IndexUntil != "" || b.IndexFrom != "2023-09" || cc.Index || cc.IndexBudgetMB != 0 || cc.DatesAs != "" || c.MoreServers[2].IndexUntil != "" {
		t.Fatalf("index keys: %+v %+v %+v", d, b, cc)
	}
	if c2, err := Load(write(t, c.Text())); err != nil || !reflect.DeepEqual(c2.DirectSearch, c.DirectSearch) || !reflect.DeepEqual(c2.MoreServers, c.MoreServers) {
		t.Fatalf("round trip %v\n%+v\n%+v", err, c2.DirectSearch, c.DirectSearch)
	}
	if c, err := Load(write(t, "[directsearch]\nhost = news.example.com\nindex = false\n")); err != nil || c.DirectSearch.Index {
		t.Fatalf("index = false in [directsearch]: %v", err)
	} else if c2, _ := Load(write(t, c.Text())); c2.DirectSearch.Index {
		t.Fatal("index = false not written")
	}

	// written and read again: the same servers
	c2, err := Load(write(t, c.Text()))
	if err != nil || !reflect.DeepEqual(c2.MoreServers, c.MoreServers) || !reflect.DeepEqual(c2.Sources, c.Sources) {
		t.Fatalf("round trip %v\n%+v\n%+v", err, c2.MoreServers, c.MoreServers)
	}

	for text, want := range map[string]string{
		main + "[sources]\norder = directsearch, directsearch.missing\n":                                     "there is no section [directsearch.missing]",
		main + "[directsearch.x]\nconnections = 8\n":                                                         "[directsearch.x] host and port are needed",
		main + "[directsearch.x]\nhost = x.example.com\nconnections = 0\n":                                   "[directsearch.x] connections must be 1 to 200",
		main + "[directsearch.]\nhost = x.example.com\n":                                                     "may only have letters",
		main + "[directsearch.a.b]\nhost = x.example.com\n":                                                  "may only have letters",
		main + "[directsearch.x]\nhost = x.example.com\n[sources]\norder = directsearch.x, directsearch.x\n": "listed twice",
	} {
		if _, err := Load(write(t, text)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", text, err, want)
		}
	}
	// a server that is not used is not checked
	if _, err := Load(write(t, main+"[directsearch.off]\nconnections = 8\n[sources]\norder = directsearch\n")); err != nil {
		t.Errorf("unused server checked: %v", err)
	}
}

// TestTemplateExample: a new configuration shows how to add a further server, and the
// example, with the # signs removed, is a working configuration.
func TestTemplateExample(t *testing.T) {
	text := Default().Text()
	if !strings.Contains(text, "#[directsearch.block]") {
		t.Fatal("no example in the template")
	}
	text = strings.ReplaceAll(text, "#[directsearch.block]", "[directsearch.block]")
	text = strings.ReplaceAll(text, `#host = "news.other-provider.example"`, `host = "news.other-provider.example"`)
	text = strings.Replace(text, `host = ""`, `host = "news.example.com"`, 1) // [directsearch]
	c, err := Load(write(t, text))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.MoreServers) != 1 || c.MoreServers[0].Host != "news.other-provider.example" {
		t.Fatalf("%+v", c.MoreServers)
	}
}

// TestFAQExamples: every complete example in docs/FAQ.md and docs/FAQ.en.md (one with a
// [directsearch] section) is a valid configuration, and its servers are all in the order.
func TestFAQExamples(t *testing.T) {
	for _, doc := range []string{"../../docs/FAQ.md", "../../docs/FAQ.en.md"} {
		b, err := os.ReadFile(doc)
		if err != nil {
			t.Fatal(err)
		}
		parts := strings.Split(string(b), "```ini\n")
		n := 0
		for _, p := range parts[1:] {
			ex, _, _ := strings.Cut(p, "```")
			if !strings.Contains(ex, "[directsearch]") { // a part: on top of a server
				base := "[directsearch]\nhost = news.example.com\n[directsearch.block]\nhost = block.example.com\n"
				if strings.Contains(ex, "order =") && !strings.Contains(ex, "directsearch.block") {
					base = "[directsearch]\nhost = news.example.com\n"
				}
				if _, err := Load(write(t, base+ex)); err != nil {
					t.Errorf("%s part: %v\n%s", doc, err, ex)
				}
				continue
			}
			n++
			c, err := Load(write(t, ex))
			if err != nil {
				t.Errorf("%s example %d: %v\n%s", doc, n, err, ex)
				continue
			}
			if len(c.Warnings) > 0 {
				t.Errorf("%s example %d: %v", doc, n, c.Warnings)
			}
		}
		if n != 7 {
			t.Errorf("%s: %d complete examples, want 7", doc, n)
		}
	}
}

func TestCategories(t *testing.T) {
	c, err := Load(write(t, "[sources]\norder = nzbindex\n[categories]\nTV = \"s\\d+e\\d+|staffel\"\nMovies = \"1080p|bluray\"\nall = \".\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Categories) != 3 || c.Categories[0].Name != "TV" || c.Categories[1].Name != "Movies" {
		t.Fatalf("%+v", c.Categories)
	}
	for title, want := range map[string]string{
		"Some.Show.S01E02.German.1080p": "TV", // the first match wins
		"A.Movie.2026.BluRay":           "Movies",
		"anything":                      "all",
	} {
		if got := c.CategoryFor(title).Name; got != want {
			t.Errorf("%s: %q, want %q", title, got, want)
		}
	}
	if (Config{}).CategoryFor("x").Name != "" {
		t.Fatal("match without categories")
	}
	for text, want := range map[string]string{
		"[categories]\ntv = \"s(\\d+\"\n": "[categories] tv: not a valid pattern",
		"[categories]\ntv = \n":           "[categories] tv: the pattern is empty",
	} {
		if _, err := Load(write(t, text)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", text, err)
		}
	}
	// written and read again, in order and with the case of the names
	p := filepath.Join(t.TempDir(), "c.conf")
	if err := c.Write(p); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(p); err != nil || !reflect.DeepEqual(got.Categories, c.Categories) {
		t.Fatalf("%+v %v", got.Categories, err)
	}
	// the template has commented examples only
	tmpl := Default()
	tmpl.DirectSearch.Host = "news.example.com"
	if d, err := Load(write(t, tmpl.Text())); err != nil || len(d.Categories) != 0 ||
		!strings.Contains(Default().Text(), "# TV = ") {
		t.Fatalf("%+v %v", d.Categories, err)
	}
}

func TestImportCategories(t *testing.T) {
	old := "[GENERAL]\ncategorize = \"auto\"\n[CATEGORIZER]\nSeries = \"(s\\d+e\\d+)\"\nmovies = \"(x265|1080p)\"\n"
	c, notes, err := Import(write(t, old))
	if err != nil || len(c.Categories) != 2 || c.Categories[0] != (Category{"Series", `(s\d+e\d+)`}) {
		t.Fatalf("%+v %v %v", c.Categories, notes, err)
	}
	c, notes, _ = Import(write(t, strings.Replace(old, "auto", "manual", 1)))
	if len(c.Categories) != 2 || !c.General.ChooseCategory || c.General.ChooseSeconds != 0 {
		t.Fatalf("manual: %+v %+v %v", c.General, c.Categories, notes)
	}
	if Default().General.ChooseCategory || Default().General.ChooseSeconds != 20 {
		t.Fatalf("default %+v", Default().General)
	}
	c.General.ChooseSeconds = 7
	p := filepath.Join(t.TempDir(), "c.conf")
	if err := c.Write(p); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(p); err != nil || got.General != c.General {
		t.Fatalf("%+v %v", got.General, err)
	}
	if _, err := Load(write(t, "[sources]\norder = nzbindex\n[general]\nchoose_category_seconds = -1\n")); err == nil ||
		!strings.Contains(err.Error(), "choose_category_seconds") {
		t.Fatalf("negative: %v", err)
	}
	if c, _, _ := Import(write(t, strings.Replace(old, "auto", "off", 1))); len(c.Categories) != 0 {
		t.Fatalf("off: %+v", c.Categories)
	}
}

func TestImportEasynews(t *testing.T) {
	old := "[GENERAL]\n[SEARCHENGINES]\neasynews = 1\nnzbindex = 2\n[EASYNEWS]\nusername = \"enuser\"\npassword = \"enpass\"\nsubject_search_only = true\noldest_result = true\n"
	c, notes, err := Import(write(t, old))
	if err != nil || c.Sources[0] != "easynews" || c.Easynews != (Easynews{"enuser", "enpass", true, true}) {
		t.Fatalf("%+v %v %v", c.Easynews, c.Sources, err)
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("%v %v", err, notes)
	}
	if s := strings.Join(c.Secrets(), " "); !strings.Contains(s, "enuser") || !strings.Contains(s, "enpass") {
		t.Fatalf("secrets %q", s)
	}
	p := filepath.Join(t.TempDir(), "c.conf")
	if err := c.Write(p); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(p); err != nil || got.Easynews != c.Easynews {
		t.Fatalf("%+v %v", got.Easynews, err)
	}
}

// TestCategorySuggestions: the suggestions of a new configuration are off, and once their
// # is removed they sort typical titles.
func TestCategorySuggestions(t *testing.T) {
	d := Default()
	d.DirectSearch.Host = "news.example.com"
	text := d.Text()
	if c, err := Load(write(t, text)); err != nil || len(c.Categories) != 0 {
		t.Fatalf("off: %+v %v", c.Categories, err)
	}
	var on []string
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(l, "# ") && strings.Contains(l, ` = "`) && strings.Contains(categorySuggestions, l) {
			l = strings.TrimPrefix(l, "# ")
		}
		on = append(on, l)
	}
	c, err := Load(write(t, strings.Join(on, "\n")))
	if err != nil || len(c.Categories) != 5 {
		t.Fatalf("on: %+v %v", c.Categories, err)
	}
	for title, want := range map[string]string{
		"Some.Show.S01E02.German.1080p.WEB.h264": "TV",
		"Some.Show.S02.German.DL.1080p.BluRay":   "TV",
		"Eine Serie - Staffel 3":                 "TV",
		"A.Film.2026.German.DL.2160p.UHD.BluRay": "Movies",
		"Another.Movie.1999.720p.WEB-DL":         "Movies",
		"Artist-Some_Album-2026-FLAC":            "Music",
		"Author - Title (2026) EPUB":             "Books",
		"Ein Hörbuch - Teil 1":                   "Books",
		"SomeTool.v3.2.x64.Portable":             "Software",
		"Garden.Photos.2026":                     "",
		"Finance.Report.2026.1080.Lines":         "",
	} {
		if got := c.CategoryFor(title).Name; got != want {
			t.Errorf("%s: %q, want %q", title, got, want)
		}
	}
}

// TestOtherSections: a section of another program (nzblnk-indexer's [network]) is kept as
// it is, and its secrets are masked in logs.
func TestOtherSections(t *testing.T) {
	c, err := Load(write(t, "[sources]\norder = binsearch\n[network]\nlisten = 127.0.0.1:8091\nkey = 0123456789abcdef\n"))
	if err != nil || c.Others["network"]["listen"] != "127.0.0.1:8091" || len(c.Others) != 1 {
		t.Fatalf("%+v %v", c.Others, err)
	}
	if !strings.Contains(strings.Join(c.Secrets(), " "), "0123456789abcdef") {
		t.Fatal("the key is not masked in logs")
	}
}

func TestDatesAs(t *testing.T) {
	c, err := Load(write(t, "[sources]\norder = directsearch, directsearch.us\n[directsearch]\nhost = news-eu.example.com\n"+
		"[directsearch.us]\nhost = news-us.example.com\ndates_as = news-eu.example.com\n"))
	if err != nil || c.DirectSearch.DatesAs != "" || len(c.MoreServers) != 1 || c.MoreServers[0].DatesAs != "news-eu.example.com" {
		t.Fatalf("%+v %v", c.MoreServers, err)
	}
}
