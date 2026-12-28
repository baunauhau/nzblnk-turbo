package platform

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const classes = `Software\Classes\` + Scheme

// value reads a string value of a key of the current user ("" if there is none).
func value(path, name string) string {
	k, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, _ := k.GetStringValue(name)
	return v
}

// Register makes exe the handler of nzblnk links (current user) and remembers the earlier
// open command and icon (state file: the command, then the icon on a second line).
func Register(d Dirs, exe string, args ...string) (string, error) {
	takeOverState(d, exe)
	prev := value(classes+`\shell\open\command`, "")
	cmd := fmt.Sprintf(`"%s"%s "%%1"`, exe, argList(args))
	// an earlier command of this program (registered from another place) is not saved: it
	// would come back on --unregister
	if prev != cmd && prev != "" && !strings.EqualFold(filepath.Base(exeOfCommand(prev)), "nzblnk-turbo.exe") {
		state := prev
		if icon := value(classes+`\DefaultIcon`, ""); icon != "" {
			state += "\n" + icon
		}
		if err := savePrevious(d, state); err != nil {
			return "", err
		}
	}
	set := func(path, name, value string) error {
		k, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE)
		if err != nil {
			return err
		}
		defer k.Close()
		return k.SetStringValue(name, value)
	}
	for _, v := range [][3]string{
		{classes, "", "URL:NZBLNK"},
		{classes, "URL Protocol", ""},
		{classes + `\DefaultIcon`, "", exe + ",0"},
		{classes + `\shell\open\command`, "", cmd},
	} {
		if err := set(v[0], v[1], v[2]); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf(`HKEY_CURRENT_USER\%s (earlier command: %s)`, classes, orNone(prev)), nil
}

// Handler is the command that opens nzblnk links now ("" if none).
func Handler() string { return value(classes+`\shell\open\command`, "") }

// Ours: the open command of nzblnk links starts this program (the running one, or
// nzblnk-turbo.exe wherever it was installed).
func Ours(exe string) bool {
	cur := exeOfCommand(value(classes+`\shell\open\command`, ""))
	return cur != "" && (strings.EqualFold(cur, exe) || strings.EqualFold(filepath.Base(cur), "nzblnk-turbo.exe"))
}

// Unregister restores the earlier open command and icon, then forgets them.
func Unregister(d Dirs) (string, error) {
	state, err := loadPrevious(d)
	if err != nil {
		return "", err
	}
	prev, icon, _ := strings.Cut(state, "\n")
	set := func(path, v string) error {
		k, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE)
		if err != nil {
			return err
		}
		defer k.Close()
		return k.SetStringValue("", v)
	}
	if err := set(classes+`\shell\open\command`, prev); err != nil {
		return "", err
	}
	if icon = strings.TrimSpace(icon); icon != "" {
		if err := set(classes+`\DefaultIcon`, icon); err != nil {
			return "", err
		}
	}
	os.Remove(statePath(d))
	return prev, nil
}

// Portable: like nzb-monkey-go, the program stays in the folder the user unzipped it to
// and keeps all its files there; a double click sets it up in that place.
const Portable = true

// ProgramDirs are the folders of the program at exe: its own folder (PortableDirs).
func ProgramDirs(exe string) (Dirs, error) {
	if exe == "" {
		return UserDirs()
	}
	return PortableDirs(exe), nil
}

// InstallPath: the program is not copied anywhere, it stays where it is.
func InstallPath() (string, error) { return "", nil }

// oldDirs: up to 1.2 the program was copied to %LOCALAPPDATA%\Programs\nzblnk-turbo and
// kept its configuration in %AppData%\nzblnk-turbo.
func oldDirs() (program, config string) {
	if l := os.Getenv("LOCALAPPDATA"); l != "" {
		program = filepath.Join(l, "Programs", "nzblnk-turbo", "nzblnk-turbo.exe")
	}
	if a := os.Getenv("APPDATA"); a != "" {
		config = filepath.Join(a, "nzblnk-turbo")
	}
	return program, config
}

// earlierFolders: the folder of the nzblnk-turbo that links open now (an earlier version
// unzipped elsewhere), then the configuration folder of versions up to 1.2.
func earlierFolders(exe string) []string {
	var out []string
	if cur := exeOfCommand(value(classes+`\shell\open\command`, "")); strings.EqualFold(filepath.Base(cur), "nzblnk-turbo.exe") &&
		!strings.EqualFold(filepath.Dir(cur), filepath.Dir(exe)) {
		out = append(out, filepath.Dir(cur))
	}
	if _, cfg := oldDirs(); cfg != "" {
		out = append(out, cfg)
	}
	return out
}

// Earlier is what an earlier nzblnk-turbo left: its configurations, to take over as they
// are, and the copy versions up to 1.2 installed (removed by --install).
func Earlier(d Dirs, exe string) (configs []string, copy string) {
	for _, f := range earlierFolders(exe) {
		configs = append(configs, filepath.Join(f, "nzblnk-turbo.conf"))
	}
	if prog, _ := oldDirs(); prog != "" && !strings.EqualFold(prog, exe) {
		copy = prog
	}
	return configs, copy
}

// takeOverState: the earlier handler an earlier nzblnk-turbo remembered comes along, so
// --uninstall can still bring it back.
func takeOverState(d Dirs, exe string) {
	if _, err := os.Stat(statePath(d)); err == nil {
		return
	}
	for _, f := range earlierFolders(exe) {
		if b, err := os.ReadFile(filepath.Join(f, "previous-handler.txt")); err == nil && strings.TrimSpace(string(b)) != "" {
			_ = savePrevious(d, string(b))
			return
		}
	}
}

const uninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\nzblnk-turbo`

// shortcut is one Start menu entry (written by PowerShell, see AddEntries).
type shortcut struct{ Path, Target, Args, Dir, Icon, Desc string }

// menuDir is the Start menu folder of this program (current user).
func menuDir() (string, error) {
	p, err := windows.KnownFolderPath(windows.FOLDERID_Programs, 0)
	if err != nil {
		a := os.Getenv("APPDATA")
		if a == "" {
			return "", err
		}
		p = filepath.Join(a, "Microsoft", "Windows", "Start Menu", "Programs")
	}
	return filepath.Join(p, "nzblnk-turbo"), nil
}

func menuEntries(m string, d Dirs, exe string) []shortcut {
	notepad := "notepad.exe"
	if r := os.Getenv("SystemRoot"); r != "" {
		notepad = filepath.Join(r, "System32", "notepad.exe")
	}
	return []shortcut{
		{filepath.Join(m, "nzblnk-turbo config.lnk"), notepad, `"` + filepath.Join(d.Config, "nzblnk-turbo.conf") + `"`,
			d.Config, "", "The configuration of nzblnk-turbo"},
		{filepath.Join(m, "nzblnk-turbo logs.lnk"), d.Logs, "", "", "", "The debug logs of nzblnk-turbo"},
		{filepath.Join(m, guiLink), exe, "--index", filepath.Dir(exe), exe + ",0",
			"nzblnk GUI in the browser: the local index, its jobs and the settings; closing its window ends it"},
		{filepath.Join(m, "nzblnk-turbo update.lnk"), exe, "--update", filepath.Dir(exe), exe + ",0",
			"Download the newest version of nzblnk-turbo and put it in place"},
		{filepath.Join(m, "nzblnk-turbo uninstall.lnk"), exe, "--uninstall", filepath.Dir(exe), exe + ",0",
			"Stop handling nzblnk links and remove these entries; the folder stays"},
	}
}

// the shortcut of the page (nzblnk GUI); up to 1.15 it was "nzblnk-turbo index"
const (
	guiLink    = "nzblnk-turbo open GUI.lnk"
	oldGUILink = "nzblnk-turbo index.lnk"
)

// oldShortcuts: the names of 1.3, 1.4 and up to 1.15, removed when the entries are written
// again.
var oldShortcuts = []string{"nzblnk-turbo settings.lnk", "Uninstall nzblnk-turbo.lnk", oldGUILink}

// RenameEntries gives the shortcuts of an earlier version their new names in place (they
// keep the program they start): "nzblnk-turbo index" becomes "nzblnk-turbo open GUI".
// It reports whether it renamed one.
func RenameEntries() (bool, error) {
	m, err := menuDir()
	if err != nil {
		return false, err
	}
	old := filepath.Join(m, oldGUILink)
	if _, err := os.Stat(old); err != nil {
		return false, nil
	}
	if err := os.Rename(old, filepath.Join(m, guiLink)); err != nil {
		return false, err
	}
	return true, nil
}

// shortcutScript writes the shortcuts given as JSON in NZBLNK_SHORTCUTS. The list goes
// into a variable first: Windows PowerShell 5.1 hands a JSON array on as one object, and
// $x.Path would then be all paths in one string ("path too long"). Errors are written as
// plain text (no progress records, no CLIXML).
const shortcutScript = `$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
try {
  $list = ConvertFrom-Json $env:NZBLNK_SHORTCUTS
  $w = New-Object -ComObject WScript.Shell
  foreach ($x in $list) {
    $s = $w.CreateShortcut([string]$x.Path)
    $s.TargetPath = $x.Target
    $s.Arguments = $x.Args
    if ($x.Dir) { $s.WorkingDirectory = $x.Dir }
    if ($x.Icon) { $s.IconLocation = $x.Icon }
    $s.Description = $x.Desc
    $s.Save()
  }
} catch {
  [Console]::Error.WriteLine($_.Exception.Message)
  exit 1
}`

// AddEntries puts the program into the Start menu (config, logs, uninstall) and into
// the installed apps of Windows (current user, no administrator rights), for exe where it
// is now; a second call updates them (new place, new version).
func AddEntries(d Dirs, exe, version string) (string, error) {
	var errs []string
	m, err := menuDir()
	if err == nil {
		err = os.MkdirAll(m, 0o755)
	}
	if err == nil {
		for _, f := range oldShortcuts {
			os.Remove(filepath.Join(m, f))
		}
	}
	if err == nil {
		var js []byte
		if js, err = json.Marshal(menuEntries(m, d, exe)); err == nil {
			ps := "powershell.exe"
			if r := os.Getenv("SystemRoot"); r != "" {
				ps = filepath.Join(r, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
			}
			u := utf16.Encode([]rune(shortcutScript))
			b := make([]byte, 2*len(u))
			for i, c := range u {
				b[2*i], b[2*i+1] = byte(c), byte(c>>8)
			}
			cmd := exec.Command(ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-OutputFormat", "Text",
				"-EncodedCommand", base64.StdEncoding.EncodeToString(b))
			cmd.Env = append(os.Environ(), "NZBLNK_SHORTCUTS="+string(js))
			if out, perr := cmd.CombinedOutput(); perr != nil {
				err = fmt.Errorf("%v: %s", perr, strings.TrimSpace(string(out)))
			}
		}
	}
	if err != nil {
		errs = append(errs, "Start menu: "+err.Error())
	}
	if err := addUninstallEntry(exe, version); err != nil {
		errs = append(errs, "installed apps: "+err.Error())
	}
	if len(errs) > 0 {
		return "", errors.New(strings.Join(errs, "; "))
	}
	return `Start menu: nzblnk-turbo config, nzblnk-turbo logs, nzblnk-turbo open GUI, nzblnk-turbo update, nzblnk-turbo uninstall; listed under Installed apps`, nil
}

func addUninstallEntry(exe, version string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, uninstallKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	size := uint32(0)
	if st, err := os.Stat(exe); err == nil {
		size = uint32(st.Size() / 1024)
	}
	for _, v := range [][2]string{
		{"DisplayName", "nzblnk-turbo"},
		{"DisplayVersion", ShortVersion(version)},
		{"Publisher", "baunauhau"},
		{"DisplayIcon", exe + ",0"},
		{"InstallLocation", filepath.Dir(exe)},
		{"UninstallString", `"` + exe + `" --uninstall`},
		{"URLInfoAbout", "https://github.com/baunauhau/nzblnk-turbo"},
		{"InstallDate", time.Now().Format("20060102")},
	} {
		if err := k.SetStringValue(v[0], v[1]); err != nil {
			return err
		}
	}
	for name, v := range map[string]uint32{"NoModify": 1, "NoRepair": 1, "EstimatedSize": size} {
		if err := k.SetDWordValue(name, v); err != nil {
			return err
		}
	}
	return nil
}

// Open shows a file in Notepad (text) or a folder in Explorer.
func Open(path string, text bool) error {
	if text {
		notepad := "notepad.exe"
		if r := os.Getenv("SystemRoot"); r != "" {
			notepad = filepath.Join(r, "System32", "notepad.exe")
		}
		return exec.Command(notepad, path).Start()
	}
	return exec.Command("explorer.exe", path).Start()
}

// RemoveEntries takes the program out of the Start menu and the installed apps.
func RemoveEntries() error {
	var errs []string
	if m, err := menuDir(); err == nil {
		for _, s := range menuEntries(m, Dirs{}, "") {
			if err := os.Remove(s.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err.Error())
			}
		}
		for _, f := range oldShortcuts {
			os.Remove(filepath.Join(m, f))
		}
		os.Remove(m) // only if empty
	}
	if err := registry.DeleteKey(registry.CURRENT_USER, uninstallKey); err != nil && err != registry.ErrNotExist {
		errs = append(errs, err.Error())
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// Remove deletes the nzblnk keys this program wrote (current user) when there is no
// earlier handler to restore. Keys of other programs below them stay: a key that still
// has sub-keys keeps them, only this program's values are removed from it.
func Remove(d Dirs) error {
	for _, path := range []string{classes + `\shell\open\command`, classes + `\shell\open`, classes + `\shell`,
		classes + `\DefaultIcon`, classes} {
		err := registry.DeleteKey(registry.CURRENT_USER, path)
		if err == nil || err == registry.ErrNotExist {
			continue
		}
		k, oerr := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE|registry.SET_VALUE|registry.ENUMERATE_SUB_KEYS)
		if oerr != nil {
			return err
		}
		subs, _ := k.ReadSubKeyNames(-1)
		if len(subs) == 0 {
			k.Close()
			return err // not in use by anyone else, yet not deletable: report it
		}
		for _, name := range []string{"", "URL Protocol"} {
			if derr := k.DeleteValue(name); derr != nil && derr != registry.ErrNotExist {
				k.Close()
				return derr
			}
		}
		k.Close()
	}
	return nil
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// OldConfigs are the places of an nzb-monkey-go configuration to take over: config.txt next
// to the program of the earlier nzblnk handler, and next to this program.
func OldConfigs(d Dirs, exe string) []string {
	prev, err := loadPrevious(d)
	if err != nil {
		prev = value(classes+`\shell\open\command`, "")
	}
	prev, _, _ = strings.Cut(prev, "\n") // the command; an icon may follow
	return oldNextTo(exeOfCommand(prev), exe)
}

// TakeOver is needed on macOS only (another app holding nzblnk links).
func TakeOver(d Dirs, exe string) (string, error) { return Register(d, exe) }
