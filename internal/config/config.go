package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Config is the whole configuration.
type Config struct {
	General      General
	Folder       Folder
	SABnzbd      SABnzbd
	Check        Check
	Sources      []string // in this order: nzbindex, binsearch, easynews, directsearch
	Easynews     Easynews
	DirectSearch DirectSearch
}

// General settings.
type General struct {
	Target      string // folder or sabnzbd
	SuccessWait int    // seconds the window stays open after success
	ErrorWait   int    // ... after an error
	Debug       bool   // write a debug log for every run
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

// Check decides when an NZB is good enough.
type Check struct {
	MaxMissingSegmentsPercent float64
	MaxMissingFiles           int
}

// Easynews is the optional Easynews source.
type Easynews struct {
	Username, Password string
}

// DirectSearch is the Usenet server for the direct search.
type DirectSearch struct {
	Host          string
	Port          int
	SSL           bool
	Username      string
	Password      string
	Connections   int
	Hours         int // searched before the date of the link
	ForwardHours  int // and after it
	DateCache     bool
	HeaderIndex   bool
	HeaderIndexMB int
}

// Sources known to this version.
var Sources = []string{"nzbindex", "binsearch", "easynews", "directsearch"}

// Default returns the configuration used for keys a file does not set.
func Default() Config {
	return Config{
		General: General{Target: "folder", SuccessWait: 3, ErrorWait: 10},
		Folder:  Folder{Path: filepath.Join(home(), "Downloads", "nzb"), PasswordInName: true},
		SABnzbd: SABnzbd{Host: "localhost", Port: 8080},
		Check:   Check{MaxMissingSegmentsPercent: 1, MaxMissingFiles: 1},
		Sources: []string{"nzbindex", "binsearch", "directsearch"},
		DirectSearch: DirectSearch{Port: 563, SSL: true, Connections: 20, Hours: 72, ForwardHours: 72,
			DateCache: true, HeaderIndex: true, HeaderIndexMB: 500},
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
	in, err := parseINI(f)
	if err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	c := Default()
	r := &reader{f: in}
	r.str("general", "target", &c.General.Target)
	r.int("general", "success_wait", &c.General.SuccessWait)
	r.int("general", "error_wait", &c.General.ErrorWait)
	r.bool("general", "debug", &c.General.Debug)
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
	if v, ok := in["check"]["max_missing_segments_percent"]; ok && v != "" {
		p, err := strconv.ParseFloat(v, 64)
		if err != nil && r.err == nil {
			r.err = fmt.Errorf("[check] max_missing_segments_percent: not a number: %q", v)
		}
		c.Check.MaxMissingSegmentsPercent = p
	}
	r.int("check", "max_missing_files", &c.Check.MaxMissingFiles)
	if v, ok := in["sources"]["order"]; ok {
		c.Sources = splitList(v)
	}
	r.str("easynews", "username", &c.Easynews.Username)
	r.str("easynews", "password", &c.Easynews.Password)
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
	r.int("directsearch", "header_index_max_mb", &d.HeaderIndexMB)
	if r.err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, r.err)
	}
	c.Folder.Path = expandHome(c.Folder.Path)
	return c, c.Validate()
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
	default:
		bad("[general] target must be folder or sabnzbd, not %q", c.General.Target)
	}
	if len(c.Sources) == 0 {
		bad("[sources] order is empty")
	}
	seen := map[string]bool{}
	for _, s := range c.Sources {
		if !contains(Sources, s) {
			bad("[sources] unknown source %q (known: %s)", s, strings.Join(Sources, ", "))
		}
		if seen[s] {
			bad("[sources] %s listed twice", s)
		}
		seen[s] = true
	}
	if seen["easynews"] && (c.Easynews.Username == "" || c.Easynews.Password == "") {
		bad("[easynews] username and password are needed for the easynews source")
	}
	if seen["directsearch"] {
		d := c.DirectSearch
		if d.Host == "" || d.Port <= 0 || d.Port > 65535 {
			bad("[directsearch] host and port are needed")
		}
		if d.Connections < 1 || d.Connections > 200 {
			bad("[directsearch] connections must be 1 to 200")
		}
		if d.Hours < 1 || d.ForwardHours < 0 {
			bad("[directsearch] hours must be at least 1, forward_hours at least 0")
		}
	}
	if c.Check.MaxMissingSegmentsPercent < 0 || c.Check.MaxMissingFiles < 0 {
		bad("[check] limits must not be negative")
	}
	return errors.Join(errs...)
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
	var out []string
	for _, s := range []string{c.DirectSearch.Username, c.DirectSearch.Password, c.Easynews.Username,
		c.Easynews.Password, c.SABnzbd.APIKey, c.SABnzbd.BasicAuthUser, c.SABnzbd.BasicAuthPass} {
		if len(s) >= 3 { // shorter values would mask ordinary text
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return len(out[i]) > len(out[j]) }) // longest first
	return out
}
