// Package macapp renews the starter of nzblnk-turbo.app on the Mac it runs on.
//
// The app is an AppleScript applet: osacompile puts the starter program (Contents/MacOS/
// applet) of the macOS it runs on into the bundle. The release is built on an older macOS
// than many Macs run, and that starter can hang now and then on a newer one (the menu shows
// the spinning ball and is closed). Compiled again on the Mac itself, with its own
// osacompile, the app behaves.
package macapp

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// tools are the macOS programs Renew uses (tests replace them).
type tools struct {
	// decompile returns the source text of a compiled script
	decompile func(scpt string) ([]byte, error)
	// compile builds an applet bundle at app from the source file src
	compile func(src, app string) error
	// sign signs the bundle ad hoc and verifies the signature
	sign func(app string) error
	// copyApp copies a bundle (keeping modes and the signature)
	copyApp func(from, to string) error
	// osBuild names the macOS build running (its starter changes only with an update)
	osBuild func() (string, error)
}

func run(name string, args ...string) ([]byte, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return out, fmt.Errorf("%s: %v %s", name, err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

var macTools = tools{
	decompile: func(scpt string) ([]byte, error) {
		out, err := exec.Command("osadecompile", scpt).Output()
		if err != nil {
			return nil, fmt.Errorf("osadecompile: %v", err)
		}
		return out, nil
	},
	compile: func(src, app string) error { _, err := run("osacompile", "-o", app, src); return err },
	sign: func(app string) error {
		if _, err := run("codesign", "--force", "--deep", "--sign", "-", app); err != nil {
			return err
		}
		_, err := run("codesign", "--verify", "--deep", "--strict", app)
		return err
	},
	copyApp: func(from, to string) error { _, err := run("ditto", from, to); return err },
	osBuild: func() (string, error) {
		out, err := run("sw_vers", "-buildVersion")
		return strings.TrimSpace(string(out)), err
	},
}

// Renew compiles the app's script again with this Mac's osacompile and puts the new
// starter and script into the bundle (signed ad hoc again). It reports whether it changed
// anything: nothing when the starter is this Mac's already, or on other systems. On an
// error the app is left as it was. LaunchServices is not told: the caller registers the
// app afterwards.
func Renew(bundle string) (bool, error) {
	if runtime.GOOS != "darwin" {
		return false, nil
	}
	return renew(bundle, macTools)
}

// markName holds the macOS build whose starter Renew put in (Contents/Resources).
const markName = "starter-macos-build"

func renew(bundle string, t tools) (bool, error) {
	bundle = filepath.Clean(bundle)
	applet := filepath.Join(bundle, "Contents", "MacOS", "applet")
	scpt := filepath.Join(bundle, "Contents", "Resources", "Scripts", "main.scpt")
	if _, err := os.Stat(applet); err != nil {
		return false, fmt.Errorf("not an applet bundle: %v", err)
	}
	// renewed on this macOS build already? (osacompile signs what it builds, so the bytes of
	// two builds of the same starter differ: they cannot be compared)
	build, err := t.osBuild()
	if err != nil || build == "" {
		return false, fmt.Errorf("macOS build: %v", err)
	}
	if done, _ := os.ReadFile(filepath.Join(bundle, "Contents", "Resources", markName)); strings.TrimSpace(string(done)) == build {
		return false, nil
	}
	src, err := t.decompile(scpt)
	if err != nil {
		return false, err
	}
	tmp, err := os.MkdirTemp("", "nzblnk-turbo-starter-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmp)
	srcFile := filepath.Join(tmp, "main.applescript")
	if err := os.WriteFile(srcFile, src, 0o600); err != nil {
		return false, err
	}
	built := filepath.Join(tmp, "starter.app")
	if err := t.compile(srcFile, built); err != nil {
		return false, err
	}
	// a copy next to the app (the same disk) gets the new starter and script, is signed and
	// checked, and then takes the app's place
	work, err := os.MkdirTemp(filepath.Dir(bundle), ".nzblnk-turbo-starter-")
	if err != nil {
		return false, fmt.Errorf("the folder of the app may not be written: %v", err)
	}
	defer os.RemoveAll(work)
	next := filepath.Join(work, filepath.Base(bundle))
	if err := t.copyApp(bundle, next); err != nil {
		return false, err
	}
	for _, f := range []struct {
		rel  string
		mode os.FileMode
	}{{filepath.Join("Contents", "MacOS", "applet"), 0o755}, {filepath.Join("Contents", "Resources", "Scripts", "main.scpt"), 0o644}} {
		b, err := os.ReadFile(filepath.Join(built, f.rel))
		if err != nil {
			return false, err
		}
		dst := filepath.Join(next, f.rel)
		os.Remove(dst)
		if err := os.WriteFile(dst, b, f.mode); err != nil {
			return false, err
		}
	}
	if err := os.WriteFile(filepath.Join(next, "Contents", "Resources", markName), []byte(build+"\n"), 0o644); err != nil {
		return false, err
	}
	if err := t.sign(next); err != nil {
		return false, err
	}
	aside := filepath.Join(work, "old.app")
	if err := os.Rename(bundle, aside); err != nil {
		return false, err
	}
	if err := os.Rename(next, bundle); err != nil {
		if e := os.Rename(aside, bundle); e != nil {
			return false, errors.Join(err, e)
		}
		return false, err
	}
	return true, nil // the old app goes with work (a running starter keeps its files until it ends)
}
