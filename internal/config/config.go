package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Config is the whole configuration.
type Config struct {
	General      General
	Folder       Folder
	SABnzbd      SABnzbd
	NZBGet       NZBGet
	Easynews     Easynews
	NZBKing      NZBKing
	Check        Check
	Sources      []string // in this order: nzbindex, binsearch, directsearch, directsearch.<name>
	DirectSearch DirectSearch
	// MoreServers: the sections [directsearch.<name>], in the order of the file
	MoreServers []DirectSearch
	// Categories: [categories], in the order of the file
	Categories []Category
	// Others: the sections this program does not read, as they are (lower-case names and
	// keys): they belong to programs that share the file (nzblnk-indexer); nil = none
	Others map[string]map[string]string
	// Warnings: things in the file that are allowed but probably not meant
	Warnings []string
}

// General settings.
type General struct {
	Target      string // folder, sabnzbd or nzbget
	SuccessWait int    // seconds the window stays open after success
	ErrorWait   int    // ... after an error
	Debug       bool   // write a debug log for every run
	// FoundLog: keep a local log of every request (header, groups, date, what was found,
	// how big, how long it took) in the cache folder, stats/found.jsonl
	FoundLog bool
	// PauseDownloader: while a direct search reads from a news server SABnzbd or NZBGet
	// downloads from too, pause its downloads (resumed right after, or by the downloader
	// itself after 5 minutes); otherwise the search takes only the connections it leaves
	PauseDownloader bool
	// ChooseCategory: offer the categories of the target for a choice by hand
	ChooseCategory bool
	// ChooseSeconds: how long the choice waits before the preselected category is taken
	// (0 = wait without a limit)
	ChooseSeconds int
	// DateSeconds: how long to wait for a date when the link has none (0 = do not ask);
	// typing stops the clock
	DateSeconds int
}

// Folder is the folder target.
type Folder struct {
	Path           string
	CategoryFolder bool // a sub-folder per category
	PasswordInName bool // append {{password}} to the file name
}

// SABnzbd is the SABnzbd target.
type SABnzbd struct {
	Host          string
	Port          int
	SSL           bool
	SkipCheck     bool // do not verify the TLS certificate
	APIKey        string
	BasicAuthUser string
	BasicAuthPass string
	BasePath      string
	Category      string
	AddPaused     bool
}

// NZBGet is the NZBGet target.
type NZBGet struct {
	Host      string
	Port      int
	SSL       bool
	SkipCheck bool // do not verify the TLS certificate
	Username  string
	Password  string
	BasePath  string
	Category  string
	AddPaused bool
	Priority  int
}

// Easynews is the login of the Easynews web search (source easynews).
type Easynews struct {
	Username, Password string
	SubjectOnly        bool // search the subjects only, not the keywords
	Oldest             bool // several posts and no date: the oldest, not the newest
}

// NZBKing is the (free) account at NZBKing (source nzbking): its search is open, its NZBs
// need a sign-in.

type NZBKing struct {
	Username, Password string
}

// Category is a category for the target, chosen when Pattern (a regular expression, upper
// and lower case alike) matches the title of the link.
type Category struct {
	Name    string
	Pattern string
}

// CategoryFor returns the first category whose pattern matches title ("" if none).
func (c Config) CategoryFor(title string) Category {
	for _, cat := range c.Categories {
		if re, err := regexp.Compile("(?i)" + cat.Pattern); err == nil && re.MatchString(title) {
			return cat
		}
	}
	return Category{}
}

// Check decides when an NZB is good enough.
type Check struct {
	MaxMissingSegmentsPercent float64
	MaxMissingFiles           int
	// EnoughMissingPercent: a post with every file, fewer than this many percent of its
	// segments missing and PAR2 volumes that repair them ends the search at once instead
	// of reading the other groups for the last few segments (0 = search on)
	EnoughMissingPercent float64
	// Merge: put the parts of a post that several sources found together into one NZB
	Merge bool
}

// DirectSearch is a Usenet server for the direct search.
type DirectSearch struct {
	// Source is its name in [sources] order: directsearch, or directsearch.<name> for a
	// further server
	Source       string
	Host         string
	Port         int
	SSL          bool
	Username     string
	Password     string
	Connections  int
	Hours        int // searched before the date of the link
	ForwardHours int // and after it
	DateCache    bool
	HeaderIndex  bool
	// ParallelGroups: the groups of a link are searched at the same time, sharing the
	// connections (false: one after the other)
	ParallelGroups bool
	// Index: the server reads for the local index ([directsearch]: on unless index = false,
	// further servers: off unless index = true); the first one that does also maps the
	// months and lists the groups. IndexBudgetMB: the most it reads in one run of the index
	// (0 = no limit). The index keys are each server's own: never taken from [directsearch].
	Index         bool
	IndexBudgetMB int
	// IndexFrom (YYYY-MM, "" = none): the index reads the months from this one on only on
	// this server, the earlier ones never (its overview reaches back only so far)
	IndexFrom string
	// IndexUntil (YYYY-MM, "" = none): the index never reads the months after this one on
	// this server (another server reads them)
	IndexUntil string
	// IndexChunk: the articles one request of the index asks for on this server (0 = the
	// default, 20,000); some servers answer old months faster in smaller requests
	IndexChunk int
	// IndexCompress: the index reads this server's headers compressed (default); false =
	// plain, about 6.5 times the bytes but half the CPU a header: for a wide line next to
	// the server, when the cores are the limit
	IndexCompress bool
	// IndexRenewMinutes (0 = never): the index closes a connection to this server after
	// about this many minutes and opens a new one (some servers serve a connection slower
	// the longer it is in use)
	IndexRenewMinutes int
	// DatesAs: the host whose date points this server uses (two host names of one
	// provider with the same article numbers); "" = its own
	DatesAs string
}

// DefaultEnoughMissing: see Check.EnoughMissingPercent.
const DefaultEnoughMissing = 0.5

// Sources known to this version; further servers are directsearch.<name>.
var Sources = []string{"nzbindex", "binsearch", "nzbking", "easynews", "directsearch"}

// ServerPrefix starts the section and source name of a further direct search server.
const ServerPrefix = "directsearch."

// ownSections: the sections this program reads (and those of ServerPrefix).
var ownSections = map[string]bool{"general": true, "folder": true, "sabnzbd": true, "nzbget": true, "easynews": true,
	"nzbking": true, "check": true, "sources": true, "directsearch": true, "categories": true}

// validName: the part after directsearch. (sections are read in lower case)
var validName = regexp.MustCompile(`^[a-z0-9_-]+$`)

// Servers returns every direct search server, the main one first.
func (c Config) Servers() []DirectSearch {
	return append([]DirectSearch{c.DirectSearch}, c.MoreServers...)
}

// Server returns the server of a source name (directsearch or directsearch.<name>).
func (c Config) Server(source string) (DirectSearch, bool) {
	for _, s := range c.Servers() {
		if s.Source == source {
			return s, true
		}
	}
	return DirectSearch{}, false
}

// IsServer: the source is a direct search server.
func IsServer(source string) bool {
	return source == "directsearch" || strings.HasPrefix(source, ServerPrefix)
}

// Default returns the configuration used for keys a file does not set.
func Default() Config {
	return Config{
		General: General{Target: "folder", SuccessWait: 3, ErrorWait: 10, ChooseSeconds: 20, DateSeconds: 60, PauseDownloader: true},
		Folder:  Folder{Path: filepath.Join(home(), "Downloads", "nzb"), PasswordInName: true},
		SABnzbd: SABnzbd{Host: "localhost", Port: 8080},
		NZBGet:  NZBGet{Host: "localhost", Port: 6789},
		Check:   Check{MaxMissingSegmentsPercent: 1, MaxMissingFiles: 1, EnoughMissingPercent: DefaultEnoughMissing, Merge: true},
		Sources: []string{"nzbindex", "binsearch", "directsearch"},
		DirectSearch: DirectSearch{Source: "directsearch", Port: 563, SSL: true, Connections: 20, Hours: 30, ForwardHours: 12,
			DateCache: true, HeaderIndex: true, ParallelGroups: true, Index: true, IndexCompress: true},
	}
}

func home() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return h
}

// Path is the default location of the configuration file.
func Path() (string, error) {
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "nzblnk-turbo", "nzblnk-turbo.conf"), nil
}

// Load reads a configuration file; keys it does not set keep their default.
func Load(path string) (Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return Config{}, err
	}
	defer f.Close()
	in, sections, keys, err := parseINIKeys(f)
	if err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	c := Default()
	r := &reader{f: in}
	r.str("general", "target", &c.General.Target)
	r.int("general", "success_wait", &c.General.SuccessWait)
	r.int("general", "error_wait", &c.General.ErrorWait)
	r.bool("general", "choose_category", &c.General.ChooseCategory)
	r.int("general", "choose_category_seconds", &c.General.ChooseSeconds)
	r.int("general", "date_prompt_seconds", &c.General.DateSeconds)
	r.bool("general", "debug", &c.General.Debug)
	r.bool("general", "found_log", &c.General.FoundLog)
	r.bool("general", "pause_downloader", &c.General.PauseDownloader)
	r.str("folder", "path", &c.Folder.Path)
	r.bool("folder", "category_folder", &c.Folder.CategoryFolder)
	r.bool("folder", "password_in_name", &c.Folder.PasswordInName)
	s := &c.SABnzbd
	r.str("sabnzbd", "host", &s.Host)
	r.int("sabnzbd", "port", &s.Port)
	r.bool("sabnzbd", "ssl", &s.SSL)
	r.bool("sabnzbd", "skip_check", &s.SkipCheck)
	r.str("sabnzbd", "api_key", &s.APIKey)
	r.str("sabnzbd", "basicauth_username", &s.BasicAuthUser)
	r.str("sabnzbd", "basicauth_password", &s.BasicAuthPass)
	r.str("sabnzbd", "basepath", &s.BasePath)
	r.str("sabnzbd", "category", &s.Category)
	r.bool("sabnzbd", "add_paused", &s.AddPaused)
	g := &c.NZBGet
	r.str("nzbget", "host", &g.Host)
	r.int("nzbget", "port", &g.Port)
	r.bool("nzbget", "ssl", &g.SSL)
	r.bool("nzbget", "skip_check", &g.SkipCheck)
	r.str("nzbget", "username", &g.Username)
	r.str("nzbget", "password", &g.Password)
	r.str("nzbget", "basepath", &g.BasePath)
	r.str("nzbget", "category", &g.Category)
	r.bool("nzbget", "add_paused", &g.AddPaused)
	r.int("nzbget", "priority", &g.Priority)
	en := &c.Easynews
	r.str("easynews", "username", &en.Username)
	r.str("easynews", "password", &en.Password)
	r.bool("easynews", "subject_search_only", &en.SubjectOnly)
	r.bool("easynews", "oldest_result", &en.Oldest)
	r.str("nzbking", "username", &c.NZBKing.Username)
	r.str("nzbking", "password", &c.NZBKing.Password)
	for _, k := range keys["categories"] {
		c.Categories = append(c.Categories, Category{Name: k, Pattern: in["categories"][strings.ToLower(k)]})
	}
	if v, ok := in["check"]["max_missing_segments_percent"]; ok && v != "" {
		p, err := strconv.ParseFloat(v, 64)
		if err != nil && r.err == nil {
			r.err = fmt.Errorf("[check] max_missing_segments_percent: not a number: %q", v)
		}
		c.Check.MaxMissingSegmentsPercent = p
	}
	if v, ok := in["check"]["enough_missing_segments_percent"]; ok && v != "" {
		p, err := strconv.ParseFloat(v, 64)
		if err != nil && r.err == nil {
			r.err = fmt.Errorf("[check] enough_missing_segments_percent: not a number: %q", v)
		}
		c.Check.EnoughMissingPercent = p
	}
	for sec, kv := range in {
		if !ownSections[sec] && !strings.HasPrefix(sec, ServerPrefix) && sec != "" {
			if c.Others == nil {
				c.Others = map[string]map[string]string{}
			}
			c.Others[sec] = kv
		}
	}
	r.int("check", "max_missing_files", &c.Check.MaxMissingFiles)
	r.bool("check", "merge", &c.Check.Merge)
	r.server("directsearch", &c.DirectSearch)
	// further servers: what a section leaves out comes from [directsearch], except the
	// host and the login, which belong to the server
	for _, sec := range sections {
		if !strings.HasPrefix(sec, ServerPrefix) {
			continue
		}
		s := c.DirectSearch
		s.Source, s.Host, s.Username, s.Password = sec, "", "", ""
		s.Index, s.IndexBudgetMB, s.IndexFrom, s.IndexUntil, s.IndexChunk, s.DatesAs = false, 0, "", "", 0, "" // the server's own choice
		s.IndexRenewMinutes = 0
		s.IndexCompress = true
		r.server(sec, &s)
		c.MoreServers = append(c.MoreServers, s)
	}
	if v, ok := in["sources"]["order"]; ok {
		c.Sources = splitList(v)
		for _, s := range c.MoreServers {
			if !contains(c.Sources, s.Source) {
				c.Warnings = append(c.Warnings, fmt.Sprintf("[%s] is not in [sources] order: not used", s.Source))
			}
		}
	} else {
		for _, s := range c.MoreServers { // without an order: after the main server
			c.Sources = append(c.Sources, s.Source)
		}
	}
	if r.err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, r.err)
	}
	c.Folder.Path = expandHome(c.Folder.Path)
	return c, c.Validate()
}

// SetSources replaces the order of the sources (--sources) and checks the result; the
// warnings about servers missing from the order no longer apply.
func (c *Config) SetSources(list string) error {
	c.Sources = splitList(list)
	c.Warnings = nil
	return c.Validate()
}

func splitList(v string) []string {
	var out []string
	for _, s := range strings.FieldsFunc(strings.ToLower(v), func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
		out = append(out, s)
	}
	return out
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		return filepath.Join(home(), p[1:])
	}
	return p
}

// Validate reports every problem at once.
func (c Config) Validate() error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	switch c.General.Target {
	case "folder":
		if c.Folder.Path == "" {
			bad("[folder] path is empty")
		}
	case "sabnzbd":
		if c.SABnzbd.Host == "" || c.SABnzbd.Port <= 0 || c.SABnzbd.Port > 65535 {
			bad("[sabnzbd] host and port are needed")
		}
		if c.SABnzbd.APIKey == "" {
			bad("[sabnzbd] api_key is empty")
		}
	case "nzbget":
		if c.NZBGet.Host == "" || c.NZBGet.Port <= 0 || c.NZBGet.Port > 65535 {
			bad("[nzbget] host and port are needed")
		}
		if c.NZBGet.Priority < -100 || c.NZBGet.Priority > 900 {
			bad("[nzbget] priority must be between -100 and 900, not %d", c.NZBGet.Priority)
		}
	default:
		bad("[general] target must be folder, sabnzbd or nzbget, not %q", c.General.Target)
	}
	if len(c.Sources) == 0 {
		bad("[sources] order is empty")
	}
	if contains(c.Sources, "easynews") && (c.Easynews.Username == "" || c.Easynews.Password == "") {
		bad("[easynews] username and password are needed for the source easynews")
	}
	if contains(c.Sources, "nzbking") && (c.NZBKing.Username == "" || c.NZBKing.Password == "") {
		bad("[nzbking] username and password of a (free) account at nzbking.com are needed for the source nzbking")
	}
	for _, cat := range c.Categories {
		if cat.Pattern == "" {
			bad("[categories] %s: the pattern is empty", cat.Name)
		} else if _, err := regexp.Compile("(?i)" + cat.Pattern); err != nil {
			bad("[categories] %s: not a valid pattern: %v", cat.Name, err)
		}
	}
	seen := map[string]bool{}
	for _, s := range c.Sources {
		_, isServer := c.Server(s)
		switch {
		case contains(Sources, s) || isServer:
		case strings.HasPrefix(s, ServerPrefix):
			bad("[sources] %s: there is no section [%s]", s, s)
		default:
			bad("[sources] unknown source %q (known: %s)", s, strings.Join(c.known(), ", "))
		}
		if seen[s] {
			bad("[sources] %s listed twice", s)
		}
		seen[s] = true
	}
	for _, d := range c.MoreServers {
		if !validName.MatchString(strings.TrimPrefix(d.Source, ServerPrefix)) {
			bad("[%s]: the name after %s may only have letters, digits, - and _", d.Source, ServerPrefix)
		}
	}
	for _, d := range c.Servers() {
		if !seen[d.Source] {
			continue
		}
		if d.Host == "" || d.Port <= 0 || d.Port > 65535 {
			bad("[%s] host and port are needed", d.Source)
		}
		if d.Connections < 1 || d.Connections > 200 {
			bad("[%s] connections must be 1 to 200", d.Source)
		}
		if d.Hours < 1 || d.ForwardHours < 0 {
			bad("[%s] hours must be at least 1, forward_hours at least 0", d.Source)
		}
	}
	if c.General.DateSeconds < 0 {
		c.General.DateSeconds = 0
	}
	if c.General.ChooseSeconds < 0 {
		bad("[general] choose_category_seconds must not be negative")
	}
	if c.Check.MaxMissingSegmentsPercent < 0 || c.Check.MaxMissingFiles < 0 || c.Check.EnoughMissingPercent < 0 {
		bad("[check] limits must not be negative")
	}
	return errors.Join(errs...)
}

// known: the source names this configuration allows.
func (c Config) known() []string {
	out := append([]string{}, Sources...)
	for _, s := range c.MoreServers {
		out = append(out, s.Source)
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// Secrets returns the values a log must never contain.
func (c Config) Secrets() []string {
	all := []string{c.SABnzbd.APIKey, c.SABnzbd.BasicAuthUser, c.SABnzbd.BasicAuthPass, c.NZBGet.Username, c.NZBGet.Password,
		c.Easynews.Username, c.Easynews.Password, c.NZBKing.Username, c.NZBKing.Password}
	// sections read by other programs (nzblnk-indexer): what is named like a secret
	for _, sec := range c.Others {
		for k, v := range sec {
			if k == "key" || k == "password" || k == "apikey" || k == "api_key" {
				all = append(all, v)
			}
		}
	}
	for _, d := range c.Servers() {
		all = append(all, d.Username, d.Password)
	}
	var out []string
	for _, s := range all {
		if len(s) >= 3 { // shorter values would mask ordinary text
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return len(out[i]) > len(out[j]) }) // longest first
	return out
}
