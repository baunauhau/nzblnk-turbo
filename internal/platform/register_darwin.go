package platform

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/macapp"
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
	// the starter of the release comes from an older macOS and can hang on a newer one:
	// compiled again here, with this Mac's own tools
	note := ""
	if changed, err := macapp.Renew(bundle); err != nil {
		note = fmt.Sprintf(" (the app's starter could not be renewed for this macOS: %v)", err)
	} else if changed {
		note = " (the app's starter renewed for this macOS)"
	}
	if out, err := exec.Command(lsregister, "-f", bundle).CombinedOutput(); err != nil {
		return "", fmt.Errorf("lsregister: %v: %s", err, out)
	}
	_ = savePrevious(d, bundle)
	others := forgetGoneCopies(bundle)
	// macOS keeps every copy it has seen (Trash, disk images, an older download) and may
	// pick another one: then links would not open this app. Another app altogether (one
	// that also handles nzblnk links) is named: TakeOver asks macOS to use this one.
	if h := waitHandler(func(h string) bool { return h == bundle }); h != "" && h != bundle && !sameApp(h, bundle) {
		return "", &OtherHandler{App: h, Note: note}
	} else if h != "" && h != bundle {
		return "", fmt.Errorf("macOS opens nzblnk links with %s, not with %s. Delete that copy (and empty the Trash, "+
			"eject a mounted nzblnk-turbo disk image), then run the install again", h, bundle)
	}
	if len(others) > 0 {
		return fmt.Sprintf("%s%s (macOS also knows the copies %s: delete them if you do not need them, so they do "+
			"not show among your apps)", bundle, note, strings.Join(others, ", ")), nil
	}
	return bundle + note, nil
}

// forgetGoneCopies: macOS remembers every nzblnk-turbo.app it has seen (an ejected disk
// image, a deleted download) and lists them among the apps. Those that no longer exist
// are forgotten; the others, apart from bundle, are returned.
func forgetGoneCopies(bundle string) (others []string) {
	out, err := exec.Command(lsregister, "-dump").Output()
	if err != nil {
		return nil
	}
	for _, p := range AppCopies(string(out)) {
		if p == bundle {
			continue
		}
		if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
			exec.Command(lsregister, "-u", p).Run()
			continue
		}
		if !strings.Contains(p, "/.Trash/") {
			others = append(others, p)
		}
	}
	return others
}

// handler asks macOS which app opens nzblnk links now ("" if none or unknown; replaced in
// tests).
var handler = func() string {
	out, err := exec.Command("osascript", "-l", "JavaScript", "-e", `ObjC.import("AppKit");
var u = $.NSWorkspace.sharedWorkspace.URLForApplicationToOpenURL($.NSURL.URLWithString("nzblnk:?h=x"));
u.isNil() ? "" : u.path.js`).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// waitHandler: LaunchServices takes a moment to update; the handler once done is true, or
// after 3 s.
func waitHandler(done func(string) bool) string {
	h := handler()
	for i := 0; i < 15 && !done(h); i++ {
		time.Sleep(200 * time.Millisecond)
		h = handler()
	}
	return h
}

// sameApp: the app at other is a copy of bundle (the same bundle identifier).
func sameApp(other, bundle string) bool {
	a, b := bundleID(other), bundleID(bundle)
	return a != "" && a == b
}

// bundleID reads the CFBundleIdentifier of an app ("" if it cannot).
func bundleID(app string) string {
	out, err := exec.Command("plutil", "-extract", "CFBundleIdentifier", "raw", "-o", "-",
		filepath.Join(app, "Contents", "Info.plist")).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// setHandler asks macOS to open links of scheme with the app of bundle identifier id
// (replaced in tests).
var setHandler = func(scheme, id string) error {
	out, err := exec.Command("osascript", "-l", "JavaScript", "-e", fmt.Sprintf(`ObjC.import("CoreServices");
$.LSSetDefaultHandlerForURLScheme($(%q), $(%q))`, scheme, id)).CombinedOutput()
	if err != nil {
		return fmt.Errorf("osascript: %v %s", err, strings.TrimSpace(string(out)))
	}
	if s := strings.TrimSpace(string(out)); s != "0" && s != "" {
		return fmt.Errorf("macOS refused (status %s)", s)
	}
	return nil
}

// TakeOver makes the app exe lives in the handler of nzblnk links where another app
// (OtherHandler) holds them; the other app stays installed.
func TakeOver(d Dirs, exe string) (string, error) {
	bundle, err := bundleOf(exe)
	if err != nil {
		return "", err
	}
	id := bundleID(bundle)
	if id == "" {
		return "", fmt.Errorf("no bundle identifier in %s", bundle)
	}
	if err := setHandler("nzblnk", id); err != nil {
		return "", err
	}
	if h := waitHandler(func(h string) bool { return h == bundle }); h != bundle {
		return "", fmt.Errorf("macOS still opens nzblnk links with %s", h)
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
	// macOS picks another registered app itself: name it ("" = none)
	return waitHandler(func(h string) bool { return h != bundle }), nil
}

// Handler names the app that opens nzblnk links now ("" if none).
func Handler() string { return handler() }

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

// Portable: the program keeps its files in the user's config and cache folders.
const Portable = false

// ProgramDirs are the folders of the program at exe: those of the user.
func ProgramDirs(exe string) (Dirs, error) { return UserDirs() }

// Earlier: nothing to take over from an earlier version (only Windows moved its files).
func Earlier(d Dirs, exe string) (configs []string, copy string) { return nil, "" }

// AddEntries: none on macOS, the app itself offers config and logs when opened.
func AddEntries(d Dirs, exe, version string) (string, error) { return "", nil }

// RemoveEntries: see AddEntries.
func RemoveEntries() error { return nil }

// RenameEntries: none on macOS (the app's menu is in the app).
func RenameEntries() (bool, error) { return false, nil }

// Open shows a file in the default text editor (text) or a folder in the Finder.
func Open(path string, text bool) error {
	args := []string{path}
	if text {
		args = []string{"-t", path}
	}
	out, err := exec.Command("open", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("open: %v %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
