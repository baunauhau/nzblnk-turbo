package platform

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Scheme is the URL scheme this program handles.
const Scheme = "nzblnk"

// ErrNoPrevious: there is no saved earlier handler to restore.
var ErrNoPrevious = errors.New("no earlier nzblnk handler was saved")

// ErrTranslocated: macOS runs the app from a temporary copy; it has to be moved first.
var ErrTranslocated = errors.New("macOS runs this app from a temporary copy, because it was opened " +
	"without being moved: drag nzblnk-turbo.app to Applications in the Finder, then open it again")

// OtherHandler: another app (not a copy of this one) opens nzblnk links; TakeOver makes
// this one their handler, and the other app stays as it is.
type OtherHandler struct {
	App  string
	Note string // what setting up did before (the app's starter renewed)
}

func (e *OtherHandler) Error() string {
	return fmt.Sprintf("macOS opens nzblnk links with %s, another app", e.App)
}

// Dirs are the folders of this program.
type Dirs struct {
	Config string // configuration file
	Cache  string // date cache, header index
	Logs   string // debug logs
}

// UserDirs returns the folders below the user's config and cache directories.
func UserDirs() (Dirs, error) {
	cfg, err := os.UserConfigDir()
	if err != nil {
		return Dirs{}, err
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return Dirs{}, err
	}
	c := filepath.Join(cache, "nzblnk-turbo")
	return Dirs{Config: filepath.Join(cfg, "nzblnk-turbo"), Cache: c, Logs: filepath.Join(c, "logs")}, nil
}

// statePath is where the earlier handler is remembered.
func statePath(d Dirs) string { return filepath.Join(d.Config, "previous-handler.txt") }

func savePrevious(d Dirs, prev string) error {
	prev = strings.TrimSpace(prev)
	if prev == "" {
		return nil
	}
	if old, err := os.ReadFile(statePath(d)); err == nil && strings.TrimSpace(string(old)) != "" {
		return nil // keep the first one: registering twice must not save ourselves
	}
	if err := os.MkdirAll(d.Config, 0o700); err != nil {
		return err
	}
	return os.WriteFile(statePath(d), []byte(prev+"\n"), 0o600)
}

func loadPrevious(d Dirs) (string, error) {
	b, err := os.ReadFile(statePath(d))
	if errors.Is(err, os.ErrNotExist) || (err == nil && strings.TrimSpace(string(b)) == "") {
		return "", ErrNoPrevious
	}
	return strings.TrimSpace(string(b)), err
}

// argList is args as " a b" for a command line (plain flags only, no quoting needed).
func argList(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return " " + strings.Join(args, " ")
}

// exeOfCommand returns the program of an open command such as `"C:\x\a.exe" "%1"`.
func exeOfCommand(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	if strings.HasPrefix(cmd, `"`) {
		if i := strings.Index(cmd[1:], `"`); i >= 0 {
			return cmd[1 : i+1]
		}
		return ""
	}
	if i := strings.IndexAny(cmd, " \t"); i >= 0 {
		return cmd[:i]
	}
	return cmd
}

// oldNextTo: nzb-monkey-go on Windows and macOS keeps config.txt next to its program.
func oldNextTo(exes ...string) []string {
	var out []string
	for _, e := range exes {
		if e != "" {
			out = append(out, filepath.Join(filepath.Dir(e), "config.txt"))
		}
	}
	return out
}

// translocated: macOS runs a downloaded app that was not moved by the Finder from a
// temporary copy (App Translocation), whose path is gone later.
func translocated(path string) bool { return strings.Contains(path, "/AppTranslocation/") }

// PortableDirs keeps everything in the program's own folder (Windows, as nzb-monkey-go
// did): the configuration next to the program, the caches in cache, the logs in logs.
func PortableDirs(exe string) Dirs {
	dir := filepath.Dir(exe)
	return Dirs{Config: dir, Cache: filepath.Join(dir, "cache"), Logs: filepath.Join(dir, "logs")}
}

// AppCopies returns the paths of nzblnk-turbo apps in an lsregister -dump (each once, in
// order).
func AppCopies(dump string) []string {
	var out []string
	seen := map[string]bool{}
	for _, line := range strings.Split(dump, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "path:")
		if !ok {
			continue
		}
		p := strings.TrimSpace(rest)
		if i := strings.LastIndex(p, " (0x"); i > 0 && strings.HasSuffix(p, ")") {
			p = p[:i]
		}
		if filepath.Base(p) == "nzblnk-turbo.app" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// ShortVersion is a version as Windows lists it ("v1.2.0" -> "1.2.0").
func ShortVersion(v string) string { return strings.TrimPrefix(v, "v") }
