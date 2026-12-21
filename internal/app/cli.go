package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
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

  --register             make this program the handler of nzblnk links (the earlier one is saved;
                         with --debug every run from a link writes a debug log)
  --unregister           make the earlier handler the default again
  --import-config <file> convert an nzb-monkey-go configuration file
  --config <file>        use this configuration file
  --debug                write a log of this run to send with a bug report (no passwords
                         in it; debug = true in the configuration does this for every run)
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
		var extra []string
		if debug {
			extra = append(extra, "--debug") // every run from a link writes a debug log
		}
		msg, err := platform.Register(env.Dirs, env.Exe, extra...)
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
	log, logPath := logging.Discard(), ""
	if debug || cfg.General.Debug {
		lg, path, closeLog, err := logging.File(env.Dirs.Logs, &mask)
		if err != nil {
			u.Warn("No debug log: %v", err)
		} else {
			defer closeLog()
			log, logPath = lg, path
			u = &logUI{Console: u, log: lg} // the log shows what the user saw
			u.Info("Debug log: %s", path)
		}
	}
	d := cfg.DirectSearch
	log.Info("start", "version", env.Version, "os", runtime.GOOS, "arch", runtime.GOARCH, "go", runtime.Version(),
		"config", cfgPath, "target", cfg.General.Target, "sources", cfg.Sources,
		"check", cfg.Check, "server", net.JoinHostPort(d.Host, strconv.Itoa(d.Port)), "ssl", d.SSL,
		"connections", d.Connections, "hours", d.Hours, "forward_hours", d.ForwardHours,
		"date_cache", d.DateCache, "header_index", d.HeaderIndex, "header_index_max_mb", d.HeaderIndexMB)
	log.Info("rerun", "command", Rerun(l))

	a := &App{Target: buildTarget(cfg), UI: u, Log: log, Version: env.Version,
		DateTimeout: 5 * time.Second, WidenTimeout: 5 * time.Second,
		Limits: Limits{MaxMissingFiles: cfg.Check.MaxMissingFiles, MaxMissingSegmentsPercent: cfg.Check.MaxMissingSegmentsPercent}}
	var p *pool.Pool
	for _, s := range cfg.Sources {
		switch s {
		case "nzbindex":
			a.Engines = append(a.Engines, engines.NZBIndex())
		case "binsearch":
			a.Engines = append(a.Engines, engines.Binsearch())
		case "directsearch":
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
		if logPath != "" {
			u.Info("To report this, send the debug log (it holds no passwords): %s", logPath)
		} else {
			u.Info("To report this, run again with --debug (or set debug = true in %s) and send the log", cfgPath)
		}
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

// logUI shows everything as before and writes it to the debug log as well.
type logUI struct {
	Console
	log *slog.Logger
}

func (l *logUI) put(kind, format string, a []any) { l.log.Info(kind, "msg", fmt.Sprintf(format, a...)) }
func (l *logUI) Step(f string, a ...any)          { l.put("ui step", f, a); l.Console.Step(f, a...) }
func (l *logUI) Info(f string, a ...any)          { l.put("ui info", f, a); l.Console.Info(f, a...) }
func (l *logUI) Warn(f string, a ...any)          { l.put("ui warn", f, a); l.Console.Warn(f, a...) }
func (l *logUI) Error(f string, a ...any)         { l.put("ui error", f, a); l.Console.Error(f, a...) }
func (l *logUI) Success(f string, a ...any)       { l.put("ui success", f, a); l.Console.Success(f, a...) }
func (l *logUI) Progress(m string)                { l.log.Info("ui progress", "msg", m); l.Console.Progress(m) }
func (l *logUI) AskDate(t time.Duration) (time.Time, bool, bool) {
	d, exact, ok := l.Console.AskDate(t)
	l.log.Info("ui date asked", "date", d, "exact", exact, "ok", ok)
	return d, exact, ok
}
func (l *logUI) Confirm(q string, t time.Duration) bool {
	yes := l.Console.Confirm(q, t)
	l.log.Info("ui confirm", "question", q, "yes", yes)
	return yes
}

// Rerun is the command line that repeats the search of l, without its password: a debug
// log carries it, so a report can be tested again.
func Rerun(l link.Link) string {
	args := []string{"nzblnk-turbo", "-s", l.Header}
	for _, g := range l.Groups {
		args = append(args, "-g", g)
	}
	switch {
	case l.Date.IsZero():
	case l.Exact:
		args = append(args, "-d", strconv.FormatInt(l.Date.Unix(), 10))
	default:
		args = append(args, "-d", l.Date.Format("02.01.2006"))
	}
	if l.Title != "" && l.Title != l.Header {
		args = append(args, "-t", l.Title)
	}
	for i, a := range args[1:] {
		if a == "" || strings.ContainsAny(a, " \t\n'\"\\$`!*?[]{}()<>|&;#~") {
			args[i+1] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
	}
	return strings.Join(args, " ")
}
