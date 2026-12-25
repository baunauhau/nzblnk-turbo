package platform

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const lsregister = "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"

// bundleOf returns the .app folder exe lives in (nzblnk-turbo.app/Contents/Resources/...).
func bundleOf(exe string) (string, error) {
	for d := filepath.Dir(exe); d != "/" && d != "."; d = filepath.Dir(d) {
		if strings.HasSuffix(d, ".app") {
			return d, nil
		}
	}
	return "", errors.New("nzblnk-turbo.app is needed on macOS: open the app from the release zip")
}

// Register registers the app bundle exe lives in with LaunchServices. The app receives the
// link and starts the program in Terminal; it passes no arguments, so args are not used
// (debug = true in the configuration gives the debug log). macOS keeps no single earlier
// handler that could be restored: Unregister removes this bundle, so another registered
// app takes over again.
func Register(d Dirs, exe string, args ...string) (string, error) {
	bundle, err := bundleOf(exe)
	if err != nil {
		return "", err
	}
	if translocated(bundle) {
		return "", ErrTranslocated
	}
	if out, err := exec.Command(lsregister, "-f", bundle).CombinedOutput(); err != nil {
		return "", fmt.Errorf("lsregister: %v: %s", err, out)
	}
	_ = savePrevious(d, bundle)
	return bundle, nil
}

// Unregister removes the bundle from LaunchServices (it names no earlier handler).
func Unregister(d Dirs) (string, error) {
	bundle, err := loadPrevious(d)
	if err != nil {
		return "", err
	}
	if out, err := exec.Command(lsregister, "-u", bundle).CombinedOutput(); err != nil {
		return "", fmt.Errorf("lsregister: %v: %s", err, out)
	}
	os.Remove(statePath(d))
	return "", nil // no earlier handler to name: macOS picks another registered app itself
}

// Ours: macOS keeps no single handler to compare with; without the saved bundle (no
// earlier --register) there is nothing of this program to remove.
func Ours(exe string) bool { return false }

// InstallPath is empty on macOS: the app stays where the user put it (Applications).
func InstallPath() (string, error) { return "", nil }

// Remove: nothing beyond Unregister on macOS.
func Remove(d Dirs) error { return nil }

// OldConfigs are the places of an nzb-monkey-go configuration to take over: config.txt in
// NZBMonkeyGo.app (Applications), and next to this program.
func OldConfigs(d Dirs, exe string) []string {
	out := []string{"/Applications/NZBMonkeyGo.app/Contents/MacOS/config.txt"}
	if h, err := os.UserHomeDir(); err == nil {
		out = append(out, filepath.Join(h, "Applications", "NZBMonkeyGo.app", "Contents", "MacOS", "config.txt"),
			filepath.Join(h, ".config", "nzb-monkey-go.conf"))
	}
	return append(out, oldNextTo(exe)...)
}
