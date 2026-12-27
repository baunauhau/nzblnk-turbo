package config

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// windowNote marks a configuration whose old default window was changed (once only: a
// user who sets 72 again keeps it).
const windowNote = "; the search window of 72/72 hours (the default up to 1.10.0) became 30/12 with 1.11.1"

var (
	reSection = regexp.MustCompile(`^\s*\[\s*([^\]]+?)\s*\]`)
	reHours   = regexp.MustCompile(`^(\s*hours\s*=\s*)72(\s*)$`)
	reForward = regexp.MustCompile(`^(\s*forward_hours\s*=\s*)72(\s*)$`)
)

// UpgradeWindow changes the old default search window in the file at path: in
// [directsearch] and every [directsearch.<name>], hours = 72 becomes 30 and
// forward_hours = 72 becomes 12, with a note above the first change; every other line
// stays as it is. It does nothing if the note is there already. It says whether it
// changed the file.
func UpgradeWindow(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	text := string(data)
	if strings.Contains(text, windowNote) {
		return false, nil
	}
	nl := "\n"
	if strings.Contains(text, "\r\n") {
		nl = "\r\n"
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var out []string
	sec, changed := "", false
	for _, l := range lines {
		if m := reSection.FindStringSubmatch(l); m != nil {
			sec = strings.ToLower(m[1])
		}
		server := sec == "directsearch" || strings.HasPrefix(sec, ServerPrefix)
		repl := ""
		switch {
		case server && reHours.MatchString(l):
			repl = reHours.ReplaceAllString(l, "${1}30${2}")
		case server && reForward.MatchString(l):
			repl = reForward.ReplaceAllString(l, "${1}12${2}")
		}
		if repl == "" {
			out = append(out, l)
			continue
		}
		if !changed {
			out = append(out, windowNote)
			changed = true
		}
		out = append(out, repl)
	}
	if !changed {
		return false, nil
	}
	mode := os.FileMode(0o600)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".nzblnk-turbo-conf-*")
	if err != nil {
		return false, err
	}
	_, err = tmp.WriteString(strings.Join(out, nl))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), mode)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return false, err
	}
	return true, nil
}
