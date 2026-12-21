package platform

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Scheme is the URL scheme this program handles.
const Scheme = "nzblnk"

// ErrNoPrevious: there is no saved earlier handler to restore.
var ErrNoPrevious = errors.New("no earlier nzblnk handler was saved")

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
