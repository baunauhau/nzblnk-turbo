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
	} else if saved, err := loadPrevious(d); err == nil {
		prev = saved // set up again: name the handler kept from the first time, not this one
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

// Handler names what opens nzblnk links now: a desktop entry ("" if none).
func Handler() string {
	cur, _ := xdgMime("query", "default", "x-scheme-handler/"+Scheme)
	return cur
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

// menuEntry is one entry of the application menu: file, name, arguments, icon, terminal.
type menuEntry struct {
	file, name, comment, args, icon string
	terminal                        bool
}

var menuEntries = []menuEntry{
	{"nzblnk-turbo-config.desktop", "nzblnk-turbo config", "Open the configuration of nzblnk-turbo", "--open-config",
		"preferences-system", false},
	{"nzblnk-turbo-logs.desktop", "nzblnk-turbo logs", "Open the folder with the debug logs of nzblnk-turbo", "--open-logs",
		"folder", false},
	{guiFile, guiName, guiComment, "--index", "system-search", true},
	{"nzblnk-turbo-update.desktop", "nzblnk-turbo update", "Download the newest version of nzblnk-turbo and put it in place",
		"--update", "system-software-update", true},
	{"nzblnk-turbo-uninstall.desktop", "nzblnk-turbo uninstall", "Stop handling nzblnk links and remove nzblnk-turbo",
		"--uninstall", "edit-delete", true},
}

// the entry of the page (nzblnk GUI); up to 1.15 it was "nzblnk-turbo index"
const (
	guiFile    = "nzblnk-turbo-gui.desktop"
	guiName    = "nzblnk-turbo open GUI"
	guiComment = "nzblnk GUI in the browser: the local index, its jobs and the settings; closing its window ends it"
	oldGUIFile = "nzblnk-turbo-index.desktop"
)

// oldMenuFiles: entries of test builds and earlier versions under other names, removed by
// AddEntries and RemoveEntries.
var oldMenuFiles = []string{"nzblnk-turbo-settings.desktop", oldGUIFile}

// RenameEntries gives the entries of an earlier version their new names in place (they
// keep the program they start): "nzblnk-turbo index" becomes "nzblnk-turbo open GUI".
// It reports whether it renamed one.
func RenameEntries() (bool, error) {
	apps, err := applications()
	if err != nil {
		return false, err
	}
	old := filepath.Join(apps, oldGUIFile)
	b, err := os.ReadFile(old)
	if err != nil {
		return false, nil // nothing to rename
	}
	lines := strings.Split(string(b), "\n")
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "Name="):
			lines[i] = "Name=" + guiName
		case strings.HasPrefix(l, "Comment="):
			lines[i] = "Comment=" + guiComment
		}
	}
	if err := os.WriteFile(filepath.Join(apps, guiFile), []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		return false, err
	}
	os.Remove(old)
	updateDB(apps)
	return true, nil
}

// AddEntries puts config, logs and uninstall into the application menu (desktop entries
// of the current user); a second call updates them.
func AddEntries(d Dirs, exe, version string) (string, error) {
	apps, err := applications()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(apps, 0o755); err != nil {
		return "", err
	}
	for _, f := range oldMenuFiles {
		os.Remove(filepath.Join(apps, f))
	}
	for _, m := range menuEntries {
		entry := fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=%s
Comment=%s
Exec="%s" %s
Icon=%s
Terminal=%t
Categories=Network;Utility;
`, m.name, m.comment, strings.ReplaceAll(exe, `"`, `\"`), m.args, m.icon, m.terminal)
		if err := os.WriteFile(filepath.Join(apps, m.file), []byte(entry), 0o644); err != nil {
			return "", err
		}
	}
	updateDB(apps)
	return "Application menu: nzblnk-turbo config, nzblnk-turbo logs, nzblnk-turbo open GUI, nzblnk-turbo update, nzblnk-turbo uninstall", nil
}

// RemoveEntries takes the entries of AddEntries out of the application menu.
func RemoveEntries() error {
	apps, err := applications()
	if err != nil {
		return err
	}
	var errs []string
	for _, f := range oldMenuFiles {
		os.Remove(filepath.Join(apps, f))
	}
	for _, m := range menuEntries {
		if err := os.Remove(filepath.Join(apps, m.file)); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err.Error())
		}
	}
	updateDB(apps)
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

// Open shows a file in the desktop's editor for it, or a folder in the file manager.
// Its messages go to a file, not a pipe: a browser that xdg-open starts keeps a pipe open
// until it ends, and waiting for that would wait for the browser.
func Open(path string, text bool) error {
	f, err := os.CreateTemp("", "nzblnk-open-*.txt")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	cmd := exec.Command("xdg-open", path)
	cmd.Stdout, cmd.Stderr = f, f
	if err := cmd.Run(); err != nil {
		out, _ := os.ReadFile(f.Name())
		return fmt.Errorf("xdg-open: %v %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// TakeOver is needed on macOS only (another app holding nzblnk links).
func TakeOver(d Dirs, exe string) (string, error) { return Register(d, exe) }
