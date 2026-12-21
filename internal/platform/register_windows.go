package platform

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows/registry"
)

const classes = `Software\Classes\` + Scheme

// Register makes exe the handler of nzblnk links (current user) and remembers the earlier
// open command.
func Register(d Dirs, exe string, args ...string) (string, error) {
	prev := ""
	if k, err := registry.OpenKey(registry.CURRENT_USER, classes+`\shell\open\command`, registry.QUERY_VALUE); err == nil {
		prev, _, _ = k.GetStringValue("")
		k.Close()
	}
	cmd := fmt.Sprintf(`"%s"%s "%%1"`, exe, argList(args))
	if prev != cmd {
		if err := savePrevious(d, prev); err != nil {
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

// Unregister restores the earlier open command.
func Unregister(d Dirs) (string, error) {
	prev, err := loadPrevious(d)
	if err != nil {
		return "", err
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, classes+`\shell\open\command`, registry.SET_VALUE)
	if err != nil {
		return "", err
	}
	defer k.Close()
	if err := k.SetStringValue("", prev); err != nil {
		return "", err
	}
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

// Remove deletes the nzblnk keys of the current user when there is no earlier handler to
// restore.
func Remove(d Dirs) error {
	for _, k := range []string{classes + `\shell\open\command`, classes + `\shell\open`, classes + `\shell`,
		classes + `\DefaultIcon`, classes} {
		if err := registry.DeleteKey(registry.CURRENT_USER, k); err != nil && err != registry.ErrNotExist {
			return err
		}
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
		if k, err := registry.OpenKey(registry.CURRENT_USER, classes+`\shell\open\command`, registry.QUERY_VALUE); err == nil {
			prev, _, _ = k.GetStringValue("")
			k.Close()
		}
	}
	return oldNextTo(exeOfCommand(prev), exe)
}
