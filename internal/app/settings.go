package app

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/config"
	"github.com/baunauhau/nzblnk-turbo/internal/tiles"
	"github.com/baunauhau/nzblnk-turbo/internal/update"
)

// settingsView is what the page's Settings tab shows: the configuration as the file says
// now (read again for each request: an edit shows at once, the running index takes it at
// its next start). No logins and no passwords.
type settingsView struct {
	Version string          `json:"version"`
	Error   string          `json:"error,omitempty"` // the file cannot be read
	Written bool            `json:"written"`         // the file exists
	Paths   []settingsPath  `json:"paths"`
	Servers []settingServer `json:"servers"`
	Search  settingsSearch  `json:"search"`
	Sources []string        `json:"sources"`
	Target  string          `json:"target"`
	Debug   bool            `json:"debug"`
}

type settingsPath struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type settingServer struct {
	Section     string `json:"section"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	SSL         bool   `json:"ssl"`
	Connections int    `json:"connections"`
	First       bool   `json:"first"` // [directsearch]: always reads for the index
	Index       bool   `json:"index"` // reads for the index (the first one always)
	IndexFrom   string `json:"index_from,omitempty"`
	IndexChunk  int    `json:"index_chunk"`           // 0 = the default
	Plain       bool   `json:"index_plain,omitempty"` // index_compress = false
	BudgetMB    int    `json:"index_budget_mb"`
	DatesAs     string `json:"dates_as,omitempty"`
}

type settingsSearch struct {
	Hours        int  `json:"hours"`
	ForwardHours int  `json:"forward_hours"`
	DateCache    bool `json:"date_cache"`
	HeaderIndex  bool `json:"header_index"`
	DefaultChunk int  `json:"default_chunk"`
}

// settingsOf reads the configuration at cfgPath for the Settings tab.
func (env Env) settingsOf(cfgPath string) settingsView {
	v := settingsView{Version: env.Version, Paths: []settingsPath{
		{"Configuration", cfgPath},
		{"Logs", env.Dirs.Logs},
		{"Local index (tiles)", filepath.Join(env.Dirs.Cache, "tiles")},
		{"Date points", filepath.Join(env.Dirs.Cache, "dates")},
	}}
	v.Search.DefaultChunk = tiles.DefaultChunk
	if _, err := os.Stat(cfgPath); err == nil {
		v.Written = true
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		v.Error = err.Error()
		return v
	}
	v.Target, v.Debug, v.Sources = cfg.General.Target, cfg.General.Debug, cfg.Sources
	d := cfg.DirectSearch
	v.Search = settingsSearch{Hours: d.Hours, ForwardHours: d.ForwardHours, DateCache: d.DateCache, HeaderIndex: d.HeaderIndex,
		DefaultChunk: tiles.DefaultChunk}
	server := func(s config.DirectSearch, first bool) settingServer {
		return settingServer{Section: s.Source, Host: s.Host, Port: s.Port, SSL: s.SSL, Connections: s.Connections, First: first,
			Index: first || s.Index, IndexFrom: s.IndexFrom, IndexChunk: s.IndexChunk, Plain: !s.IndexCompress, BudgetMB: s.IndexBudgetMB, DatesAs: s.DatesAs}
	}
	if d.Host != "" {
		s := server(d, true)
		s.Section = "directsearch"
		s.IndexFrom, s.BudgetMB = "", 0 // the first server reads every month, without a budget
		v.Servers = append(v.Servers, s)
	}
	for _, s := range cfg.MoreServers {
		if s.Host != "" {
			v.Servers = append(v.Servers, server(s, false))
		}
	}
	return v
}

// pageExtras: the Settings tab's data and actions for the index page.
func (env Env) pageExtras(cfgPath string) tiles.Extras {
	return tiles.Extras{
		Settings: func() any { return env.settingsOf(cfgPath) },
		Open: func(what string) error {
			if what == "logs" {
				os.MkdirAll(env.Dirs.Logs, 0o700)
				return env.sys().Open(env.Dirs.Logs, false)
			}
			if _, err := os.Stat(cfgPath); err != nil {
				return err
			}
			return env.sys().Open(cfgPath, true)
		},
		Latest: func(ctx context.Context) (string, string, bool, error) {
			r, err := update.Latest(ctx, &http.Client{Timeout: 30 * time.Second})
			if err != nil {
				return "", "", false, err
			}
			return r.Tag, r.URL, update.Newer(r.Tag, env.Version), nil
		},
	}
}
