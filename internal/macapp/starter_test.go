package macapp

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// fakeApp writes a small applet bundle with the given starter.
func fakeApp(t *testing.T, dir, starter string) string {
	t.Helper()
	app := filepath.Join(dir, "nzblnk-turbo.app")
	for rel, body := range map[string]string{
		"Contents/MacOS/applet":                starter,
		"Contents/Resources/Scripts/main.scpt": "compiled:" + starter,
		"Contents/Resources/nzblnk-turbo":      "program",
		"Contents/Info.plist":                  "plist",
	} {
		p := filepath.Join(app, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return app
}

func fakeTools(starter string, signErr error) (tools, *int) {
	signed := 0
	return tools{
		osBuild:   func() (string, error) { return "build of " + starter, nil },
		decompile: func(scpt string) ([]byte, error) { return []byte("on run\nend run\n"), nil },
		compile: func(src, app string) error {
			for rel, body := range map[string]string{
				"Contents/MacOS/applet":                starter,
				"Contents/Resources/Scripts/main.scpt": "compiled:" + starter,
			} {
				p := filepath.Join(app, rel)
				os.MkdirAll(filepath.Dir(p), 0o755)
				if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
					return err
				}
			}
			return nil
		},
		sign: func(app string) error { signed++; return signErr },
		copyApp: func(from, to string) error {
			out, err := exec.Command("cp", "-a", from, to).CombinedOutput()
			if err != nil {
				return errors.New(string(out))
			}
			return nil
		},
	}, &signed
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestRenew: the old starter and script are replaced by this Mac's, the rest stays; a
// second run changes nothing.
func TestRenew(t *testing.T) {
	dir := t.TempDir()
	app := fakeApp(t, dir, "starter of macOS 15")
	tl, signed := fakeTools("starter of this Mac", nil)
	changed, err := renew(app, tl)
	if err != nil || !changed || *signed != 1 {
		t.Fatalf("changed %v err %v signed %d", changed, err, *signed)
	}
	if s := read(t, filepath.Join(app, "Contents/MacOS/applet")); s != "starter of this Mac" {
		t.Fatalf("starter %q", s)
	}
	if s := read(t, filepath.Join(app, "Contents/Resources/Scripts/main.scpt")); s != "compiled:starter of this Mac" {
		t.Fatalf("script %q", s)
	}
	if fi, err := os.Stat(filepath.Join(app, "Contents/MacOS/applet")); err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("starter mode %v %v", fi.Mode(), err)
	}
	if s := read(t, filepath.Join(app, "Contents/Resources/nzblnk-turbo")); s != "program" {
		t.Fatalf("program %q", s)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("left beside the app: %v", entries)
	}
	changed, err = renew(app, tl)
	if err != nil || changed || *signed != 1 {
		t.Fatalf("second run: changed %v err %v signed %d", changed, err, *signed)
	}
	// a macOS update brings another starter: renewed again
	tl2, signed2 := fakeTools("starter of the next macOS", nil)
	if changed, err := renew(app, tl2); err != nil || !changed || *signed2 != 1 {
		t.Fatalf("after an update: changed %v err %v", changed, err)
	}
}

// TestRenewFails: a signature that fails leaves the app as it was.
func TestRenewFails(t *testing.T) {
	dir := t.TempDir()
	app := fakeApp(t, dir, "starter of macOS 15")
	tl, _ := fakeTools("starter of this Mac", errors.New("codesign failed"))
	if changed, err := renew(app, tl); err == nil || changed {
		t.Fatalf("changed %v err %v", changed, err)
	}
	if s := read(t, filepath.Join(app, "Contents/MacOS/applet")); s != "starter of macOS 15" {
		t.Fatalf("starter %q", s)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("left beside the app: %v", entries)
	}
	if _, err := renew(filepath.Join(dir, "missing.app"), tl); err == nil {
		t.Fatal("no error for a missing app")
	}
}
