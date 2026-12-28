package platform

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegisterLinux(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	d := Dirs{Config: filepath.Join(t.TempDir(), "cfg")}
	current := "nzblnk.desktop"
	updates := 0
	updateDB = func(apps string) {
		if apps != filepath.Join(data, "applications") {
			t.Errorf("update in %s", apps)
		}
		updates++
	}
	xdgMime = func(args ...string) (string, error) {
		switch args[0] {
		case "query":
			return current, nil
		case "default":
			current = args[1]
		}
		return "", nil
	}
	if _, err := Unregister(d); !errors.Is(err, ErrNoPrevious) {
		t.Fatalf("unregister before register: %v", err)
	}
	msg, err := Register(d, `/opt/my dir/nzblnk-turbo`)
	if err != nil || current != desktopName || !strings.Contains(msg, "nzblnk.desktop") {
		t.Fatalf("%q %v %s", msg, err, current)
	}
	b, _ := os.ReadFile(filepath.Join(data, "applications", desktopName))
	if !strings.Contains(string(b), `Exec="/opt/my dir/nzblnk-turbo" %u`) || !strings.Contains(string(b), "x-scheme-handler/nzblnk;") {
		t.Fatalf("%s", b)
	}
	// registering again keeps the first earlier handler, and names it
	if msg, err := Register(d, "/x", "--debug"); err != nil || !strings.Contains(msg, "(earlier handler: nzblnk.desktop)") {
		t.Fatalf("%q %v", msg, err)
	}
	if b, _ := os.ReadFile(filepath.Join(data, "applications", desktopName)); !strings.Contains(string(b), `Exec="/x" --debug %u`) {
		t.Fatalf("%s", b)
	}
	prev, err := Unregister(d)
	if updates != 3 {
		t.Errorf("mimeinfo.cache updated %d times, want 3", updates)
	}
	if err != nil || prev != "nzblnk.desktop" || current != "nzblnk.desktop" {
		t.Fatalf("%q %v %s", prev, err, current)
	}
	if _, err := os.Stat(filepath.Join(data, "applications", desktopName)); !os.IsNotExist(err) {
		t.Fatal("desktop file left")
	}
	xdgMime = func(args ...string) (string, error) { return "", errors.New("no xdg-mime") }
	if _, err := Register(d, "/x"); err == nil {
		t.Fatal("xdg-mime error ignored")
	}
}

func TestUserDirs(t *testing.T) {
	d, err := UserDirs()
	if err != nil || !strings.HasSuffix(d.Config, "nzblnk-turbo") || !strings.HasSuffix(d.Logs, filepath.Join("nzblnk-turbo", "logs")) {
		t.Fatalf("%+v %v", d, err)
	}
}

func TestOldConfigs(t *testing.T) {
	for cmd, want := range map[string]string{
		`"C:\Program Files\nzb monkey\nzb-monkey-go.exe" "%1"`: `C:\Program Files\nzb monkey\nzb-monkey-go.exe`,
		`/usr/bin/nzb-monkey-go %u`:                            `/usr/bin/nzb-monkey-go`,
		`"unterminated`:                                        "",
		`plain`:                                                "plain",
	} {
		if got := exeOfCommand(cmd); got != want {
			t.Errorf("%q: %q", cmd, got)
		}
	}
	got := OldConfigs(Dirs{}, "/opt/x/nzblnk-turbo")
	if len(got) != 2 || !strings.HasSuffix(got[0], filepath.Join(".config", "nzb-monkey-go.conf")) || got[1] != "/opt/x/config.txt" {
		t.Fatalf("%v", got)
	}
}

func TestTranslocated(t *testing.T) {
	if !translocated("/private/var/folders/w6/x/T/AppTranslocation/C84E/d/nzblnk-turbo.app") || translocated("/Applications/nzblnk-turbo.app") {
		t.Fatal("translocation not told apart")
	}
}

// TestOurs: links open this program only when its desktop entry is the default.
func TestOurs(t *testing.T) {
	saved := xdgMime
	defer func() { xdgMime = saved }()
	for cur, want := range map[string]bool{desktopName: true, "nzblnk.desktop": false, "": false} {
		cur := cur
		xdgMime = func(args ...string) (string, error) { return cur, nil }
		if got := Ours("/any/nzblnk-turbo"); got != want {
			t.Errorf("default %q: Ours %v", cur, got)
		}
	}
}

func TestPortableDirs(t *testing.T) {
	d := PortableDirs("/x/nzblnk-turbo/nzblnk-turbo.exe")
	if d.Config != "/x/nzblnk-turbo" || d.Cache != "/x/nzblnk-turbo/cache" || d.Logs != "/x/nzblnk-turbo/logs" {
		t.Fatalf("%+v", d)
	}
	if ShortVersion("v1.3.0") != "1.3.0" || ShortVersion("dev") != "dev" {
		t.Fatal(ShortVersion("v1.3.0"))
	}
}

func TestMenuEntriesLinux(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	updateDB = func(string) {}
	if _, err := AddEntries(Dirs{}, `/home/a/.local/bin/nzblnk-turbo`, "v1"); err != nil {
		t.Fatal(err)
	}
	apps := filepath.Join(data, "applications")
	b, _ := os.ReadFile(filepath.Join(apps, "nzblnk-turbo-config.desktop"))
	if !strings.Contains(string(b), `Exec="/home/a/.local/bin/nzblnk-turbo" --open-config`) || !strings.Contains(string(b), "Terminal=false") {
		t.Fatalf("%s", b)
	}
	b, _ = os.ReadFile(filepath.Join(apps, "nzblnk-turbo-uninstall.desktop"))
	if !strings.Contains(string(b), "--uninstall") || !strings.Contains(string(b), "Terminal=true") {
		t.Fatalf("%s", b)
	}
	os.WriteFile(filepath.Join(apps, desktopName), []byte("handler"), 0o644)
	if err := RemoveEntries(); err != nil {
		t.Fatal(err)
	}
	left, _ := filepath.Glob(filepath.Join(apps, "*"))
	if len(left) != 1 || filepath.Base(left[0]) != desktopName {
		t.Fatalf("left: %v", left) // the link handler is Remove's business
	}
}

func TestAppCopies(t *testing.T) {
	dump := `bundle id:                  1234
path:                       /Applications/nzblnk-turbo.app (0x3350)
name:                       nzblnk-turbo
path:                       /Volumes/nzblnk-turbo/nzblnk-turbo.app (0x31e0)
path:                       /Applications/Other.app (0x1)
path:                       /Applications/nzblnk-turbo.app (0x3350)
path:                       /Users/a/My Apps/nzblnk-turbo.app
`
	got := AppCopies(dump)
	if strings.Join(got, "|") != "/Applications/nzblnk-turbo.app|/Volumes/nzblnk-turbo/nzblnk-turbo.app|/Users/a/My Apps/nzblnk-turbo.app" {
		t.Fatalf("%q", got)
	}
}

// TestRenameEntries: the entry "nzblnk-turbo index" of an earlier version becomes
// "nzblnk-turbo open GUI" in place, keeping the program it starts; a second run finds
// nothing to rename.
func TestRenameEntries(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	updateDB = func(string) {}
	apps := filepath.Join(data, "applications")
	os.MkdirAll(apps, 0o755)
	old := "[Desktop Entry]\nType=Application\nName=nzblnk-turbo index\nComment=The local index\nExec=\"/opt/my place/nzblnk-turbo\" --index\nTerminal=true\n"
	os.WriteFile(filepath.Join(apps, oldGUIFile), []byte(old), 0o644)
	if ok, err := RenameEntries(); !ok || err != nil {
		t.Fatalf("rename: %v %v", ok, err)
	}
	b, err := os.ReadFile(filepath.Join(apps, guiFile))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.Contains(s, "Name="+guiName+"\n") || !strings.Contains(s, `Exec="/opt/my place/nzblnk-turbo" --index`) || strings.Contains(s, "The local index\n") {
		t.Fatalf("renamed entry:\n%s", s)
	}
	if _, err := os.Stat(filepath.Join(apps, oldGUIFile)); err == nil {
		t.Fatal("the old entry is still there")
	}
	if ok, err := RenameEntries(); ok || err != nil {
		t.Fatalf("second run: %v %v", ok, err)
	}
}
