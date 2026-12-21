package app

import (
	"context"
	"errors"
	"flag"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/config"
	"github.com/baunauhau/nzblnk-turbo/internal/engines"
	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/link"
	"github.com/baunauhau/nzblnk-turbo/internal/logging"
	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/platform"
	"github.com/baunauhau/nzblnk-turbo/internal/pool"
	"github.com/baunauhau/nzblnk-turbo/internal/targets"
	"github.com/baunauhau/nzblnk-turbo/internal/ui"
)

// Console is what the command line needs from the terminal.
type Console interface {
	UI
	Error(format string, a ...any)
	Success(format string, a ...any)
}

// Env is everything the command line touches outside the process (replaced in tests).
type Env struct {
	Dirs    platform.Dirs
	UI      Console
	Exe     string // this program, for --register
	Wait    bool   // keep the window open for a moment at the end (a terminal)
	Version string
	// OldConfigs are nzb-monkey-go configuration files to import on the first run
	OldConfigs []string
}

// DefaultEnv is the environment of a real run.
func DefaultEnv(version string) (Env, error) {
	d, err := platform.UserDirs()
	if err != nil {
		return Env{}, err
	}
	exe, _ := os.Executable()
	var old []string
	if h, err := os.UserHomeDir(); err == nil {
		old = append(old, filepath.Join(h, ".config", "nzb-monkey-go.conf"))
	}
	c := ui.Console()
	return Env{Dirs: d, UI: c, Exe: exe, Wait: c.Live, Version: version, OldConfigs: old}, nil
}

const usage = `nzblnk-turbo %s - finds the NZB for an NZBLNK link

  nzblnk-turbo "nzblnk:?t=...&h=...&p=...&g=...&d=..."
  nzblnk-turbo -s <header> -g <group> [-g <group>] [-d DD.MM.YYYY|unix time] [-t title] [-p password]

  --register             make this program the handler of nzblnk links (the earlier one is saved)
  --unregister           make the earlier handler the default again
  --import-config <file> convert an nzb-monkey-go configuration file
  --config <file>        use this configuration file
  --debug                write a debug log for this run (no passwords in it)
  --version
`

type multi []string

func (m *multi) String() string     { return strings.Join(*m, " ") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

// Main runs the command line and returns the exit code.
func Main(ctx context.Context, env Env, args []string) int {
	u := env.UI
	fs := flag.NewFlagSet("nzblnk-turbo", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var (
		cfgPath, importPath, header, title, pass, date string
		groups                                         multi
		debug, register, unregister, version           bool
	)
	fs.StringVar(&cfgPath, "config", "", "")
	fs.StringVar(&importPath, "import-config", "", "")
	fs.StringVar(&header, "s", "", "")
	fs.StringVar(&title, "t", "", "")
	fs.StringVar(&pass, "p", "", "")
	fs.StringVar(&date, "d", "", "")
	fs.Var(&groups, "g", "")
	fs.BoolVar(&debug, "debug", false, "")
	fs.BoolVar(&register, "register", false, "")
	fs.BoolVar(&unregister, "unregister", false, "")
	fs.BoolVar(&version, "version", false, "")
	if err := fs.Parse(args); err != nil {
		u.Error("%v", err)
		u.Info(usage, env.Version)
		return 2
	}
	switch {
	case version:
		u.Info("nzblnk-turbo %s", env.Version)
		return 0
	case register:
		msg, err := platform.Register(env.Dirs, env.Exe)
		if err != nil {
			u.Error("Registering failed: %v", err)
			return 1
		}
		u.Success("nzblnk links now open nzblnk-turbo: %s", msg)
		u.Info("Undo with --unregister")
		return 0
	case unregister:
		prev, err := platform.Unregister(env.Dirs)
		if err != nil {
			u.Error("%v", err)
			return 1
		}
		u.Success("nzblnk links open %s again", prev)
		return 0
	}
	if cfgPath == "" {
		cfgPath = filepath.Join(env.Dirs.Config, "nzblnk-turbo.conf")
	}
	if importPath != "" {
		return importConfig(env, importPath, cfgPath)
	}
	if _, err := os.Stat(cfgPath); errors.Is(err, os.ErrNotExist) {
		return firstRun(env, cfgPath)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		u.Error("Configuration: %v", err)
		return env.done(1, 10)
	}

	// the request
	var l link.Link
	switch {
	case fs.NArg() > 0:
		if l, err = link.Parse(fs.Arg(0)); err != nil {
			u.Error("%v", err)
			return env.done(1, cfg.General.ErrorWait)
		}
	case header != "":
		l = link.Link{Header: header, Title: title, Password: pass, Groups: link.Groups(groups)}
		if l.Title == "" {
			l.Title = header
		}
		if date != "" {
			if l.Date, l.Exact, err = link.ParseDate(date); err != nil {
				u.Error("%v", err)
				return 2
			}
		}
	default:
		u.Info(usage, env.Version)
		return 2
	}

	// the debug log: never with secrets
	var mask logging.Masker
	mask.Add(cfg.Secrets()...)
	mask.Add(l.Password)
	log := logging.Discard()
	if debug || cfg.General.Debug {
		lg, path, closeLog, err := logging.File(env.Dirs.Logs, &mask)
		if err != nil {
			u.Warn("No debug log: %v", err)
		} else {
			defer closeLog()
			log = lg
			u.Info("Debug log: %s", path)
		}
	}
	log.Info("start", "version", env.Version, "config", cfgPath, "sources", cfg.Sources, "target", cfg.General.Target)

	a := &App{Target: buildTarget(cfg), UI: u, Log: log, Version: env.Version, DateTimeout: 5 * time.Second,
		Limits: Limits{MaxMissingFiles: cfg.Check.MaxMissingFiles, MaxMissingSegmentsPercent: cfg.Check.MaxMissingSegmentsPercent}}
	var p *pool.Pool
	for _, s := range cfg.Sources {
		switch s {
		case "nzbindex":
			a.Engines = append(a.Engines, engines.NZBIndex())
		case "binsearch":
			a.Engines = append(a.Engines, engines.Binsearch())
		case "easynews":
			u.Warn("Easynews is not available in this version yet: skipped")
		case "directsearch":
			d := cfg.DirectSearch
			p = pool.New(pool.Config{MaxConns: d.Connections, NNTP: nntp.Config{Addr: net.JoinHostPort(d.Host, strconv.Itoa(d.Port)),
				TLS: d.SSL, User: d.Username, Pass: d.Password, Compress: true, DialTimeout: 20 * time.Second}})
			defer p.Close()
			de := &engines.Direct{Pool: p, Workers: d.Connections, Hours: d.Hours, Forward: d.ForwardHours, NoDate: 72}
			cache := filepath.Join(env.Dirs.Cache)
			if d.DateCache {
				dc := index.NewDateCache(filepath.Join(cache, "dates"), d.Host)
				dc.Err = func(err error) { log.Warn("date cache", "err", err) }
				de.Dates = dc
			}
			if d.HeaderIndex {
				de.Index = index.NewHeaderIndex(filepath.Join(cache, "headers"), d.Host, d.HeaderIndexMB)
			}
			a.Engines = append(a.Engines, de)
		}
	}
	t0 := time.Now()
	res, err := a.Run(ctx, l)
	log.Info("end", "took", time.Since(t0).Round(time.Millisecond), "err", err)
	if err != nil {
		u.Error("%v", err)
		return env.done(1, cfg.General.ErrorWait)
	}
	u.Success("Done in %.1f s: %s from %s -> %s", time.Since(t0).Seconds(), l.Title, res.Engine, res.Location)
	return env.done(0, cfg.General.SuccessWait)
}

func buildTarget(cfg config.Config) targets.Target {
	if cfg.General.Target == "sabnzbd" {
		s := cfg.SABnzbd
		return targets.SABnzbd{Host: s.Host, Port: s.Port, SSL: s.SSL, SkipCheck: s.SkipCheck, APIKey: s.APIKey,
			BasicUser: s.BasicAuthUser, BasicPass: s.BasicAuthPass, BasePath: s.BasePath, Category: s.Category, AddPaused: s.AddPaused}
	}
	return targets.Folder{Path: cfg.Folder.Path, CategoryFolder: cfg.Folder.CategoryFolder, PasswordInName: cfg.Folder.PasswordInName}
}

// done keeps a terminal window open for a moment, so the result can be read.
func (env Env) done(code, seconds int) int {
	if env.Wait && seconds > 0 {
		time.Sleep(time.Duration(seconds) * time.Second)
	}
	return code
}

func importConfig(env Env, from, to string) int {
	c, notes, err := config.Import(from)
	if err != nil {
		env.UI.Error("Import: %v", err)
		return 1
	}
	if err := c.Write(to); err != nil {
		env.UI.Error("Import: %v", err)
		return 1
	}
	env.UI.Success("Configuration imported from %s to %s", from, to)
	for _, n := range notes {
		env.UI.Warn("%s", n)
	}
	if err := c.Validate(); err != nil {
		env.UI.Warn("Please check: %v", err)
	}
	return 0
}

// firstRun writes a configuration: imported from nzb-monkey-go if there is one, else the
// defaults for the user to edit.
func firstRun(env Env, path string) int {
	for _, old := range env.OldConfigs {
		if _, err := os.Stat(old); err == nil {
			env.UI.Info("First run: taking over the settings of nzb-monkey-go (%s)", old)
			if code := importConfig(env, old, path); code != 0 {
				return env.done(code, 10)
			}
			env.UI.Info("Check the file, then open the link again.")
			return env.done(0, 10)
		}
	}
	if err := config.Default().Write(path); err != nil {
		env.UI.Error("Writing the configuration: %v", err)
		return env.done(1, 10)
	}
	env.UI.Success("First run: a configuration was written to %s", path)
	env.UI.Info("Enter your Usenet server (and SABnzbd, if you use it) there, then open the link again.")
	return env.done(0, 10)
}
