package config

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
)

// Import converts an nzb-monkey-go configuration file. Settings without a
// counterpart here are reported in notes.
func Import(path string) (c Config, notes []string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return Config{}, nil, err
	}
	defer f.Close()
	in, _, keys, err := parseINIKeys(f)
	if err != nil {
		return Config{}, nil, fmt.Errorf("%s: %w", path, err)
	}
	c = Default()
	r := &reader{f: in}
	note := func(format string, a ...any) { notes = append(notes, fmt.Sprintf(format, a...)) }

	switch t := strings.ToLower(in["general"]["target"]); t {
	case "sabnzbd":
		c.General.Target = "sabnzbd"
	case "nzbget":
		c.General.Target = "nzbget"
	case "", "execute":
		c.General.Target = "folder"
	default:
		c.General.Target = "folder"
		note("target %q is not supported: the NZB is saved to the folder instead", t)
	}
	r.int("general", "success_wait_time", &c.General.SuccessWait)
	r.int("general", "error_wait_time", &c.General.ErrorWait)
	r.bool("general", "debug", &c.General.Debug)
	// [CATEGORIZER] name = regex; nzb-monkey-go used it with categorize = auto
	switch v := strings.ToLower(in["general"]["categorize"]); v {
	case "manual":
		c.General.ChooseCategory = true
		c.General.ChooseSeconds = 0 // nzb-monkey-go waited for the answer
		for _, k := range keys["categorizer"] {
			c.Categories = append(c.Categories, Category{Name: k, Pattern: in["categorizer"][strings.ToLower(k)]})
		}
	case "auto":
		for _, k := range keys["categorizer"] {
			c.Categories = append(c.Categories, Category{Name: k, Pattern: in["categorizer"][strings.ToLower(k)]})
		}
		if len(c.Categories) == 0 {
			note("categorize = \"auto\", but [CATEGORIZER] has no patterns: no categories taken over")
		}
	case "", "off":
	default:
		note("categorize = %q is not supported: categories are chosen by the patterns in [categories]", v)
	}
	if p := in["execute"]["nzbsavepath"]; p != "" {
		c.Folder.Path = expandHome(p)
	}
	r.bool("execute", "category_folder", &c.Folder.CategoryFolder)
	r.bool("execute", "passtofile", &c.Folder.PasswordInName)
	for _, k := range []string{"passtoclipboard", "save_as_zip", "clean_up_enable"} {
		if v := strings.ToLower(in["execute"][k]); v == "true" {
			note("[EXECUTE] %s is not supported", k)
		}
	}
	s := &c.SABnzbd
	r.str("sabnzbd", "host", &s.Host)
	r.int("sabnzbd", "port", &s.Port)
	r.bool("sabnzbd", "ssl", &s.SSL)
	r.bool("sabnzbd", "skip_check", &s.SkipCheck)
	r.str("sabnzbd", "nzbkey", &s.APIKey)
	r.str("sabnzbd", "basicauth_username", &s.BasicAuthUser)
	r.str("sabnzbd", "basicauth_password", &s.BasicAuthPass)
	r.str("sabnzbd", "basepath", &s.BasePath)
	r.str("sabnzbd", "category", &s.Category)
	r.bool("sabnzbd", "addpaused", &s.AddPaused)
	g := &c.NZBGet
	r.str("nzbget", "host", &g.Host)
	r.int("nzbget", "port", &g.Port)
	r.bool("nzbget", "ssl", &g.SSL)
	r.bool("nzbget", "skip_check", &g.SkipCheck)
	r.str("nzbget", "user", &g.Username)
	r.str("nzbget", "pass", &g.Password)
	r.str("nzbget", "basepath", &g.BasePath)
	r.str("nzbget", "category", &g.Category)
	r.bool("nzbget", "addpaused", &g.AddPaused)
	if v, ok := in["nzbcheck"]["max_missing_segments_percent"]; ok {
		if p, err := strconv.ParseFloat(v, 64); err == nil {
			c.Check.MaxMissingSegmentsPercent = p
		}
	}
	r.int("nzbcheck", "max_missing_files", &c.Check.MaxMissingFiles)
	if v, ok := in["nzbcheck"]["enough_missing_segments_percent"]; ok {
		if p, err := strconv.ParseFloat(v, 64); err == nil && p >= 0 {
			c.Check.EnoughMissingPercent = p
		}
	}

	// [SEARCHENGINES]: 0 = off, 1-9 = order
	type eng struct {
		name string
		n    int
	}
	var engs []eng
	for name, v := range in["searchengines"] {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			continue
		}
		if !contains(Sources, name) {
			note("search engine %s is not supported and was dropped", name)
			continue
		}
		engs = append(engs, eng{name, n})
	}
	if len(engs) > 0 {
		sort.Slice(engs, func(i, j int) bool {
			if engs[i].n != engs[j].n {
				return engs[i].n < engs[j].n
			}
			return engs[i].name < engs[j].name
		})
		c.Sources = nil
		for _, e := range engs {
			c.Sources = append(c.Sources, e.name)
		}
	}
	en := &c.Easynews
	r.str("easynews", "username", &en.Username)
	r.str("easynews", "password", &en.Password)
	r.bool("easynews", "subject_search_only", &en.SubjectOnly)
	r.bool("easynews", "oldest_result", &en.Oldest)
	if contains(c.Sources, "easynews") && (en.Username == "" || en.Password == "") {
		c.Sources = remove(c.Sources, "easynews")
		note("easynews has no login and was dropped from the sources")
	}
	if contains(c.Sources, "nzbking") { // nzb-monkey-go had no login for it; the NZBs need one now
		c.Sources = remove(c.Sources, "nzbking")
		note("nzbking was dropped from the sources: its NZBs need a free account now; enter it in [nzbking] and add nzbking to [sources] order")
	}
	d := &c.DirectSearch
	r.str("directsearch", "host", &d.Host)
	r.int("directsearch", "port", &d.Port)
	r.bool("directsearch", "ssl", &d.SSL)
	r.str("directsearch", "username", &d.Username)
	r.str("directsearch", "password", &d.Password)
	r.int("directsearch", "connections", &d.Connections)
	r.int("directsearch", "hours", &d.Hours)
	r.int("directsearch", "forward_hours", &d.ForwardHours)
	r.bool("directsearch", "date_cache", &d.DateCache)
	r.bool("directsearch", "header_index", &d.HeaderIndex)
	if r.err != nil {
		return Config{}, notes, fmt.Errorf("%s: %w", path, r.err)
	}
	if contains(c.Sources, "directsearch") && c.DirectSearch.Host == "" {
		c.Sources = remove(c.Sources, "directsearch")
		note("directsearch has no server and was dropped from the sources")
	}
	if len(c.Sources) == 0 {
		c.Sources = []string{"nzbindex", "binsearch"}
		note("no usable source left: using nzbindex and binsearch")
	}
	return c, notes, nil
}

func remove(list []string, s string) []string {
	var out []string
	for _, x := range list {
		if x != s {
			out = append(out, x)
		}
	}
	return out
}
