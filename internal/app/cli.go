package app

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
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
	"github.com/baunauhau/nzblnk-turbo/internal/search"
	"github.com/baunauhau/nzblnk-turbo/internal/share"
	"github.com/baunauhau/nzblnk-turbo/internal/stats"
	"github.com/baunauhau/nzblnk-turbo/internal/targets"
	"github.com/baunauhau/nzblnk-turbo/internal/tiles"
	"github.com/baunauhau/nzblnk-turbo/internal/ui"
	"github.com/baunauhau/nzblnk-turbo/internal/update"
	"github.com/baunauhau/nzblnk-turbo/internal/viz"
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
	// InstallPath: where --install copies the program ("" = it stays where it is: macOS,
	// Windows)
	InstallPath string
	// Portable (Windows): the program keeps all its files in its own folder, and started
	// without anything (a double click) it sets itself up there without asking
	Portable bool
	// Earlier: configurations of an earlier nzblnk-turbo (another folder, or the places of
	// versions up to 1.2), taken over as they are on the first run
	Earlier []string
	// OldCopy: a copy of the program an earlier version installed; --install removes it
	OldCopy string
	// Sleep waits at the end (nil: time.Sleep)
	Sleep func(time.Duration)
	// Sys registers the program with the desktop (nil fields: the real one)
	Sys System
	// Board: where the live board of a search is drawn (nil = none: no terminal, or one
	// that cannot draw it); BoardColor: with colours
	Board      io.Writer
	BoardColor bool
	// IndexExtras adds to the index what another program brings (nzblnk-indexer): called
	// before the jobs run (nil = nothing)
	IndexExtras func(ctx context.Context, cfg config.Config, env Env, st *tiles.Store, cr *tiles.Crawler, u Console)
}

// System is the part of the platform the command line changes.
type System struct {
	Register   func(d platform.Dirs, exe string, args ...string) (string, error)
	Unregister func(d platform.Dirs) (string, error)
	Remove     func(d platform.Dirs) error
	// Ours: nzblnk links open this program now (exe: the running program)
	Ours func(exe string) bool
	// AddEntries / RemoveEntries: Start menu and installed apps (Windows)
	AddEntries    func(d platform.Dirs, exe, version string) (string, error)
	RemoveEntries func() error
	// RenameEntries: menu entries of an earlier version get their new names in place
	RenameEntries func() (bool, error)
	// Open shows a file in an editor (text) or a folder in the file manager
	Open func(path string, text bool) error
	// Handler names what opens nzblnk links now ("" = nothing)
	Handler func() string
	// TakeOver makes this program the handler where another app holds the links (macOS)
	TakeOver func(d platform.Dirs, exe string) (string, error)
}

func (env Env) sys() System {
	s := env.Sys
	if s.Register == nil {
		s.Register = platform.Register
	}
	if s.TakeOver == nil {
		s.TakeOver = platform.TakeOver
	}
	if s.Unregister == nil {
		s.Unregister = platform.Unregister
	}
	if s.Remove == nil {
		s.Remove = platform.Remove
	}
	if s.Ours == nil {
		s.Ours = platform.Ours
	}
	if s.AddEntries == nil {
		s.AddEntries = platform.AddEntries
	}
	if s.RemoveEntries == nil {
		s.RemoveEntries = platform.RemoveEntries
	}
	if s.RenameEntries == nil {
		s.RenameEntries = platform.RenameEntries
	}
	if s.Open == nil {
		s.Open = platform.Open
	}
	if s.Handler == nil {
		s.Handler = platform.Handler
	}
	return s
}

// DefaultEnv is the environment of a real run.
func DefaultEnv(version string) (Env, error) {
	exe, _ := os.Executable()
	d, err := platform.ProgramDirs(exe)
	if err != nil {
		return Env{}, err
	}
	old := platform.OldConfigs(d, exe)
	earlier, oldCopy := platform.Earlier(d, exe)
	c := ui.Console()
	inst, _ := platform.InstallPath()
	env := Env{Dirs: d, UI: c, Exe: exe, Wait: c.Live, Version: version, OldConfigs: old, InstallPath: inst,
		Portable: platform.Portable, Earlier: earlier, OldCopy: oldCopy}
	// the board needs a terminal that understands cursor movement: on Windows only the
	// Windows Terminal is known to (the old console shows the codes as text)
	if c.Live && os.Getenv("TERM") != "dumb" && (runtime.GOOS != "windows" || os.Getenv("WT_SESSION") != "") {
		env.Board, env.BoardColor = os.Stdout, c.Color
	}
	return env, nil
}

const usage = `nzblnk-turbo %s - finds the NZB for an NZBLNK link

  nzblnk-turbo "nzblnk:?t=...&h=...&p=...&g=...&d=..."
  nzblnk-turbo -s <header> -g <group> [-g <group>] [-d DD.MM.YYYY|unix time] [-t title] [-p password]
  nzblnk-turbo links.txt | --file <file>
                         search every nzblnk link in the file (a list, or text copied from a
                         forum post), one after the other, with a summary at the end

  --install              install for this user: copy the program to its place (Windows: it
                         stays in its folder, a double click does the same), make it the
                         handler of nzblnk links (the earlier one is saved) and set up the
                         configuration (taken over from nzb-monkey-go if there is one)
  --uninstall            undo --install; configuration, caches and logs are kept
  --register             make this program the handler of nzblnk links (the earlier one is saved;
                         with --debug every run from a link writes a debug log)
  --unregister           make the earlier handler the default again (without one: stop
                         handling nzblnk links); the program stays
  --open-config          open the configuration in an editor (written first if there is none)
  --open-logs            open the folder of the debug logs
  --update               download the newest release from GitHub and put it in the place of
                         this program, after checking its checksum (on macOS: the app in
                         the place of the app, if its folder may be written)
  --paths                show where the program, its configuration, caches and logs are
  --index                show the local index in the browser, and fill it from your news
                         server (on this machine only; closing its window ends it; if it
                         runs already, only the browser opens)
  --index-port <n>       the port for --index (default: any free one)
  --import-config <file> convert an nzb-monkey-go configuration file
  --config <file>        use this configuration file
  -c, --category <name>  the category for the target in this run (instead of [categories])
  --sources <list>       search only these sources, in this order, for this run (for
                         example --sources directsearch.block to try a further server)
  --dry-run              search, but do not save or send the NZB
  --plain                no live board: messages line by line only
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
		sources, category                              string
		groups                                         multi
		debug, register, unregister, version           bool
		install, uninstall, dryRun, plain              bool
	)
	fs.StringVar(&sources, "sources", "", "")
	fs.StringVar(&category, "c", "", "")
	fs.StringVar(&category, "category", "", "")
	fs.BoolVar(&dryRun, "dry-run", false, "")
	fs.BoolVar(&plain, "plain", false, "")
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
	fs.BoolVar(&install, "install", false, "")
	fs.BoolVar(&uninstall, "uninstall", false, "")
	var linkFile string
	fs.StringVar(&linkFile, "file", "", "")
	var openConfig, openLogs, paths, indexView, doUpdate bool
	fs.BoolVar(&doUpdate, "update", false, "")
	var indexPort int
	fs.BoolVar(&indexView, "index", false, "")
	fs.IntVar(&indexPort, "index-port", 0, "")
	fs.BoolVar(&openConfig, "open-config", false, "")
	fs.BoolVar(&openLogs, "open-logs", false, "")
	fs.BoolVar(&paths, "paths", false, "")
	if err := fs.Parse(args); err != nil {
		u.Error("%v", err)
		u.Info(usage, env.Version)
		return 2
	}
	if cfgPath == "" {
		cfgPath = filepath.Join(env.Dirs.Config, "nzblnk-turbo.conf")
	}
	// a file of links: each searched in turn
	if lf, err := linkFileArg(linkFile, fs.Args()); err != nil {
		u.Error("%v", err)
		return 2
	} else if lf != "" {
		return runFile(ctx, env, args, lf)
	}
	// started without anything (a double click): set up where it is (Windows, like
	// nzb-monkey-go), else offer to install
	if fs.NArg() == 0 && header == "" && importPath == "" && !version && !register && !unregister &&
		!install && !uninstall && !openConfig && !openLogs && !paths && !indexView && !doUpdate && env.Wait {
		switch {
		case env.Portable:
			install = true
		case !env.installed():
			install = u.Confirm("nzblnk-turbo is not installed yet. Install it for this user and make it the "+
				"handler of nzblnk links?", 0, true)
			if !install {
				u.Info(usage, env.Version)
				return env.done(0, 5)
			}
		}
	}
	update.Cleanup(env.Exe)
	// the menu entry "nzblnk-turbo index" of up to 1.15 is now "nzblnk-turbo open GUI"
	if renamed, err := env.sys().RenameEntries(); renamed {
		u.Info("Menu: \"nzblnk-turbo index\" is now \"nzblnk-turbo open GUI\"")
	} else if err != nil {
		u.Warn("Renaming the menu entry nzblnk-turbo index: %v", err)
	}
	// the old default window (72/72) becomes the new one, once (1.11.1)
	if changed, err := config.UpgradeWindow(cfgPath); changed {
		u.Info("Search window: the old default of 72 hours before and after the date of a link is now 30 before and 12 after (%s)", cfgPath)
	} else if err != nil {
		u.Warn("Updating the search window in %s: %v", cfgPath, err)
	}
	switch {
	case doUpdate:
		return env.done(env.selfUpdate(ctx), 15)
	case openConfig:
		return env.openConfig(cfgPath)
	case openLogs:
		if err := os.MkdirAll(env.Dirs.Logs, 0o700); err != nil {
			u.Error("%v", err)
			return 1
		}
		if err := env.sys().Open(env.Dirs.Logs, false); err != nil {
			u.Error("Opening %s: %v", env.Dirs.Logs, err)
			return 1
		}
		u.Info("Opened %s", env.Dirs.Logs)
		return 0
	case paths:
		env.showPaths(cfgPath)
		return 0
	case indexView:
		if code, ok := env.toIndexer(ctx, cfgPath, indexPort, debug); ok {
			return code
		}
		return env.indexView(ctx, cfgPath, indexPort, debug)
	case install:
		return env.done(env.install(cfgPath, debug), 30)
	case uninstall:
		return env.done(env.uninstall(), 15)
	case version:
		u.Info("nzblnk-turbo %s", env.Version)
		return 0
	case register:
		var extra []string
		if debug {
			extra = append(extra, "--debug") // every run from a link writes a debug log
		}
		msg, err := env.sys().Register(env.Dirs, env.Exe, extra...)
		if err != nil {
			u.Error("Registering failed: %v", err)
			return 1
		}
		u.Success("nzblnk links now open nzblnk-turbo: %s", msg)
		u.Info("Undo with --unregister")
		return 0
	case unregister:
		if !env.releaseHandler() {
			return 1
		}
		return 0
	}
	if importPath != "" {
		return importConfig(env, importPath, cfgPath)
	}
	if _, err := os.Stat(cfgPath); errors.Is(err, os.ErrNotExist) {
		return firstRun(env, cfgPath)
	}
	cfg, err := config.Load(cfgPath)
	if err == nil && sources != "" {
		err = cfg.SetSources(sources)
	}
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

	// the version first: a report then says which one ran (the macOS app passes no
	// options, so --version is not at hand there)
	u.Info("nzblnk-turbo %s", env.Version)

	// the debug log: never with secrets, nor a title that says more than the header
	// (header, groups and date are all a report needs)
	var mask logging.Masker
	mask.Add(cfg.Secrets()...)
	mask.Add(l.Password)
	if l.PrivateTitle() {
		mask.Add(l.Title, targets.FileName(l.Title, 200))
	}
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
	log.Info("start", "version", env.Version, "os", runtime.GOOS, "arch", runtime.GOARCH, "go", runtime.Version(),
		"config", cfgPath, "target", cfg.General.Target, "sources", cfg.Sources, "check", cfg.Check)
	for _, d := range cfg.Servers() {
		if !slices.Contains(cfg.Sources, d.Source) {
			continue
		}
		log.Info("server", "source", d.Source, "server", net.JoinHostPort(d.Host, strconv.Itoa(d.Port)), "ssl", d.SSL,
			"connections", d.Connections, "hours", d.Hours, "forward_hours", d.ForwardHours,
			"date_cache", d.DateCache, "header_index", d.HeaderIndex)
	}
	log.Info("rerun", "command", Rerun(l))
	for _, w := range cfg.Warnings {
		u.Warn("Configuration: %s", w)
	}

	// the live board: on top the sources and the direct search, below the messages
	var live *viz.Live
	if env.Board != nil && !plain {
		live = viz.NewLive(env.UI, env.Board, env.BoardColor, env.Version)
		live.Board.Title = l.Header
		defer live.Close()
		if lu, ok := u.(*logUI); ok {
			lu.Console = live
		} else {
			u = live
		}
	}
	closeBoard := func() {
		if live != nil {
			live.Close()
		}
	}
	a := &App{Target: buildTarget(cfg), UI: u, Log: log, Version: env.Version, DryRun: dryRun,
		DateTimeout: time.Duration(cfg.General.DateSeconds) * time.Second, WidenTimeout: 10 * time.Second,
		Limits: Limits{MaxMissingFiles: cfg.Check.MaxMissingFiles, MaxMissingSegmentsPercent: cfg.Check.MaxMissingSegmentsPercent, EnoughMissingPercent: enoughMissing(cfg.Check)},
		Merge:  cfg.Check.Merge}
	if live != nil {
		a.Board = live
	}
	type server struct {
		d config.DirectSearch
		p *pool.Pool
	}
	var servers []server
	// a running index (--index) gives way while this search uses its servers
	var hosts []string
	for _, s := range cfg.Sources {
		if d, ok := cfg.Server(s); ok && config.IsServer(s) {
			hosts = append(hosts, d.Host)
		}
	}
	searching := share.Search(env.Dirs.Cache, hosts...)
	defer searching()
	// SABnzbd or NZBGet on the same provider: paused while the direct search reads, or
	// left the connections it uses
	var gate *downloaderGate
	if d := downloaderFor(cfg); d != nil {
		gate = newDownloaderGate(d, cfg.General.PauseDownloader, log)
	}
	// the local index (tiles): looked up before the search, filled by the direct search
	tileStore := tiles.NewStore(filepath.Join(env.Dirs.Cache, "tiles"))
	convertHeaderIndex(env.Dirs.Cache, tileStore, log)
	a.Seen = tileStore
	a.Stats = stats.Log{Dir: filepath.Join(env.Dirs.Cache, "stats"), Found: cfg.General.FoundLog}
	for _, s := range cfg.Sources {
		switch {
		case s == "nzbindex":
			a.Engines = append(a.Engines, engines.NZBIndex())
		case s == "binsearch":
			a.Engines = append(a.Engines, engines.Binsearch())
		case s == "nzbking":
			a.Engines = append(a.Engines, engines.NewNZBKing(cfg.NZBKing.Username, cfg.NZBKing.Password))
		case s == "easynews":
			e := cfg.Easynews
			a.Engines = append(a.Engines, engines.NewEasynews(e.Username, e.Password, e.SubjectOnly, e.Oldest))
		case config.IsServer(s):
			d, _ := cfg.Server(s)
			// a pool of its own: each server has its own connection limit; the servers
			// are searched one after the other, never at the same time; the few
			// connections an index keeps reading with are not counted
			conns := d.Connections
			if n := share.Wait(ctx, env.Dirs.Cache, d.Host, 2, 3*time.Second); n > 0 {
				conns = max(1, conns-n)
				log.Info("an index reads from this server too", "source", d.Source, "its connections", n, "ours", conns)
			}
			if n := gate.Busy(ctx, d.Host); n > 0 {
				conns = max(1, conns-n)
				log.Info("the downloader loads from this provider (pause_downloader = false)", "source", d.Source,
					"its connections", n, "ours", conns)
			}
			p := pool.New(pool.Config{MaxConns: conns, AbortGrace: 3 * time.Second, NNTP: nntp.Config{Addr: net.JoinHostPort(d.Host, strconv.Itoa(d.Port)),
				TLS: d.SSL, User: d.Username, Pass: d.Password, Compress: true, DialTimeout: 20 * time.Second}})
			defer p.Close()
			servers = append(servers, server{d, p})
			de := &engines.Direct{Label: strings.TrimPrefix(s, config.ServerPrefix), Pool: p, Workers: conns,
				Hours: d.Hours, Forward: d.ForwardHours, NoDate: 72, EnoughMissing: enoughMissing(cfg.Check), ParallelGroups: d.ParallelGroups}
			if s == "directsearch" {
				de.Label = ""
			}
			host := d.Host
			de.Turn = func(ctx context.Context, progress func(string)) (func(), error) {
				release, err := share.Turn(ctx, env.Dirs.Cache, host, func(ahead int) {
					log.Info("waiting for the direct search of another window", "host", host, "ahead", ahead)
					msg := "Waiting: another nzblnk-turbo window searches this server (%d ahead); this one follows"
					if progress != nil {
						progress(fmt.Sprintf(msg, ahead))
					} else {
						u.Info(msg, ahead)
					}
				})
				if err != nil {
					return nil, err
				}
				note := progress
				if note == nil {
					note = func(m string) { u.Info("%s", m) }
				}
				leave := gate.Enter(ctx, host, p.Freeing, note)
				return func() { leave(); release() }, nil
			}
			// caches per host: two accounts on one server share them
			cache := filepath.Join(env.Dirs.Cache)
			if d.DateCache {
				dc := index.OpenDates(filepath.Join(cache, "dates"), d.Host, d.DatesAs) // (with the points of hosts that count alike)
				dc.Err = func(err error) { log.Warn("date cache", "err", err) }
				de.Dates = dc
				if d.HeaderIndex {
					// the names a scan reads go to the tiles, dated by the date points
					de.Index = &tiles.SearchIndex{Store: tileStore, Dates: dc}
				}
			}
			a.Engines = append(a.Engines, de)
		}
	}
	a.Category = chooseCategory(ctx, u, cfg, a.Target, l, category)
	t0 := time.Now()
	res, err := a.Run(ctx, l)
	searching()
	for _, sv := range servers {
		s, d := sv.p.Stats(), sv.d
		if s.Settling > 0 {
			log.Info("connections refused right after own cut connections (server still counted them)", "source", d.Source, "refused", s.Settling)
		}
		if s.Refused > 0 {
			log.Info("connections refused", "source", d.Source, "refused", s.Refused, "allowed", s.Lowest, "configured", d.Connections)
			u.Warn("The server of [%s] allowed only %d of the %d configured connections (%d refused). Another program "+
				"may use some; if not, your plan allows fewer: set connections = %d in [%s] of %s",
				d.Source, s.Lowest, d.Connections, s.Refused, s.Lowest, d.Source, cfgPath)
		}
	}
	log.Info("end", "took", time.Since(t0).Round(time.Millisecond), "err", err)
	if err != nil && ctx.Err() != nil {
		u.Warn("Cancelled")
		return env.done(1, 0)
	}
	if err != nil {
		u.Error("%v", err)
		if logPath != "" {
			u.Info("To report this, send the debug log (it holds no passwords): %s", logPath)
		} else {
			u.Info("To report this, run again with --debug (or set debug = true in %s) and send the log", cfgPath)
		}
		closeBoard()
		return env.done(1, cfg.General.ErrorWait)
	}
	u.Success("Done in %.1f s: %s from %s -> %s", time.Since(t0).Seconds(), l.Title, res.Engine, res.Location)
	closeBoard()
	return env.done(0, cfg.General.SuccessWait)
}

func buildTarget(cfg config.Config) targets.Target {
	if g := cfg.NZBGet; cfg.General.Target == "nzbget" {
		return targets.NZBGet{Host: g.Host, Port: g.Port, SSL: g.SSL, SkipCheck: g.SkipCheck, User: g.Username,
			Pass: g.Password, BasePath: g.BasePath, Category: g.Category, AddPaused: g.AddPaused, Priority: g.Priority}
	}
	if cfg.General.Target == "sabnzbd" {
		s := cfg.SABnzbd
		return targets.SABnzbd{Host: s.Host, Port: s.Port, SSL: s.SSL, SkipCheck: s.SkipCheck, APIKey: s.APIKey,
			BasicUser: s.BasicAuthUser, BasicPass: s.BasicAuthPass, BasePath: s.BasePath, Category: s.Category, AddPaused: s.AddPaused}
	}
	return targets.Folder{Path: cfg.Folder.Path, CategoryFolder: cfg.Folder.CategoryFolder, PasswordInName: cfg.Folder.PasswordInName}
}

// downloaderFor: the downloader to share the news server with: the target, or, with the
// folder target (a folder the downloader watches), a SABnzbd with an API key or an NZBGet
// with a user set up anyway. nil: none.
func downloaderFor(cfg config.Config) targets.Downloader {
	switch {
	case cfg.General.Target == "sabnzbd", cfg.General.Target == "folder" && cfg.SABnzbd.APIKey != "":
		cfg.General.Target = "sabnzbd"
	case cfg.General.Target == "nzbget", cfg.General.Target == "folder" && cfg.NZBGet.Username != "":
		cfg.General.Target = "nzbget"
	default:
		return nil
	}
	d, _ := buildTarget(cfg).(targets.Downloader)
	return d
}

// enterWaiter: a console that reads the keys itself (ui.Terminal), so waiting for Enter must
// go through it.
type enterWaiter interface{ WaitEnter(time.Duration) bool }

// WaitEnter of the logging console: that of the console it wraps.
func (l *logUI) WaitEnter(d time.Duration) bool {
	if w, ok := l.Console.(enterWaiter); ok {
		return w.WaitEnter(d)
	}
	time.Sleep(d)
	return false
}

// done keeps a terminal window open for a moment, so the result can be read; Enter or
// Ctrl+C closes it at once (Ctrl+C is caught for the search, so a plain sleep ignored it).
func (env Env) done(code, seconds int) int {
	if !env.Wait || seconds <= 0 {
		return code
	}
	if env.Sleep != nil { // tests
		env.Sleep(time.Duration(seconds) * time.Second)
		return code
	}
	env.UI.Info("Enter or Ctrl+C closes this window (else it closes in %d s)", seconds)
	enter := make(chan struct{})
	go func() {
		if w, ok := env.UI.(enterWaiter); ok {
			if !w.WaitEnter(time.Duration(seconds) * time.Second) {
				return
			}
		} else {
			bufio.NewReader(os.Stdin).ReadString('\n')
		}
		close(enter)
	}()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	defer signal.Stop(sig)
	select {
	case <-enter:
	case <-sig:
	case <-time.After(time.Duration(seconds) * time.Second):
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
	code := env.setUp(path)
	if code == 0 {
		env.UI.Info("Then open the link again.")
	}
	return env.done(code, 10)
}

// setUp writes the configuration: imported from nzb-monkey-go if there is one, else the
// defaults.
func (env Env) setUp(path string) int {
	for _, e := range env.Earlier {
		b, err := os.ReadFile(e)
		if err != nil || samePath(e, path) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			env.UI.Error("Writing the configuration: %v", err)
			return 1
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			env.UI.Error("Writing the configuration: %v", err)
			return 1
		}
		env.UI.Success("Configuration taken over from %s: %s", e, path)
		return 0
	}
	for _, old := range env.OldConfigs {
		if _, err := os.Stat(old); err == nil {
			env.UI.Info("Taking over the settings of nzb-monkey-go (%s)", old)
			if code := importConfig(env, old, path); code != 0 {
				return code
			}
			env.UI.Info("Please check %s (the server connections above all).", path)
			return 0
		}
	}
	if err := config.Default().Write(path); err != nil {
		env.UI.Error("Writing the configuration: %v", err)
		return 1
	}
	env.UI.Success("A configuration was written to %s", path)
	env.UI.Info("Enter your Usenet server (and SABnzbd, if you use it) there.")
	return 0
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

// Note: highlighted if the console can, else an info line.
func (l *logUI) Note(f string, a ...any) {
	l.put("ui note", f, a)
	if n, ok := l.Console.(interface{ Note(string, ...any) }); ok {
		n.Note(f, a...)
		return
	}
	l.Console.Info(f, a...)
}
func (l *logUI) Progress(m string) { l.log.Info("ui progress", "msg", m); l.Console.Progress(m) }
func (l *logUI) AskDate(t time.Duration) (time.Time, bool, bool) {
	d, exact, ok := l.Console.AskDate(t)
	l.log.Info("ui date asked", "date", d, "exact", exact, "ok", ok)
	return d, exact, ok
}
func (l *logUI) Confirm(q string, t time.Duration, onTimeout bool) bool {
	yes := l.Console.Confirm(q, t, onTimeout)
	l.log.Info("ui confirm", "question", q, "yes", yes)
	return yes
}

// Rerun is the command line that repeats the search of l, without its password and
// title (they only name the result): a debug log carries it, so a report can be tested
// again.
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
	for i, a := range args[1:] {
		if a == "" || strings.ContainsAny(a, " \t\n'\"\\$`!*?[]{}()<>|&;#~") {
			args[i+1] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
	}
	return strings.Join(args, " ")
}

// installed: the program runs from its install place, or is there already.
func (env Env) installed() bool {
	if env.InstallPath == "" {
		return true // macOS: the app is installed by moving it to Applications
	}
	_, err := os.Stat(env.InstallPath)
	return err == nil || samePath(env.Exe, env.InstallPath)
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if ra, err := filepath.EvalSymlinks(a); err == nil {
		a = ra
	}
	if rb, err := filepath.EvalSymlinks(b); err == nil {
		b = rb
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// install copies the program to its place, registers it and sets up the configuration.
func (env Env) install(cfgPath string, debug bool) int {
	u := env.UI
	exe := env.Exe
	if env.Portable {
		if msg := portableProblem(filepath.Dir(exe)); msg != "" {
			u.Error("%s", msg)
			return 1
		}
	}
	if env.InstallPath != "" && !samePath(exe, env.InstallPath) {
		if err := copyExe(exe, env.InstallPath); err != nil {
			u.Error("Installing: %v", err)
			return 1
		}
		exe = env.InstallPath
		u.Success("Installed: %s", exe)
	}
	var extra []string
	if debug {
		extra = append(extra, "--debug")
	}
	msg, err := env.sys().Register(env.Dirs, exe, extra...)
	var other *platform.OtherHandler
	if errors.As(err, &other) { // another app holds nzblnk links: ask before taking them
		u.Warn("nzblnk links open %s now.", other.App)
		if !u.Confirm(fmt.Sprintf("Open nzblnk links with nzblnk-turbo instead? (%s stays installed)", filepath.Base(other.App)), 0, false) {
			u.Info("Kept: nzblnk links still open %s. Run the install again to change that.", other.App)
			return 1
		}
		if msg, err = env.sys().TakeOver(env.Dirs, exe); err == nil {
			msg += other.Note
		}
	}
	if err != nil {
		u.Error("Registering failed: %v", err)
		return 1
	}
	u.Success("nzblnk links now open nzblnk-turbo: %s", msg)
	os.MkdirAll(env.Dirs.Logs, 0o700) // the Start menu links to it
	if msg, err := env.sys().AddEntries(env.Dirs, exe, env.Version); err != nil {
		u.Warn("Start menu and installed apps: %v", err)
	} else if msg != "" {
		u.Success("%s", msg)
	}
	if env.OldCopy != "" && !samePath(env.OldCopy, exe) {
		if err := os.Remove(env.OldCopy); err == nil {
			os.Remove(filepath.Dir(env.OldCopy)) // only if empty
			u.Info("Removed the copy an earlier version installed: %s", env.OldCopy)
		} else if !errors.Is(err, os.ErrNotExist) {
			u.Warn("Could not remove the copy an earlier version installed, %s: %v (delete it by hand)", env.OldCopy, err)
		}
	}
	if _, err := os.Stat(cfgPath); errors.Is(err, os.ErrNotExist) {
		if code := env.setUp(cfgPath); code != 0 {
			return code
		}
	} else {
		u.Info("Configuration: %s (kept)", cfgPath)
	}
	if env.Portable {
		u.Info("All files of nzblnk-turbo stay in %s. Moved the folder? Start nzblnk-turbo.exe there once more.",
			filepath.Dir(exe))
		u.Info(`Undo: "nzblnk-turbo uninstall" in the Start menu, or nzblnk-turbo under Installed apps`)
		return 0
	}
	u.Info("Undo with: %s --uninstall", exe)
	return 0
}

// zipTemp: the folders Explorer ("Temp1_x.zip") and 7-Zip ("7zO1A2B") run a program from
// when it is opened straight from a zip file.
var zipTemp = regexp.MustCompile(`(?i)^(temp\d+_.+\.zip|7zo[0-9a-f]+)$`)

// fromZip: dir is such a temporary folder, or (on Windows) lies in the temporary folder.
func fromZip(dir string) bool {
	for _, part := range strings.FieldsFunc(dir, func(r rune) bool { return r == '\\' || r == '/' }) {
		if zipTemp.MatchString(part) {
			return true
		}
	}
	t := os.TempDir()
	return runtime.GOOS == "windows" && t != "" && strings.HasPrefix(strings.ToLower(filepath.Clean(dir))+`\`,
		strings.ToLower(filepath.Clean(t))+`\`)
}

// chooseCategory: --category, else the first pattern of [categories] that matches the
// title of the link (or its header), else none (the target's own category applies). With
// choose_category the categories of the target are offered, that one preselected.
func chooseCategory(ctx context.Context, u UI, cfg config.Config, t targets.Target, l link.Link, given string) string {
	if given != "" {
		u.Info("Category: %s (--category)", given)
		return given
	}
	title := l.Title
	if title == "" {
		title = l.Header
	}
	auto := cfg.CategoryFor(title)
	if cfg.General.ChooseCategory {
		if name, ok := askCategory(ctx, u, cfg, t, auto.Name); ok {
			return name
		}
	}
	if auto.Name != "" {
		u.Info("Category: %s (the title matches %q)", auto.Name, auto.Pattern)
	}
	return auto.Name
}

// askCategory offers the categories of the target; ok false when there is nothing to offer
// (the automatic choice applies then).
func askCategory(ctx context.Context, u UI, cfg config.Config, t targets.Target, auto string) (string, bool) {
	lister, ok := t.(targets.Lister)
	if !ok {
		return "", false
	}
	lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	list, err := lister.Categories(lctx)
	if err != nil {
		u.Warn("Categories of %s: %v", t.Name(), err)
		return "", false
	}
	if _, isFolder := t.(targets.Folder); isFolder { // also those of [categories] not made yet
		for _, c := range cfg.Categories {
			if !containsFold(list, c.Name) {
				list = append(list, c.Name)
			}
		}
	}
	if len(list) == 0 {
		u.Warn("%s has no categories to choose from", t.Name())
		return "", false
	}
	preset := -1
	for i, c := range list {
		if strings.EqualFold(c, auto) {
			preset = i
		}
	}
	none := "none"
	switch own := targetCategory(cfg); {
	case own != "":
		none = fmt.Sprintf("none (%s takes %s)", t.Name(), own)
	case cfg.General.Target == "folder":
		none = "none (straight into the folder)"
	}
	i := u.Choose("Category?", list, none, preset, time.Duration(cfg.General.ChooseSeconds)*time.Second)
	if i < 0 {
		u.Info("Category: none (chosen)")
		return "", true
	}
	u.Info("Category: %s (chosen)", list[i])
	return list[i], true
}

// targetCategory is the category of [sabnzbd] or [nzbget].
func targetCategory(cfg config.Config) string {
	switch cfg.General.Target {
	case "sabnzbd":
		return cfg.SABnzbd.Category
	case "nzbget":
		return cfg.NZBGet.Category
	}
	return ""
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

// openConfig opens the configuration in an editor, after writing it if there is none.
func (env Env) openConfig(cfgPath string) int {
	u := env.UI
	if _, err := os.Stat(cfgPath); errors.Is(err, os.ErrNotExist) {
		if code := env.setUp(cfgPath); code != 0 {
			return code
		}
	}
	if err := env.sys().Open(cfgPath, true); err != nil {
		u.Error("Opening %s: %v", cfgPath, err)
		return 1
	}
	u.Info("Opened %s", cfgPath)
	return 0
}

// showPaths lists where everything is (--paths).
func (env Env) showPaths(cfgPath string) {
	u := env.UI
	state := ""
	if _, err := os.Stat(cfgPath); errors.Is(err, os.ErrNotExist) {
		state = " (not written yet)"
	}
	u.Info("Program:       %s", env.Exe)
	u.Info("Configuration: %s%s", cfgPath, state)
	u.Info("Caches:        %s", env.Dirs.Cache)
	u.Info("Logs:          %s", env.Dirs.Logs)
	h := env.sys().Handler()
	if h == "" {
		h = "nothing (--install makes it nzblnk-turbo)"
	}
	u.Info("nzblnk links:  %s", h)
}

// portableProblem: why the folder dir cannot hold the program's files ("" = it can).
func portableProblem(dir string) string {
	if fromZip(dir) {
		return "nzblnk-turbo runs from a temporary folder (" + dir + "), probably straight from the zip file. " +
			"Unzip it first (\"Extract all\") into a folder of your own, for example Documents\\nzblnk-turbo, " +
			"and start nzblnk-turbo.exe there."
	}
	f, err := os.CreateTemp(dir, ".nzblnk-turbo-write-test-*")
	if err != nil {
		return fmt.Sprintf("nzblnk-turbo keeps its configuration, caches and logs in its own folder, but %s "+
			"cannot be written to (%v). Move the folder to a place of your own, for example "+
			"Documents\\nzblnk-turbo, and start nzblnk-turbo.exe there.", dir, err)
	}
	f.Close()
	os.Remove(f.Name())
	return ""
}

// releaseHandler makes nzblnk-turbo stop handling nzblnk links (--unregister and
// --uninstall): the earlier handler comes back; without one, this program's own entries
// are removed, but only when links open this program now (another program's
// registration is left alone).
func (env Env) releaseHandler() bool {
	u := env.UI
	s := env.sys()
	prev, err := s.Unregister(env.Dirs)
	switch {
	case errors.Is(err, platform.ErrNoPrevious):
		if !s.Ours(env.Exe) {
			u.Info("nzblnk links are not handled by nzblnk-turbo: nothing to undo")
			return true
		}
		if err := s.Remove(env.Dirs); err != nil {
			u.Error("Removing the nzblnk handler: %v", err)
			return false
		}
		u.Success("nzblnk links are no longer handled by nzblnk-turbo")
	case err != nil:
		u.Error("Restoring the earlier handler: %v", err)
		return false
	case prev == "":
		u.Success("nzblnk links are no longer handled by nzblnk-turbo")
	default:
		u.Success("nzblnk links open %s again", prev)
		if strings.Contains(prev, "nzblnk-turbo") && prev != env.Exe { // macOS: another copy took over
			u.Warn("That is another copy of nzblnk-turbo. Delete it if you no longer need it (also from the Trash, " +
				"and eject a mounted nzblnk-turbo disk image), or links keep opening it")
		}
	}
	return true
}

// uninstall restores the earlier handler (or removes this one) and deletes the installed
// program; configuration, caches and logs stay.
func (env Env) uninstall() int {
	u := env.UI
	if !env.releaseHandler() {
		return 1
	}
	if err := env.sys().RemoveEntries(); err != nil {
		u.Warn("Start menu and installed apps: %v", err)
	}
	if env.InstallPath != "" {
		if err := os.Remove(env.InstallPath); err == nil {
			u.Info("Removed %s", env.InstallPath)
		} else if !errors.Is(err, os.ErrNotExist) {
			u.Warn("Could not remove %s: %v (delete it by hand)", env.InstallPath, err)
		}
	}
	if env.Portable {
		u.Info("Kept: the folder %s with the program, its configuration, caches and logs. Delete it if you "+
			"no longer need it.", filepath.Dir(env.Exe))
		return 0
	}
	u.Info("Kept: configuration in %s, caches and logs in %s", env.Dirs.Config, env.Dirs.Cache)
	return 0
}

// copyExe copies the running program to dst (via a temporary file, so a crash leaves no
// half program behind).
func copyExe(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".nzblnk-turbo-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dst)
}

// indexView serves the index page on 127.0.0.1 until ctx ends or the page's stop button;
// an old header index is converted first (once).
func (env Env) indexView(ctx context.Context, cfgPath string, port int, debug bool) int {
	u := env.UI
	ctx, quit := context.WithCancel(ctx)
	defer quit()
	urlFile := filepath.Join(env.Dirs.Cache, "index-url")
	if url := tiles.Running(urlFile); url != "" {
		u.Info("The index runs already, at %s: opening it in the browser", url)
		if err := env.sys().Open(url, false); err != nil {
			u.Warn("Opening the browser: %v", err)
			return 1
		}
		return 0
	}
	defer os.Remove(urlFile)
	// its own window name: beside the browser, this window is found in the task bar
	if t, ok := u.(interface{ Title(string) }); ok {
		t.Title("nzblnk GUI")
	}
	st := tiles.NewStore(filepath.Join(env.Dirs.Cache, "tiles"))
	if rep, ok := convertHeaderIndex(env.Dirs.Cache, st, logging.Discard()); ok {
		u.Info("Converted the old header index: %d names of %d groups (%d left out: no date known near them)",
			rep.Names, rep.Groups, rep.Undated)
	}
	// reading from the news servers: every server section with index on (each the same
	// keys); the first of them also maps the months and lists the groups
	var cr *tiles.Crawler
	var idx []config.DirectSearch
	cfg, cfgErr := config.Load(cfgPath)
	if cfgErr == nil {
		for _, s := range cfg.Servers() {
			if s.Index && s.Host != "" {
				idx = append(idx, s)
			}
		}
	}
	if len(idx) > 0 {
		d := idx[0]
		datesDir := filepath.Join(env.Dirs.Cache, "dates")
		datesAs := map[string]string{} // host -> the host whose date points it uses
		for _, s := range cfg.Servers() {
			if s.DatesAs != "" && s.Host != "" {
				datesAs[s.Host] = s.DatesAs
				index.AddSame(datesDir, s.Host, s.DatesAs, "configuration (dates_as)")
			}
		}
		cr = tiles.NewCrawler(st, nntp.Config{Addr: net.JoinHostPort(d.Host, strconv.Itoa(d.Port)), TLS: d.SSL,
			User: d.Username, Pass: d.Password, Compress: d.IndexCompress, DialTimeout: 20 * time.Second}, d.Host, d.Connections,
			func(server string) search.DateCache {
				return index.OpenDates(datesDir, server, datesAs[server])
			})
		cr.Share = env.Dirs.Cache
		cr.Chunk, cr.Budget, cr.From, cr.Until = d.IndexChunk, int64(d.IndexBudgetMB)<<20, d.IndexFrom, d.IndexUntil
		cr.Renew = time.Duration(d.IndexRenewMinutes) * time.Minute
		if d.Source != "directsearch" || indexLimits(d) != "" {
			u.Info("The index reads from %s (%d connections%s)", d.Source, d.Connections, indexLimits(d))
		}
		// the servers whose date points are of use here: those configured, and the ones with
		// the same numbering (dates_as, same-numbering.txt)
		mine := []string{}
		for _, s := range cfg.Servers() {
			if s.Host != "" {
				mine = append(mine, index.Folder(s.Host))
			}
			if s.DatesAs != "" {
				mine = append(mine, index.Folder(s.DatesAs))
			}
		}
		cr.MyServers = func() map[string]bool {
			out, same := map[string]bool{}, index.Same(datesDir)
			for _, f := range mine {
				out[f] = true
				for _, t := range same[f] {
					out[t] = true
				}
			}
			return out
		}
		// the index's own log (debug = true or --debug), no secrets in it
		if debug || cfg.General.Debug {
			var mask logging.Masker
			mask.Add(cfg.Secrets()...)
			if lg, path, closeLog, err := logging.IndexFile(env.Dirs.Logs, &mask); err != nil {
				u.Warn("No log of the index: %v", err)
			} else {
				defer closeLog()
				cr.Log = lg
				u.Info("Log of the index: %s", path)
				lg.Info("index start", "version", env.Version, "os", runtime.GOOS, "server", d.Host, "connections", d.Connections, "chunk", d.IndexChunk, "compress", d.IndexCompress)
			}
		}
		// the other servers with index on read as well (reads only; maps where asked)
		for _, s := range idx[1:] {
			cr.More = append(cr.More, &tiles.Backend{NNTP: nntp.Config{Addr: net.JoinHostPort(s.Host, strconv.Itoa(s.Port)), TLS: s.SSL,
				User: s.Username, Pass: s.Password, Compress: s.IndexCompress, DialTimeout: 20 * time.Second}, Host: s.Host,
				MaxConns: s.Connections, Budget: int64(s.IndexBudgetMB) << 20, From: s.IndexFrom, Until: s.IndexUntil, Chunk: s.IndexChunk,
				Renew: time.Duration(s.IndexRenewMinutes) * time.Minute})
			u.Info("The index reads from %s too (%d connections%s)", s.Source, s.Connections, indexLimits(s))
		}
		// a downloader on the same provider is never paused for hours of reading: the
		// reads on each server take only the connections it leaves there
		if dl := downloaderFor(cfg); dl != nil {
			gate := newDownloaderGate(dl, false, logging.Discard())
			cr.Others = cachedOthers(ctx, gate, d.Host, 15*time.Second)
			for _, b := range cr.More {
				b.Others = cachedOthers(ctx, gate, b.Host, 15*time.Second)
			}
		}
		// what another program brings (nzblnk-indexer)
		if env.IndexExtras != nil {
			env.IndexExtras(ctx, cfg, env, st, cr, u)
		}
		// hosts that count alike share their date points: the article ranges of servers the
		// index reads from both are compared once (before the jobs take the connections),
		// and the points of all servers every 10 minutes (points can come from elsewhere too)
		ilog := cr.Log
		if ilog == nil {
			ilog = slog.New(slog.DiscardHandler)
		}
		sameNumbering(ctx, u, ilog, cr, st, datesDir)
		go func() {
			for {
				for _, p := range index.DetectSame(datesDir) {
					u.Info("Date points: %s and %s count alike (from their points): each uses the other's", p[0], p[1])
					ilog.Info("same numbering", "a", p[0], "b", p[1], "from", "points")
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(10 * time.Minute):
				}
			}
		}()
		// the queue of the last run (waiting, paused, running) is taken up again
		cr.QueueFile = filepath.Join(env.Dirs.Cache, "index-queue.json")
		if n := cr.LoadQueue(); n > 0 {
			u.Info("%d jobs of the last run are in the queue again", n)
		}
		ran := make(chan struct{})
		go func() { cr.Run(ctx); close(ran) }()
		// at the end the jobs stop and the connections say goodbye (QUIT) before the
		// program ends: a server then frees them at once, for the next start
		defer func() {
			quit()
			select {
			case <-ran:
			case <-time.After(7 * time.Second):
			}
		}()
	} else {
		u.Warn("No news server reads for the index (index = true in a server section): the index can only be looked at, not filled")
	}
	err := tiles.Serve(ctx, port, tiles.HandlerWith(st, env.Dirs.Cache, cr, quit, env.pageExtras(cfgPath)), func(url string) {
		u.Info("The index is at %s (closing this window or Ctrl+C ends it)", url)
		os.MkdirAll(env.Dirs.Cache, 0o755)
		os.WriteFile(urlFile, []byte(url+"\n"), 0o644)
		if err := env.sys().Open(url, false); err != nil {
			u.Warn("Opening the browser: %v", err)
		}
	})
	if err != nil {
		u.Error("%v", err)
		return 1
	}
	return 0
}

// indexLimits: what a server's index keys limit, for the window (", ..." or "").
func indexLimits(s config.DirectSearch) string {
	var b strings.Builder
	if s.IndexBudgetMB > 0 {
		fmt.Fprintf(&b, ", at most %d MB", s.IndexBudgetMB)
	}
	switch {
	case s.IndexFrom != "" && s.IndexUntil != "":
		fmt.Fprintf(&b, ", the months %s to %s", s.IndexFrom, s.IndexUntil)
	case s.IndexFrom != "":
		fmt.Fprintf(&b, ", the months from %s on", s.IndexFrom)
	case s.IndexUntil != "":
		fmt.Fprintf(&b, ", the months up to %s", s.IndexUntil)
	}
	if s.IndexChunk > 0 {
		fmt.Fprintf(&b, ", requests of %d articles", s.IndexChunk)
	}
	if !s.IndexCompress {
		b.WriteString(", headers uncompressed")
	}
	if s.IndexRenewMinutes > 0 {
		fmt.Fprintf(&b, ", new connections every ~%d min", s.IndexRenewMinutes)
	}
	return b.String()
}

// selfUpdate replaces the program with the newest release, if it is newer.
func (env Env) selfUpdate(ctx context.Context) int {
	u := env.UI
	c := &http.Client{Timeout: 2 * time.Minute}
	r, err := update.Latest(ctx, c)
	if err != nil {
		u.Error("Looking for a new version: %v", err)
		return 1
	}
	if !update.Newer(r.Tag, env.Version) {
		u.Success("nzblnk-turbo %s is up to date (the newest release is %s)", env.Version, r.Tag)
		return 0
	}
	page := func(why string) int {
		u.Info("nzblnk-turbo %s is out (this is %s)%s: opening its page to download the app", r.Tag, env.Version, why)
		if err := env.sys().Open(r.URL, false); err != nil {
			u.Warn("Opening %s: %v", r.URL, err)
		}
		return 0
	}
	if runtime.GOOS == "darwin" {
		app := update.BundleOf(env.Exe)
		if app == "" {
			return page("")
		}
		if !u.Confirm(fmt.Sprintf("nzblnk-turbo %s is out (this is %s). Download it and replace %s?", r.Tag, env.Version, app), 0, true) {
			return 0
		}
		u.Info("Downloading %s …", r.Tag)
		if err := update.InstallApp(ctx, c, r, app); err != nil {
			if errors.Is(err, update.ErrNotWritable) {
				u.Warn("%v", err)
				return page(", but the app may not be replaced from here")
			}
			u.Error("Update failed, the app is unchanged: %v", err)
			return 1
		}
		u.Success("Updated to %s (%s). A running index keeps the old version until it is started again.", r.Tag, r.URL)
		return 0
	}
	if update.ArchiveName(r.Tag, runtime.GOOS, runtime.GOARCH) == "" {
		return page("")
	}
	if !u.Confirm(fmt.Sprintf("nzblnk-turbo %s is out (this is %s). Download it and replace %s?", r.Tag, env.Version, env.Exe), 0, true) {
		return 0
	}
	u.Info("Downloading %s …", r.Tag)
	if err := update.Install(ctx, c, r, env.Exe); err != nil {
		u.Error("Update failed, the program is unchanged: %v", err)
		return 1
	}
	u.Success("Updated to %s (%s). A running index keeps the old version until it is started again.", r.Tag, r.URL)
	return 0
}

// convertHeaderIndex imports the old header index (cache/headers) into the tiles once;
// the direct search writes tiles since. A marker file records the conversion.
func convertHeaderIndex(cache string, st *tiles.Store, log *slog.Logger) (tiles.ImportReport, bool) {
	dir := filepath.Join(cache, "headers")
	marker := filepath.Join(dir, "CONVERTED-TO-TILES")
	if _, err := os.Stat(dir); err != nil {
		return tiles.ImportReport{}, false
	}
	if _, err := os.Stat(marker); err == nil {
		return tiles.ImportReport{}, false
	}
	rep, err := tiles.ImportCache(cache, st)
	if err != nil {
		log.Warn("header index: conversion to tiles failed", "err", err)
		return rep, false
	}
	os.WriteFile(marker, []byte("The names of this header index are in ../tiles (imported once); it is no longer written.\n"), 0o644)
	log.Info("header index converted to tiles", "names", rep.Names, "undated", rep.Undated, "shards", rep.Shards)
	return rep, true
}

// sameNumbering compares the article ranges (GROUP) of the servers the index reads from,
// two at a time, for up to two groups of the index: the same lowest and highest numbers
// (give or take a few new posts) mean one spool, whose date points both may use.
func sameNumbering(ctx context.Context, u UI, lg *slog.Logger, cr *tiles.Crawler, st *tiles.Store, dir string) {
	servers := cr.Servers()
	if len(servers) < 2 {
		return
	}
	var groups []string
	if ts, err := st.Tiles(); err == nil {
		seen := map[string]bool{}
		for _, t := range ts {
			if !seen[t.Group] && len(groups) < 2 {
				seen[t.Group] = true
				groups = append(groups, t.Group)
			}
		}
	}
	if len(groups) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ranges := func(b *tiles.Backend) ([]nntp.GroupInfo, error) {
		c, err := nntp.Dial(ctx, b.NNTP)
		if err != nil {
			return nil, err
		}
		defer c.Close()
		var out []nntp.GroupInfo
		for _, g := range groups {
			gi, err := c.Group(g)
			if err != nil {
				return nil, err
			}
			out = append(out, gi)
		}
		return out, nil
	}
	known := index.Same(dir)
	got := map[string][]nntp.GroupInfo{}
	for i, a := range servers {
		for _, b := range servers[i+1:] {
			fa, fb := index.Folder(a.Host), index.Folder(b.Host)
			if fa == fb || slices.Contains(known[fa], fb) {
				continue
			}
			for _, x := range []*tiles.Backend{a, b} {
				if got[x.Host] == nil {
					r, err := ranges(x)
					if err != nil {
						lg.Info("same numbering: no article ranges", "server", x.Host, "err", err)
						return
					}
					got[x.Host] = r
				}
			}
			same := true
			for k := range groups {
				ra, rb := got[a.Host][k], got[b.Host][k]
				if abs(ra.First-rb.First) > 1000 || abs(ra.Last-rb.Last) > 1000 {
					same = false
				}
			}
			lg.Info("same numbering", "a", a.Host, "b", b.Host, "same", same, "groups", strings.Join(groups, ","),
				"a_ranges", fmt.Sprint(got[a.Host]), "b_ranges", fmt.Sprint(got[b.Host]))
			if same {
				if ok, _ := index.AddSame(dir, a.Host, b.Host, "article ranges of "+strings.Join(groups, ", ")); ok {
					u.Info("Date points: %s and %s have the same article numbers: each uses the other's", a.Host, b.Host)
				}
			}
		}
	}
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// enoughMissing: the limit of a repairable post, never above what still counts as
// acceptable (max_missing_segments_percent); 0 = off.
func enoughMissing(c config.Check) float64 {
	if c.EnoughMissingPercent <= 0 {
		return 0
	}
	return min(c.EnoughMissingPercent, c.MaxMissingSegmentsPercent+1e-9)
}
