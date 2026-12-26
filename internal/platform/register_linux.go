package platform

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// desktopName is this program's desktop entry; the one of nzb-monkey-go (nzblnk.desktop)
// is left alone, so it can be made the handler again.
const desktopName = "nzblnk-turbo.desktop"

// updateDB refreshes mimeinfo.cache, which xdg-mime reads (best effort; replaced in tests).
var updateDB = func(apps string) { exec.Command("update-desktop-database", apps).Run() }

// xdgMime runs xdg-mime (replaced in tests).
var xdgMime = func(args ...string) (string, error) {
	out, err := exec.Command("xdg-mime", args...).Output()
	return strings.TrimSpace(string(out)), err
}

func applications() (string, error) {
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "applications"), nil
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, ".local", "share", "applications"), nil
}

// Register makes exe (with args before the link) the handler of nzblnk links and remembers
// the earlier one.
func Register(d Dirs, exe string, args ...string) (string, error) {
	apps, err := applications()
	if err != nil {
		return "", err
	}
	prev, _ := xdgMime("query", "default", "x-scheme-handler/"+Scheme)
	if prev != desktopName {
		if err := savePrevious(d, prev); err != nil {
			return "", err
		}
	}
	entry := fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=nzblnk-turbo
Comment=Find the NZB for an NZBLNK link
Exec="%s"%s %%u
MimeType=x-scheme-handler/%s;
NoDisplay=true
Terminal=true
`, strings.ReplaceAll(exe, `"`, `\"`), argList(args), Scheme)
	if err := os.MkdirAll(apps, 0o755); err != nil {
		return "", err
	}
	file := filepath.Join(apps, desktopName)
	if err := os.WriteFile(file, []byte(entry), 0o644); err != nil {
		return "", err
	}
	updateDB(apps)
	if _, err := xdgMime("default", desktopName, "x-scheme-handler/"+Scheme); err != nil {
		return "", fmt.Errorf("xdg-mime: %w", err)
	}
	return fmt.Sprintf("%s (earlier handler: %s)", file, orNone(prev)), nil
}

// Ours: nzblnk links open this program's desktop entry now.
func Ours(exe string) bool {
	cur, err := xdgMime("query", "default", "x-scheme-handler/"+Scheme)
	return err == nil && cur == desktopName
}

// Unregister makes the earlier handler the default again and removes this program's entry.
func Unregister(d Dirs) (string, error) {
	prev, err := loadPrevious(d)
	if err != nil {
		return "", err
	}
	if _, err := xdgMime("default", prev, "x-scheme-handler/"+Scheme); err != nil {
		return "", fmt.Errorf("xdg-mime: %w", err)
	}
	if apps, err := applications(); err == nil {
		os.Remove(filepath.Join(apps, desktopName))
		updateDB(apps)
	}
	os.Remove(statePath(d))
	return prev, nil
}

// InstallPath is where --install puts the program: ~/.local/bin/nzblnk-turbo.
func InstallPath() (string, error) {
	h, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, ".local", "bin", "nzblnk-turbo"), nil
}

// Remove takes this program's own entry away when there is no earlier handler to restore.
func Remove(d Dirs) error {
	apps, err := applications()
	if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(apps, desktopName)); err != nil && !os.IsNotExist(err) {
		return err
	}
	updateDB(apps)
	return nil
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// OldConfigs are the places of an nzb-monkey-go configuration to take over.
func OldConfigs(d Dirs, exe string) []string {
	var out []string
	if h, err := os.UserHomeDir(); err == nil {
		out = append(out, filepath.Join(h, ".config", "nzb-monkey-go.conf"))
	}
	return append(out, oldNextTo(exe)...)
}

// Portable: the program keeps its files in the user's config and cache folders.
const Portable = false

// ProgramDirs are the folders of the program at exe: those of the user.
func ProgramDirs(exe string) (Dirs, error) { return UserDirs() }

// Earlier: nothing to take over from an earlier version (only Windows moved its files).
func Earlier(d Dirs, exe string) (configs []string, copy string) { return nil, "" }

// AddEntries: no menu entries beyond the link handler here.
func AddEntries(d Dirs, exe, version string) (string, error) { return "", nil }

// RemoveEntries: see AddEntries.
func RemoveEntries() error { return nil }
