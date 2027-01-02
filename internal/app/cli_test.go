package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/config"
	"github.com/baunauhau/nzblnk-turbo/internal/platform"
	"github.com/baunauhau/nzblnk-turbo/internal/testkit"
	"github.com/baunauhau/nzblnk-turbo/internal/tiles"
)

type recUI struct{ fakeUI }

func (u *recUI) Error(f string, a ...any)   { u.lines = append(u.lines, "ERROR "+fmt.Sprintf(f, a...)) }
func (u *recUI) Success(f string, a ...any) { u.lines = append(u.lines, "OK "+fmt.Sprintf(f, a...)) }
func (u *recUI) text() string               { return strings.Join(u.lines, "\n") }

// testEnv: temporary folders and a fake system, so no test touches the real nzblnk
// handler of the machine.
func testEnv(t *testing.T) (Env, *recUI) {
	root := t.TempDir()
	u := &recUI{}
	return Env{Dirs: platform.Dirs{Config: filepath.Join(root, "cfg"), Cache: filepath.Join(root, "cache"),
		Logs: filepath.Join(root, "logs")}, UI: u, Version: "test", Sys: (&fakeSys{}).sys()}, u
}

func TestMainEndToEnd(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)
	g := testkit.Group{Name: "alt.binaries.test", First: 1, Last: 50_000, Article: func(n int) testkit.Article {
		a := testkit.DefaultArticle(n)
		a.Date = base.Add(time.Duration(n) * 5 * time.Second)
		if n >= 20_000 && n < 20_006 {
			f := (n-20_000)/2 + 1
			a.Subject = fmt.Sprintf(`E2E Post [%d/3] - "e%d.rar" yEnc (%d/2)`, f, f, (n-20_000)%2+1)
			a.MessageID = fmt.Sprintf("<e%d@testkit>", n)
		}
		return a
	}}
	s := testkit.Start(t, testkit.Options{User: "srvuser", Pass: "SrvSecret42", Groups: []testkit.Group{g}, MaxConns: 8,
		Faults: testkit.Faults{Compress4K: true}})
	host, port, _ := strings.Cut(s.Addr(), ":")
	env, u := testEnv(t)
	out := filepath.Join(t.TempDir(), "nzb")
	cfg := filepath.Join(env.Dirs.Config, "nzblnk-turbo.conf")
	os.MkdirAll(env.Dirs.Config, 0o700)
	os.WriteFile(cfg, []byte(fmt.Sprintf(`[general]
target = folder
success_wait = 0
error_wait = 0
[folder]
path = "%s"
[sources]
order = directsearch
[directsearch]
host = %s
port = %s
ssl = false
username = srvuser
password = SrvSecret42
connections = 8
hours = 12
forward_hours = 12
`, out, host, port)), 0o600)
	code := Main(context.Background(), env, []string{"--debug",
		"nzblnk:?t=E2E%20Title&h=E2E%20Post&p=LinkPass77&g=a.b.test&d=" + fmt.Sprint(base.Add(100_000*time.Second).Unix())})
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, u.text())
	}
	files, _ := filepath.Glob(filepath.Join(out, "*.nzb"))
	if len(files) != 1 || filepath.Base(files[0]) != "E2E Title{{LinkPass77}}.nzb" {
		t.Fatalf("%v\n%s", files, u.text())
	}
	b, _ := os.ReadFile(files[0])
	if strings.Count(string(b), "<segment ") != 6 {
		t.Fatalf("%s", b)
	}
	// the debug log has the run, but no secret
	logs, _ := filepath.Glob(filepath.Join(env.Dirs.Logs, "*.log"))
	if len(logs) != 1 {
		t.Fatalf("logs %v", logs)
	}
	lb, _ := os.ReadFile(logs[0])
	for _, secret := range []string{"SrvSecret42", "srvuser", "LinkPass77", "E2E Title", "E2E%20Title"} {
		if strings.Contains(string(lb), secret) {
			t.Fatalf("%s in the log", secret)
		}
	}
	if !strings.Contains(u.text(), "E2E Title") { // the console still names the result
		t.Fatalf("title missing on the console:\n%s", u.text())
	}
	for _, want := range []string{"delivered", "rerun", "-s 'E2E Post' -g alt.binaries.test -d ", "ui step", "detail", "os=", "subjects", "request trace v1 from 1: ", "hit positions ", ": points "} {
		if !strings.Contains(string(lb), want) {
			t.Fatalf("%q missing in the log: %s", want, lb)
		}
	}
	if !strings.Contains(string(lb), "delivered") {
		t.Fatalf("log: %s", lb)
	}
	// the same post by -s/-g/-d; nothing for an unknown header
	if code := Main(context.Background(), env, []string{"-s", "E2E Post", "-g", "a.b.test", "-d", fmt.Sprint(base.Add(100_000 * time.Second).Unix())}); code != 0 {
		t.Fatalf("exit %d\n%s", code, u.text())
	}
	if code := Main(context.Background(), env, []string{"-s", "Missing", "-g", "a.b.test", "-d", "01.12.2026"}); code != 1 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(u.text(), "run again with --debug") {
		t.Fatalf("no hint how to report:\n%s", u.text())
	}
	// a file of links: a .txt as the argument, any other file with --file; one found, one
	// not: both searched, a summary, exit 1
	d := fmt.Sprint(base.Add(100_000 * time.Second).Unix())
	found := "nzblnk:?t=E2E%20Title&h=E2E%20Post&g=a.b.test&d=" + d
	list := filepath.Join(t.TempDir(), "links.TXT")
	os.WriteFile(list, []byte("[url="+found+"]the post[/url]\nand again: "+found+".\n<a href=\"nzblnk:?h=Missing&amp;g=a.b.test&amp;d=01.12.2026\">x</a>\n"), 0o600)
	u.lines = nil
	if code := Main(context.Background(), env, []string{"--dry-run", list}); code != 1 ||
		!strings.Contains(u.text(), "Link 2 of 2: Missing") || !strings.Contains(u.text(), "1 of 2 links found") {
		t.Fatalf("link file: exit %d\n%s", code, u.text())
	}
	other := filepath.Join(t.TempDir(), "links.list")
	os.WriteFile(other, []byte(found+"\n"), 0o600)
	if code := Main(context.Background(), env, []string{"--file", other, "--dry-run"}); code != 0 || !strings.Contains(u.text(), "Link 1 of 1: E2E Post") {
		t.Fatalf("--file: exit %d\n%s", code, u.text())
	}
	if code := Main(context.Background(), env, []string{"--file", other, found}); code != 2 {
		t.Fatalf("--file with a link: exit %d", code)
	}
	// more connections configured than the server allows: found anyway, with a hint (the
	// caches forgotten: with them the post is found at once, with few connections)
	os.RemoveAll(filepath.Join(env.Dirs.Cache, "tiles"))
	os.RemoveAll(filepath.Join(env.Dirs.Cache, "dates"))
	b, _ = os.ReadFile(cfg)
	os.WriteFile(cfg, []byte(strings.NewReplacer("connections = 8", "connections = 12", "hours = 12", "hours = 100").Replace(string(b))), 0o600)
	u.lines = nil
	if code := Main(context.Background(), env, []string{"-s", "E2E Post", "-g", "a.b.test", "-d", fmt.Sprint(base.Add(100_000 * time.Second).Unix())}); code != 0 ||
		!strings.Contains(u.text(), "of the 12 configured connections") {
		t.Fatalf("exit %d\n%s", code, u.text())
	}
}

func TestMainFirstRunAndImport(t *testing.T) {
	env, u := testEnv(t)
	cfg := filepath.Join(env.Dirs.Config, "nzblnk-turbo.conf")
	if code := Main(context.Background(), env, []string{"nzblnk:?h=x"}); code != 0 || !strings.Contains(u.text(), "configuration was written") {
		t.Fatalf("%d %s", code, u.text())
	}
	// the default configuration names no server yet: a clear error
	if code := Main(context.Background(), env, []string{"nzblnk:?h=x"}); code != 1 || !strings.Contains(u.text(), "[directsearch] host and port are needed") {
		t.Fatalf("%d %s", code, u.text())
	}
	os.Remove(cfg)
	old := filepath.Join(t.TempDir(), "nzb-monkey-go.conf")
	os.WriteFile(old, []byte("[GENERAL]\ntarget = \"SABNZBD\"\n[SABNZBD]\nnzbkey = \"k1234\"\n[SEARCHENGINES]\nnzbindex = 1\nnzbking = 2\n"), 0o600)
	env.OldConfigs = []string{filepath.Join(t.TempDir(), "none.conf"), old}
	if code := Main(context.Background(), env, []string{"nzblnk:?h=x"}); code != 0 || !strings.Contains(u.text(), "Taking over the settings") ||
		!strings.Contains(u.text(), "nzbking was dropped") {
		t.Fatalf("%d %s", code, u.text())
	}
	b, _ := os.ReadFile(cfg)
	if !strings.Contains(string(b), `target = "sabnzbd"`) || !strings.Contains(string(b), `api_key = "k1234"`) {
		t.Fatalf("%s", b)
	}
	// --import-config does not overwrite
	if code := Main(context.Background(), env, []string{"--import-config", old}); code != 1 {
		t.Fatalf("overwrote: %d", code)
	}
}

func TestMainArgs(t *testing.T) {
	env, u := testEnv(t)
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"--version"}, 0, "nzblnk-turbo test"},
		{[]string{"--bogus"}, 2, "flag provided but not defined"},
		{[]string{"--unregister"}, 0, "not handled by nzblnk-turbo: nothing to undo"},
		{[]string{"--import-config", "/does/not/exist"}, 1, "Import"},
	} {
		u.lines = nil
		if code := Main(context.Background(), env, tc.args); code != tc.code || !strings.Contains(u.text(), tc.want) {
			t.Errorf("%v: %d %s", tc.args, code, u.text())
		}
	}
	os.MkdirAll(env.Dirs.Config, 0o700)
	os.WriteFile(filepath.Join(env.Dirs.Config, "nzblnk-turbo.conf"), []byte("[sources]\norder = nzbindex\n"), 0o600)
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{nil, 2, "nzblnk-turbo test - finds"},
		{[]string{"nzblnk:?t=no-header"}, 1, "missing h="},
		{[]string{"-s", "x", "-d", "soon"}, 2, "unreadable date"},
	} {
		u.lines = nil
		if code := Main(context.Background(), env, tc.args); code != tc.code || !strings.Contains(u.text(), tc.want) {
			t.Errorf("%v: %d %s", tc.args, code, u.text())
		}
	}
}

// fakeSys records what install and uninstall do with the desktop.
type fakeSys struct {
	exe, prev string
	args      []string
	removed   bool
	ours      bool     // links open this program now
	entries   []string // exe of each AddEntries
	unlisted  bool     // RemoveEntries called
	opened    []string // Open: path, with "text:" for a file
	handler   string
}

func (f *fakeSys) sys() System {
	return System{
		Register: func(_ platform.Dirs, exe string, args ...string) (string, error) {
			f.exe, f.args = exe, args
			return "registered " + exe, nil
		},
		Unregister: func(platform.Dirs) (string, error) {
			if f.prev == "" {
				return "", platform.ErrNoPrevious
			}
			return f.prev, nil
		},
		Remove: func(platform.Dirs) error { f.removed = true; return nil },
		Ours:   func(string) bool { return f.ours },
		AddEntries: func(_ platform.Dirs, exe, _ string) (string, error) {
			f.entries = append(f.entries, exe)
			return "entries for " + exe, nil
		},
		RemoveEntries: func() error { f.unlisted = true; return nil },
		Open: func(path string, text bool) error {
			if text {
				path = "text:" + path
			}
			f.opened = append(f.opened, path)
			return nil
		},
		Handler: func() string { return f.handler },
	}
}

// TestOpenAndPaths: --open-config (writing the configuration first), --open-logs, --paths.
func TestOpenAndPaths(t *testing.T) {
	env, u := testEnv(t)
	env.Exe = "/opt/nzblnk-turbo"
	fs := &fakeSys{}
	env.Sys = fs.sys()
	cfg := filepath.Join(env.Dirs.Config, "nzblnk-turbo.conf")

	if code := Main(context.Background(), env, []string{"--paths"}); code != 0 ||
		!strings.Contains(u.text(), cfg+" (not written yet)") || !strings.Contains(u.text(), "nzblnk links:  nothing") {
		t.Fatalf("%d\n%s", code, u.text())
	}
	if code := Main(context.Background(), env, []string{"--open-config"}); code != 0 || len(fs.opened) != 1 || fs.opened[0] != "text:"+cfg {
		t.Fatalf("%d %v\n%s", code, fs.opened, u.text())
	}
	if _, err := os.Stat(cfg); err != nil {
		t.Fatal("configuration not written before opening")
	}
	if code := Main(context.Background(), env, []string{"--open-logs"}); code != 0 || fs.opened[1] != env.Dirs.Logs {
		t.Fatalf("%d %v", code, fs.opened)
	}
	if st, err := os.Stat(env.Dirs.Logs); err != nil || !st.IsDir() {
		t.Fatal("logs folder not made")
	}
	u.lines, fs.handler = nil, "nzblnk-turbo.desktop"
	if Main(context.Background(), env, []string{"--paths"}); strings.Contains(u.text(), "not written") ||
		!strings.Contains(u.text(), "nzblnk links:  nzblnk-turbo.desktop") || !strings.Contains(u.text(), "Program:       /opt/nzblnk-turbo") {
		t.Fatal(u.text())
	}
	// a double click with one of them does not install
	env.Wait, env.Portable = true, true
	fs.exe = ""
	if Main(context.Background(), env, []string{"--paths"}); fs.exe != "" {
		t.Fatal("installed")
	}
}

// TestPortable (Windows): a double click sets the program up in the folder it was unzipped
// to, without asking and without copying it; everything stays in that folder.
func TestPortable(t *testing.T) {
	root := t.TempDir()
	exe := filepath.Join(root, "my tools", "nzblnk-turbo", "nzblnk-turbo.exe")
	os.MkdirAll(filepath.Dir(exe), 0o755)
	os.WriteFile(exe, []byte("program"), 0o755)
	earlier := filepath.Join(root, "AppData", "nzblnk-turbo", "nzblnk-turbo.conf")
	os.MkdirAll(filepath.Dir(earlier), 0o700)
	os.WriteFile(earlier, []byte("# earlier\n[directsearch]\nhost = \"news.example.com\"\n"), 0o600)
	oldCopy := filepath.Join(root, "Local", "Programs", "nzblnk-turbo", "nzblnk-turbo.exe")
	os.MkdirAll(filepath.Dir(oldCopy), 0o755)
	os.WriteFile(oldCopy, []byte("old program"), 0o755)
	u := &recUI{}
	fs := &fakeSys{}
	env := Env{Dirs: platform.PortableDirs(exe), UI: u, Exe: exe, Wait: true, Version: "v9.9.9", Portable: true,
		Earlier: []string{filepath.Join(root, "missing.conf"), earlier}, OldCopy: oldCopy,
		Sleep: func(time.Duration) {}, Sys: fs.sys()}

	if code := Main(context.Background(), env, nil); code != 0 || u.confirmed != 0 {
		t.Fatalf("exit %d, asked %d\n%s", code, u.confirmed, u.text())
	}
	if fs.exe != exe || len(fs.entries) != 1 || fs.entries[0] != exe {
		t.Fatalf("registered %q, entries %v", fs.exe, fs.entries)
	}
	cfg := filepath.Join(filepath.Dir(exe), "nzblnk-turbo.conf")
	if b, _ := os.ReadFile(cfg); !strings.HasPrefix(string(b), "# earlier") {
		t.Fatalf("earlier configuration not taken over: %q\n%s", b, u.text())
	}
	if st, err := os.Stat(filepath.Join(filepath.Dir(exe), "logs")); err != nil || !st.IsDir() {
		t.Fatalf("no logs folder: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(oldCopy)); !os.IsNotExist(err) {
		t.Fatalf("old copy left: %v\n%s", err, u.text())
	}
	if !strings.Contains(u.text(), "All files of nzblnk-turbo stay in "+filepath.Dir(exe)) {
		t.Fatal(u.text())
	}

	// again (moved, or a new version): entries renewed, configuration kept
	u.lines = nil
	if code := Main(context.Background(), env, nil); code != 0 || len(fs.entries) != 2 || !strings.Contains(u.text(), "(kept)") {
		t.Fatalf("%d %v\n%s", code, fs.entries, u.text())
	}

	// uninstall: handler and entries go, the folder stays
	u.lines = nil
	fs.ours = true
	if code := Main(context.Background(), env, []string{"--uninstall"}); code != 0 || !fs.removed || !fs.unlisted ||
		!strings.Contains(u.text(), "Kept: the folder "+filepath.Dir(exe)) {
		t.Fatalf("%d removed %v unlisted %v\n%s", code, fs.removed, fs.unlisted, u.text())
	}
	if _, err := os.Stat(exe); err != nil {
		t.Fatal("program removed")
	}
	if _, err := os.Stat(cfg); err != nil {
		t.Fatal("configuration removed")
	}

	// started straight from the zip file: refused, nothing registered
	zipped := filepath.Join(root, "Temp1_nzblnk-turbo_v9.9.9_windows-amd64.zip", "nzblnk-turbo_v9.9.9_windows-amd64", "nzblnk-turbo.exe")
	os.MkdirAll(filepath.Dir(zipped), 0o755)
	z := env
	z.Exe, z.Dirs, fs.exe = zipped, platform.PortableDirs(zipped), ""
	u.lines = nil
	if code := Main(context.Background(), z, nil); code == 0 || fs.exe != "" || !strings.Contains(u.text(), "Extract all") {
		t.Fatalf("%d %q\n%s", code, fs.exe, u.text())
	}
}

func TestFromZip(t *testing.T) {
	for dir, want := range map[string]bool{
		`C:\Users\a\AppData\Local\Temp\Temp1_nzblnk-turbo_v1.3.0_windows-amd64.zip\nzblnk-turbo_v1.3.0_windows-amd64`: true,
		`C:\Users\a\AppData\Local\Temp\7zO8A1C2B3D`:  true,
		`C:\Users\a\Documents\nzblnk-turbo`:          false,
		`D:\Tools\nzblnk-turbo_v1.3.0_windows-amd64`: false,
		"/home/a/nzblnk-turbo":                       false,
	} {
		if got := fromZip(dir); got != want {
			t.Errorf("%s: %v", dir, got)
		}
	}
}

func TestInstall(t *testing.T) {
	env, u := testEnv(t)
	src := filepath.Join(t.TempDir(), "download", "nzblnk-turbo")
	os.MkdirAll(filepath.Dir(src), 0o755)
	os.WriteFile(src, []byte("program"), 0o755)
	env.Exe, env.InstallPath = src, filepath.Join(t.TempDir(), "bin", "nzblnk-turbo")
	old := filepath.Join(t.TempDir(), "nzb-monkey-go.conf")
	os.WriteFile(old, []byte("[DIRECTSEARCH]\nhost = \"news.example.com\"\n"), 0o600)
	env.OldConfigs = []string{old}
	fs := &fakeSys{prev: "nzblnk.desktop"}
	env.Sys = fs.sys()

	if code := Main(context.Background(), env, []string{"--install", "--debug"}); code != 0 {
		t.Fatalf("exit %d\n%s", code, u.text())
	}
	if b, err := os.ReadFile(env.InstallPath); err != nil || string(b) != "program" {
		t.Fatalf("not copied: %q %v", b, err)
	}
	if st, _ := os.Stat(env.InstallPath); st.Mode().Perm()&0o100 == 0 {
		t.Fatalf("not executable: %v", st.Mode())
	}
	if fs.exe != env.InstallPath || len(fs.args) != 1 || fs.args[0] != "--debug" {
		t.Fatalf("registered %q %v", fs.exe, fs.args)
	}
	cfg := filepath.Join(env.Dirs.Config, "nzblnk-turbo.conf")
	if b, _ := os.ReadFile(cfg); !strings.Contains(string(b), "news.example.com") || !strings.Contains(u.text(), "--uninstall") {
		t.Fatalf("configuration not taken over: %s\n%s", b, u.text())
	}

	// again from the installed place: no copy, the configuration is kept
	u.lines = nil
	env.Exe = env.InstallPath
	if code := Main(context.Background(), env, []string{"--install"}); code != 0 || strings.Contains(u.text(), "Installed:") ||
		!strings.Contains(u.text(), "(kept)") {
		t.Fatalf("%d\n%s", code, u.text())
	}

	// uninstall: the earlier handler comes back, the program goes, the configuration stays
	u.lines = nil
	if code := Main(context.Background(), env, []string{"--uninstall"}); code != 0 || !strings.Contains(u.text(), "nzblnk.desktop again") {
		t.Fatalf("%d\n%s", code, u.text())
	}
	if _, err := os.Stat(env.InstallPath); !os.IsNotExist(err) {
		t.Fatal("program not removed")
	}
	if _, err := os.Stat(cfg); err != nil {
		t.Fatal("configuration removed")
	}
	// macOS: unregistered, but no earlier handler to name
	env2 := env
	env2.Sys.Unregister = func(platform.Dirs) (string, error) { return "", nil }
	u.lines = nil
	if code := Main(context.Background(), env2, []string{"--uninstall"}); code != 0 || !strings.Contains(u.text(), "no longer handled") {
		t.Fatalf("%d\n%s", code, u.text())
	}
	// no earlier handler, links open us: our own entry is removed
	fs.prev, fs.ours = "", true
	if code := Main(context.Background(), env, []string{"--uninstall"}); code != 0 || !fs.removed {
		t.Fatalf("%d removed %v\n%s", code, fs.removed, u.text())
	}
	// no earlier handler, links open another program: left alone
	fs.removed, fs.ours = false, false
	u.lines = nil
	if code := Main(context.Background(), env, []string{"--uninstall"}); code != 0 || fs.removed ||
		!strings.Contains(u.text(), "nothing to undo") {
		t.Fatalf("%d removed %v\n%s", code, fs.removed, u.text())
	}
}

// TestUnregister: --unregister does the same as --uninstall for the handler (restore the
// earlier one, else remove our own entry if links open us), without deleting the program.
func TestUnregister(t *testing.T) {
	env, u := testEnv(t)
	prog := filepath.Join(t.TempDir(), "nzblnk-turbo")
	os.WriteFile(prog, []byte("program"), 0o755)
	env.Exe, env.InstallPath = prog, prog
	for _, tc := range []struct {
		prev    string
		ours    bool
		removed bool
		want    string
	}{
		{"nzblnk.desktop", true, false, "nzblnk.desktop again"},
		{"", true, true, "no longer handled by nzblnk-turbo"},
		{"", false, false, "nothing to undo"},
		{"/Volumes/nzblnk-turbo/nzblnk-turbo.app", true, false, "another copy of nzblnk-turbo"}, // macOS
	} {
		fs := &fakeSys{prev: tc.prev, ours: tc.ours}
		env.Sys = fs.sys()
		u.lines = nil
		if code := Main(context.Background(), env, []string{"--unregister"}); code != 0 || fs.removed != tc.removed ||
			!strings.Contains(u.text(), tc.want) {
			t.Errorf("prev %q ours %v: %d removed %v\n%s", tc.prev, tc.ours, code, fs.removed, u.text())
		}
		if _, err := os.Stat(prog); err != nil {
			t.Fatal("--unregister deleted the program")
		}
	}
}

func TestDoubleClickOffersInstall(t *testing.T) {
	env, u := testEnv(t)
	src := filepath.Join(t.TempDir(), "nzblnk-turbo")
	os.WriteFile(src, []byte("program"), 0o755)
	env.Exe, env.InstallPath, env.Wait = src, filepath.Join(t.TempDir(), "bin", "nzblnk-turbo"), true
	env.Sleep = func(time.Duration) {}
	fs := &fakeSys{}
	env.Sys = fs.sys()
	// declined: only the usage
	if code := Main(context.Background(), env, nil); code != 0 || u.confirmed != 1 || fs.exe != "" {
		t.Fatalf("%d %s", code, u.text())
	}
	// accepted: installed
	u.yes = true
	if code := Main(context.Background(), env, nil); code != 0 || fs.exe != env.InstallPath {
		t.Fatalf("%d %s", code, u.text())
	}
	// installed now: no offer
	u.confirmed = 0
	if Main(context.Background(), env, nil); u.confirmed != 0 {
		t.Fatal("offered again")
	}
}

// TestMainTwoServers: the first server has only part of the post, a further server
// ([directsearch.second]) has all of it and reads only around the files found before.
func TestMainTwoServers(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)
	group := func(files int) testkit.Group {
		return testkit.Group{Name: "alt.binaries.test", First: 1, Last: 50_000, Article: func(n int) testkit.Article {
			a := testkit.DefaultArticle(n)
			a.Date = base.Add(time.Duration(n) * 5 * time.Second)
			if n >= 20_000 && n < 20_000+2*files {
				f := (n-20_000)/2 + 1
				a.Subject = fmt.Sprintf(`Two Post [%d/3] - "t%d.rar" yEnc (%d/2)`, f, f, (n-20_000)%2+1)
				a.MessageID = fmt.Sprintf("<t%d@testkit>", n)
			}
			return a
		}}
	}
	s1 := testkit.Start(t, testkit.Options{User: "firstuser", Pass: "FirstSecret1", Groups: []testkit.Group{group(2)}, MaxConns: 8})
	s2 := testkit.Start(t, testkit.Options{User: "seconduser", Pass: "SecondSecret2", Groups: []testkit.Group{group(3)}, MaxConns: 4})
	h1, p1, _ := strings.Cut(s1.Addr(), ":")
	h2, p2, _ := strings.Cut(s2.Addr(), ":")
	env, u := testEnv(t)
	out := filepath.Join(t.TempDir(), "nzb")
	os.MkdirAll(env.Dirs.Config, 0o700)
	os.WriteFile(filepath.Join(env.Dirs.Config, "nzblnk-turbo.conf"), []byte(fmt.Sprintf(`[general]
success_wait = 0
error_wait = 0
[folder]
path = "%s"
[sources]
order = directsearch, directsearch.second
[directsearch]
host = %s
port = %s
ssl = false
username = firstuser
password = FirstSecret1
connections = 8
hours = 12
forward_hours = 12
[directsearch.second]
host = %s
port = %s
username = seconduser
password = SecondSecret2
connections = 4
`, out, h1, p1, h2, p2)), 0o600)
	date := fmt.Sprint(base.Add(100_000 * time.Second).Unix())
	if code := Main(context.Background(), env, []string{"--debug", "nzblnk:?t=Two&h=Two%20Post&g=a.b.test&d=" + date}); code != 0 {
		t.Fatalf("exit %d\n%s", code, u.text())
	}
	text := u.text()
	for _, want := range []string{"nzblnk-turbo test", "Searching Direct search ...", "Direct search: 2/3 files", "Searching Direct search (second) ...",
		"Direct search (second): 3/3 files", "from Direct search (second)"} {
		if !strings.Contains(text, want) {
			t.Fatalf("%q missing:\n%s", want, text)
		}
	}
	if s2.Count("AUTHINFO") == 0 {
		t.Fatal("second server not used")
	}
	files, _ := filepath.Glob(filepath.Join(out, "*.nzb"))
	if len(files) != 1 {
		t.Fatalf("%v", files)
	}
	if b, _ := os.ReadFile(files[0]); strings.Count(string(b), "<segment ") != 6 {
		t.Fatalf("%s", b)
	}
	logs, _ := filepath.Glob(filepath.Join(env.Dirs.Logs, "*.log"))
	lb, _ := os.ReadFile(logs[0])
	for _, secret := range []string{"firstuser", "FirstSecret1", "seconduser", "SecondSecret2"} {
		if strings.Contains(string(lb), secret) {
			t.Fatalf("%s in the log", secret)
		}
	}
	for _, want := range []string{"Files found before: time window reduced to", "post found after", "source=directsearch.second", "post dated by a source"} {
		if !strings.Contains(string(lb), want) {
			t.Fatalf("%q missing in the log:\n%s", want, lb)
		}
	}

	// --sources tries one server alone, --dry-run keeps the NZB back
	os.RemoveAll(out)
	first := s1.Count("AUTHINFO")
	u.lines = nil
	if code := Main(context.Background(), env, []string{"--sources", "directsearch.second", "--dry-run",
		"-s", "Two Post", "-g", "a.b.test", "-d", date}); code != 0 {
		t.Fatalf("exit %d\n%s", code, u.text())
	}
	if s1.Count("AUTHINFO") != first || strings.Contains(u.text(), "Searching Direct search ...") ||
		!strings.Contains(u.text(), "from Direct search (second) -> not sent (--dry-run)") {
		t.Fatalf("first server used or NZB sent:\n%s", u.text())
	}
	if files, _ := filepath.Glob(filepath.Join(out, "*.nzb")); len(files) != 0 {
		t.Fatalf("dry run saved %v", files)
	}
	if code := Main(context.Background(), env, []string{"--sources", "directsearch.typo", "-s", "x", "-g", "a.b.test"}); code != 1 ||
		!strings.Contains(u.text(), "there is no section [directsearch.typo]") {
		t.Fatalf("exit %d\n%s", code, u.text())
	}
}

// TestMainNZBGet: a search delivered to NZBGet, a fake one or, with
// NZBLNK_NZBGET=host:port:user:password, a real one (read back from its queue).
func TestMainNZBGet(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)
	run := strconv.FormatInt(time.Now().UnixNano(), 36) // NZBGet drops a copy of a queued NZB
	g := testkit.Group{Name: "alt.binaries.test", First: 1, Last: 50_000, Article: func(n int) testkit.Article {
		a := testkit.DefaultArticle(n)
		a.Date = base.Add(time.Duration(n) * 5 * time.Second)
		if n >= 20_000 && n < 20_006 {
			f := (n-20_000)/2 + 1
			a.Subject = fmt.Sprintf(`NG Post [%d/3] - "g%d.rar" yEnc (%d/2)`, f, f, (n-20_000)%2+1)
			a.MessageID = fmt.Sprintf("<g%d.%s@testkit>", n, run)
		}
		return a
	}}
	s := testkit.Start(t, testkit.Options{User: "srvuser", Pass: "SrvSecret42", Groups: []testkit.Group{g}, MaxConns: 8})
	host, port, _ := strings.Cut(s.Addr(), ":")

	ngHost, ngPort, ngUser, ngPass := "", "", "adder", "NgSecret77"
	var got struct{ Params []any }
	if spec := os.Getenv("NZBLNK_NZBGET"); spec != "" {
		f := strings.SplitN(spec, ":", 4)
		ngHost, ngPort, ngUser, ngPass = f[0], f[1], f[2], f[3]
	} else {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if u, p, _ := r.BasicAuth(); u != ngUser || p != ngPass {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			json.NewDecoder(r.Body).Decode(&got)
			fmt.Fprint(w, `{"version":"1.1","result":7}`)
		}))
		defer srv.Close()
		ngHost, ngPort, _ = strings.Cut(strings.TrimPrefix(srv.URL, "http://"), ":")
	}
	env, u := testEnv(t)
	os.MkdirAll(env.Dirs.Config, 0o700)
	os.WriteFile(filepath.Join(env.Dirs.Config, "nzblnk-turbo.conf"), []byte(fmt.Sprintf(`[general]
target = nzbget
success_wait = 0
error_wait = 0
[nzbget]
host = %s
port = %s
username = %s
password = %s
category = nzblnk-e2e
add_paused = true
[sources]
order = directsearch
[directsearch]
host = %s
port = %s
ssl = false
username = srvuser
password = SrvSecret42
connections = 8
hours = 12
forward_hours = 12
`, ngHost, ngPort, ngUser, ngPass, host, port)), 0o600)
	code := Main(context.Background(), env, []string{"--debug",
		"nzblnk:?t=NG%20Title&h=NG%20Post&p=LinkPass88&g=a.b.test&d=" + fmt.Sprint(base.Add(100_000*time.Second).Unix())})
	if code != 0 || !strings.Contains(u.text(), "NZBGet") {
		t.Fatalf("exit %d\n%s", code, u.text())
	}
	logs, _ := filepath.Glob(filepath.Join(env.Dirs.Logs, "*.log"))
	if len(logs) != 1 {
		t.Fatalf("logs %v", logs)
	}
	lb, _ := os.ReadFile(logs[0])
	for _, secret := range []string{ngPass, "LinkPass88", "NG Title"} {
		if strings.Contains(string(lb), secret) {
			t.Fatalf("%s in the log", secret)
		}
	}
	if os.Getenv("NZBLNK_NZBGET") == "" {
		content, _ := base64.StdEncoding.DecodeString(fmt.Sprint(got.Params[1]))
		pp, _ := json.Marshal(got.Params[9])
		if got.Params[0] != "NG Title.nzb" || got.Params[2] != "nzblnk-e2e" || got.Params[5] != true ||
			strings.Count(string(content), "<segment ") != 6 || string(pp) != `{"*unpack:password":"LinkPass88"}` {
			t.Fatalf("%v %s", got.Params, pp)
		}
		return
	}
	// the real one: the post is in the queue, paused, with its password
	req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("http://%s:%s/jsonrpc/listgroups", ngHost, ngPort), nil)
	req.SetBasicAuth(ngUser, ngPass)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var q struct {
		Result []struct {
			NZBName, Category, Status string
			FileCount                 int
			Parameters                []struct{ Name, Value string }
		} `json:"result"`
	}
	json.NewDecoder(resp.Body).Decode(&q)
	for _, e := range q.Result {
		if e.Category != "nzblnk-e2e" || e.NZBName != "NG Title" {
			continue
		}
		pw := ""
		for _, p := range e.Parameters {
			if strings.EqualFold(p.Name, "*unpack:password") { // the NZB's own password meta: *Unpack:Password
				pw = p.Value
			}
		}
		t.Logf("in NZBGet: %q, %d files, %s, password %q", e.NZBName, e.FileCount, e.Status, pw)
		if e.FileCount == 3 && strings.Contains(e.Status, "PAUSED") && pw == "LinkPass88" {
			return
		}
	}
	t.Fatalf("not in the queue as sent: %+v", q.Result)
}

// TestMainCategory: [categories] picks the category by the title, --category overrides
// it; the folder target puts the NZB into a sub-folder of that name.
func TestMainCategory(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)
	g := testkit.Group{Name: "alt.binaries.test", First: 1, Last: 50_000, Article: func(n int) testkit.Article {
		a := testkit.DefaultArticle(n)
		a.Date = base.Add(time.Duration(n) * 5 * time.Second)
		if n >= 20_000 && n < 20_004 {
			f := (n-20_000)/2 + 1
			a.Subject = fmt.Sprintf(`Cat Post [%d/2] - "c%d.rar" yEnc (%d/2)`, f, f, (n-20_000)%2+1)
			a.MessageID = fmt.Sprintf("<c%d@testkit>", n)
		}
		return a
	}}
	s := testkit.Start(t, testkit.Options{User: "srvuser", Pass: "SrvSecret42", Groups: []testkit.Group{g}, MaxConns: 8})
	host, port, _ := strings.Cut(s.Addr(), ":")
	env, u := testEnv(t)
	out := filepath.Join(t.TempDir(), "nzb")
	os.MkdirAll(env.Dirs.Config, 0o700)
	os.WriteFile(filepath.Join(env.Dirs.Config, "nzblnk-turbo.conf"), []byte(fmt.Sprintf(`[general]
target = folder
success_wait = 0
error_wait = 0
[folder]
path = "%s"
category_folder = true
password_in_name = false
[categories]
Series = "s\d+e\d+"
Films = "1080p"
[sources]
order = directsearch
[directsearch]
host = %s
port = %s
ssl = false
username = srvuser
password = SrvSecret42
connections = 8
hours = 12
forward_hours = 12
`, out, host, port)), 0o600)
	link := "nzblnk:?t=A.Film.2026.1080p&h=Cat%20Post&g=a.b.test&d=" + fmt.Sprint(base.Add(100_000*time.Second).Unix())
	for _, tc := range []struct {
		args []string
		dir  string
	}{
		{[]string{link}, "Films"},
		{[]string{"--category", "Other", link}, "Other"},
	} {
		u.lines = nil
		if code := Main(context.Background(), env, tc.args); code != 0 {
			t.Fatalf("%v: exit %d\n%s", tc.args, code, u.text())
		}
		if files, _ := filepath.Glob(filepath.Join(out, tc.dir, "*.nzb")); len(files) != 1 ||
			!strings.Contains(u.text(), "Category: "+tc.dir) {
			t.Fatalf("%v: %v\n%s", tc.args, files, u.text())
		}
	}
	// choose_category: the sub-folders and [categories] are offered, Films preselected
	conf := filepath.Join(env.Dirs.Config, "nzblnk-turbo.conf")
	text, _ := os.ReadFile(conf)
	os.WriteFile(conf, []byte(strings.Replace(string(text), "[general]\n", "[general]\nchoose_category = true\n", 1)), 0o600)
	for _, tc := range []struct {
		choice int
		dir    string
	}{{0, "Films"}, {3, "Other"}, {1, ""}} { // the preset; the second offered (sub-folders, then [categories]); none
		u.lines, u.choice = nil, tc.choice
		if code := Main(context.Background(), env, []string{link}); code != 0 {
			t.Fatalf("choice %d: exit %d\n%s", tc.choice, code, u.text())
		}
		if !strings.Contains(u.text(), "CHOOSE Category? [Films Other Series] none=none (straight into the folder) preset=0") {
			t.Fatalf("offer:\n%s", u.text())
		}
		want := "Category: none (chosen)"
		if tc.dir != "" {
			want = "Category: " + tc.dir + " (chosen)"
		}
		if !strings.Contains(u.text(), want) {
			t.Fatalf("choice %d:\n%s", tc.choice, u.text())
		}
	}
	if files, _ := filepath.Glob(filepath.Join(out, "*.nzb")); len(files) != 1 {
		t.Fatalf("none: %v", files)
	}
	// --category skips the question
	u.lines = nil
	if Main(context.Background(), env, []string{"-c", "Other", link}) != 0 || strings.Contains(u.text(), "CHOOSE") {
		t.Fatalf("-c:\n%s", u.text())
	}
}

// TestIndexView: --index serves the page and opens it.
func TestIndexView(t *testing.T) {
	env, u := testEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := (&fakeSys{}).sys()
	page := make(chan string, 1)
	s.Open = func(url string, _ bool) error {
		go func() {
			defer cancel()
			r, err := http.Get(url)
			if err != nil {
				page <- err.Error()
				return
			}
			defer r.Body.Close()
			b, _ := io.ReadAll(r.Body)
			page <- string(b)
		}()
		return nil
	}
	env.Sys = s
	if code := Main(ctx, env, []string{"--index"}); code != 0 {
		t.Fatalf("%d %s", code, u.text())
	}
	if p := <-page; !strings.Contains(p, "<title>nzblnk GUI</title>") ||
		!strings.Contains(u.text(), "http://127.0.0.1:") {
		t.Fatalf("%.200s\n%s", p, u.text())
	}
}

// TestMainPausesDownloader: with the folder target and a SABnzbd set up beside it that
// downloads from the same server, the direct search pauses it (with a resume time),
// closes its connections, and resumes it at the end.
func TestMainPausesDownloader(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)
	g := testkit.Group{Name: "alt.binaries.test", First: 1, Last: 20_000, Article: func(n int) testkit.Article {
		a := testkit.DefaultArticle(n)
		a.Date = base.Add(time.Duration(n) * 5 * time.Second)
		if n >= 10_000 && n < 10_002 {
			a.Subject = fmt.Sprintf(`Dl Post [1/1] - "d.rar" yEnc (%d/2)`, n-10_000+1)
			a.MessageID = fmt.Sprintf("<d%d@testkit>", n)
		}
		return a
	}}
	s := testkit.Start(t, testkit.Options{Groups: []testkit.Group{g}, MaxConns: 8})
	host, port, _ := strings.Cut(s.Addr(), ":")
	var mu sync.Mutex
	var calls []string
	paused, timed := false, false
	sab := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		q := r.URL.Query()
		switch q.Get("mode") {
		case "queue":
			st := "Downloading"
			if paused {
				st = "Paused"
			}
			json.NewEncoder(w).Encode(map[string]any{"queue": map[string]any{"status": st, "paused": paused,
				"pause_int": map[bool]string{true: "4:59", false: "0"}[timed], "noofslots_total": 1}})
		case "get_config":
			json.NewEncoder(w).Encode(map[string]any{"config": map[string]any{"servers": []map[string]any{
				{"name": "a", "displayname": "A", "host": host}}}})
		case "status":
			json.NewEncoder(w).Encode(map[string]any{"status": map[string]any{"servers": []map[string]any{
				{"servername": "A", "serveractive": true, "serveractiveconn": 6, "servertotalconn": 6}}}})
		default:
			calls = append(calls, q.Get("mode")+" "+q.Get("name"))
			switch q.Get("mode") {
			case "config":
				paused, timed = true, true
			case "resume":
				paused, timed = false, false
			}
			json.NewEncoder(w).Encode(map[string]any{"status": true})
		}
	}))
	defer sab.Close()
	sabHost, sabPort, _ := strings.Cut(strings.TrimPrefix(sab.URL, "http://"), ":")
	env, u := testEnv(t)
	out := filepath.Join(t.TempDir(), "nzb")
	cfg := filepath.Join(env.Dirs.Config, "nzblnk-turbo.conf")
	os.MkdirAll(env.Dirs.Config, 0o700)
	os.WriteFile(cfg, []byte(fmt.Sprintf(`[general]
target = folder
success_wait = 0
error_wait = 0
[folder]
path = "%s"
[sabnzbd]
host = %s
port = %s
api_key = SabKey123
[sources]
order = directsearch
[directsearch]
host = %s
port = %s
ssl = false
connections = 8
`, out, sabHost, sabPort, host, port)), 0o600)
	code := Main(context.Background(), env, []string{"--debug", "-s", "Dl Post", "-g", "a.b.test", "-d", fmt.Sprint(base.Add(50_000 * time.Second).Unix())})
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, u.text())
	}
	mu.Lock()
	got := strings.Join(calls, ",")
	mu.Unlock()
	if got != "config set_pause,disconnect ,resume " {
		t.Fatalf("calls %q\n%s", got, u.text())
	}
	logs, _ := filepath.Glob(filepath.Join(env.Dirs.Logs, "*.log"))
	lb, _ := os.ReadFile(logs[0])
	if !strings.Contains(string(lb), "downloader: paused for the search") || !strings.Contains(string(lb), "downloader: resumed") ||
		strings.Contains(string(lb), "SabKey123") {
		t.Fatalf("log: %s", lb)
	}
	// pause_downloader = false: not paused, the search takes only the connections left
	b, _ := os.ReadFile(cfg)
	os.WriteFile(cfg, []byte(strings.Replace(string(b), "error_wait = 0\n", "error_wait = 0\npause_downloader = false\n", 1)), 0o600)
	mu.Lock()
	calls = nil
	mu.Unlock()
	os.RemoveAll(filepath.Join(env.Dirs.Cache, "tiles"))
	if code := Main(context.Background(), env, []string{"--debug", "-s", "Dl Post", "-g", "a.b.test", "-d", fmt.Sprint(base.Add(50_000 * time.Second).Unix())}); code != 0 {
		t.Fatalf("exit %d\n%s", code, u.text())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 0 {
		t.Fatalf("calls %q", calls)
	}
	logs, _ = filepath.Glob(filepath.Join(env.Dirs.Logs, "*.log"))
	found := false
	for _, l := range logs {
		lb, _ := os.ReadFile(l)
		found = found || strings.Contains(string(lb), "the downloader loads from this provider")
	}
	if !found {
		t.Fatal("no note of the shared connections")
	}
}

// TestInstallOtherHandler: another app holds nzblnk links (macOS): install names it and
// asks; yes makes this program their handler, no keeps the other app and ends with 1.
func TestInstallOtherHandler(t *testing.T) {
	for _, yes := range []bool{true, false} {
		env, u := testEnv(t)
		env.Exe = "/Applications/nzblnk-turbo.app/Contents/Resources/nzblnk-turbo"
		u.yes = yes
		took := ""
		s := (&fakeSys{}).sys()
		s.Register = func(platform.Dirs, string, ...string) (string, error) {
			return "", &platform.OtherHandler{App: "/Users/x/Build/Other Downloader.app", Note: " (the app's starter renewed)"}
		}
		s.TakeOver = func(_ platform.Dirs, exe string) (string, error) {
			took = exe
			return "/Applications/nzblnk-turbo.app", nil
		}
		env.Sys = s
		code := Main(context.Background(), env, []string{"--install"})
		text := u.text()
		if u.confirmed != 1 || !strings.Contains(text, "Other Downloader.app stays installed") {
			t.Fatalf("yes=%v: not asked\n%s", yes, text)
		}
		if yes && (code != 0 || took != env.Exe || !strings.Contains(text, "now open nzblnk-turbo: /Applications/nzblnk-turbo.app (the app's starter renewed)")) {
			t.Fatalf("yes: %d %q\n%s", code, took, text)
		}
		if !yes && (code != 1 || took != "" || !strings.Contains(text, "Kept: nzblnk links still open")) {
			t.Fatalf("no: %d %q\n%s", code, took, text)
		}
	}
}

// TestIndexerNetwork: nzblnk-indexer runs the index with what it brings (env.IndexExtras,
// given the sections only it reads); nzblnk-turbo --index leaves them aside, silently.
func TestIndexerNetwork(t *testing.T) {
	s := testkit.Start(t, testkit.Options{Groups: []testkit.Group{{Name: "alt.binaries.test", First: 1, Last: 100}}, MaxConns: 4})
	host, port, _ := strings.Cut(s.Addr(), ":")
	for _, indexer := range []bool{true, false} {
		env, u := testEnv(t)
		os.MkdirAll(env.Dirs.Config, 0o700)
		os.WriteFile(filepath.Join(env.Dirs.Config, "nzblnk-turbo.conf"), []byte(fmt.Sprintf(`[general]
target = folder
[folder]
path = "%s"
[directsearch]
host = %s
port = %s
ssl = false
connections = 2
[network]
listen = 127.0.0.1:0
key = test-key-of-the-network
`, filepath.ToSlash(t.TempDir()), host, port)), 0o600)
		ctx, cancel := context.WithCancel(context.Background())
		sys := (&fakeSys{}).sys()
		sys.Open = func(string, bool) error { cancel(); return nil }
		env.Sys = sys
		called := false
		if indexer {
			env.IndexExtras = func(_ context.Context, cfg config.Config, _ Env, st *tiles.Store, cr *tiles.Crawler, _ Console) {
				called = st != nil && cr != nil && cfg.Others["network"]["listen"] == "127.0.0.1:0"
			}
		}
		var code int
		if indexer {
			code = IndexerMain(ctx, env, nil)
		} else {
			code = Main(ctx, env, []string{"--index"})
		}
		cancel()
		if code != 0 || called != indexer || strings.Contains(strings.ToLower(u.text()), "network") {
			t.Fatalf("indexer %v: code %d, called %v\n%s", indexer, code, called, u.text())
		}
	}
	env, u := testEnv(t)
	if IndexerMain(context.Background(), env, []string{"--version"}) != 0 || !strings.Contains(u.text(), "nzblnk-indexer test") {
		t.Fatal(u.text())
	}
	if IndexerMain(context.Background(), env, []string{"nzblnk:?h=x"}) != 2 {
		t.Fatal(u.text())
	}
}

// TestIndexHandsOver: nzblnk-turbo --index runs nzblnk-indexer when it lies beside the
// program, with the configuration, port and --debug.
func TestIndexHandsOver(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script stands in for nzblnk-indexer")
	}
	env, u := testEnv(t)
	dir := t.TempDir()
	env.Exe = filepath.Join(dir, "nzblnk-turbo")
	out := filepath.Join(dir, "args")
	os.WriteFile(filepath.Join(dir, "nzblnk-indexer"), []byte("#!/bin/sh\necho \"$@\" > "+out+"\nexit 3\n"), 0o755)
	cfg := filepath.Join(dir, "my.conf")
	if code := Main(context.Background(), env, []string{"--index", "--config", cfg, "--index-port", "8091", "--debug"}); code != 3 {
		t.Fatalf("%d\n%s", code, u.text())
	}
	if b, _ := os.ReadFile(out); string(b) != "--config "+cfg+" --port 8091 --debug\n" {
		t.Fatalf("%q", b)
	}
}

func TestEnoughMissing(t *testing.T) {
	for _, c := range []struct {
		enough, max, want float64
	}{{0.5, 1, 0.5}, {0, 1, 0}, {0.5, 0.2, 0.2 + 1e-9}} {
		if got := enoughMissing(config.Check{EnoughMissingPercent: c.enough, MaxMissingSegmentsPercent: c.max}); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}
