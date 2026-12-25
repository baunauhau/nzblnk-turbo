package platform

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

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

// InstallPath is where --install puts the program:
// %LOCALAPPDATA%\Programs\nzblnk-turbo\nzblnk-turbo.exe.
func InstallPath() (string, error) {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		d, err := os.UserCacheDir() // LOCALAPPDATA as well
		if err != nil {
			return "", err
		}
		base = d
	}
	return filepath.Join(base, "Programs", "nzblnk-turbo", "nzblnk-turbo.exe"), nil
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
