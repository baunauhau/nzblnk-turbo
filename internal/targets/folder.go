package targets

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// Folder saves the NZB as a file.
type Folder struct {
	Path           string
	CategoryFolder bool // a sub-folder per category
	// PasswordInName appends {{password}} to the file name, as SABnzbd and NZBGet read it
	PasswordInName bool
}

func (f Folder) Name() string { return "folder" }

// Send writes <title>{{password}}.nzb; an existing file gets a number appended.
func (f Folder) Send(_ context.Context, nzb []byte, m Meta) (string, error) {
	dir := f.Path
	if f.CategoryFolder && m.Category != "" {
		dir = filepath.Join(dir, FileName(m.Category, 100))
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := FileName(m.Title, 200)
	if f.PasswordInName && m.Password != "" {
		if FileName(m.Password, 200) == m.Password {
			name += "{{" + m.Password + "}}"
		} else {
			return f.write(dir, name, nzb, fmt.Errorf("the password contains characters a file name cannot hold: not added to the name"))
		}
	}
	return f.write(dir, name, nzb, nil)
}

func (f Folder) write(dir, name string, nzb []byte, warn error) (string, error) {
	for i := 1; ; i++ {
		p := filepath.Join(dir, name+".nzb")
		if i > 1 {
			p = filepath.Join(dir, name+" ("+strconv.Itoa(i)+").nzb")
		}
		fh, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if os.IsExist(err) && i < 1000 {
			continue
		}
		if err != nil {
			return "", err
		}
		if _, err := fh.Write(nzb); err != nil {
			fh.Close()
			os.Remove(p)
			return "", err
		}
		if err := fh.Close(); err != nil {
			return "", err
		}
		return p, warn
	}
}
