// Package update replaces the program with the newest release from GitHub: it reads the
// latest release, downloads the archive for this system and SHA256SUMS, checks the sum and
// puts the new program in the place of the running one (Linux and Windows) or the new app
// in the place of the app (macOS, InstallApp).
package update

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// Repo is where the releases are.
const Repo = "baunauhau/nzblnk-turbo"

// API is the GitHub API (a test server in tests).
var API = "https://api.github.com"

// maxSize: no archive or program is larger (the programs are about 10 MB).
const maxSize = 100 << 20

// Release is the latest release.
type Release struct {
	Tag    string `json:"tag_name"`
	URL    string `json:"html_url"`
	Assets []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

func (r Release) asset(name string) string {
	for _, a := range r.Assets {
		if a.Name == name {
			return a.URL
		}
	}
	return ""
}

// Latest reads the latest release.
func Latest(ctx context.Context, c *http.Client) (Release, error) {
	var r Release
	body, err := get(ctx, c, API+"/repos/"+Repo+"/releases/latest", 1<<20)
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return r, fmt.Errorf("the release list: %w", err)
	}
	if r.Tag == "" {
		return r, errors.New("the release list has no version")
	}
	return r, nil
}

// Newer: version a is newer than b (vMAJOR.MINOR.PATCH, a pre-release such as
// v1.2.3-dev.abc comes before v1.2.3; anything else counts as older than every release).
func Newer(a, b string) bool {
	pa, oka := parse(a)
	pb, okb := parse(b)
	if !oka {
		return false
	}
	if !okb {
		return true
	}
	for i := range pa {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	return false
}

// parse gives major, minor, patch and 1 for a release, 0 for a pre-release.
func parse(v string) ([4]int, bool) {
	var out [4]int
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	core, pre, _ := strings.Cut(v, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	if pre == "" {
		out[3] = 1
	}
	return out, true
}

// ArchiveName is the release file for this system ("" = none: macOS gets an app).
func ArchiveName(tag, goos, goarch string) string {
	switch goos {
	case "linux":
		return fmt.Sprintf("nzblnk-turbo_%s_linux-%s.tar.gz", tag, goarch)
	case "windows":
		return fmt.Sprintf("nzblnk-turbo_%s_windows-%s.zip", tag, goarch)
	}
	return ""
}

// Install downloads the release's archive for this system, checks it against SHA256SUMS
// and replaces the program exe with the one in it. On Windows the running program is
// renamed to exe + ".old" first (Windows lets a running program be renamed, not
// overwritten); Cleanup removes it on a later start.
func Install(ctx context.Context, c *http.Client, r Release, exe string) error {
	name := ArchiveName(r.Tag, runtime.GOOS, runtime.GOARCH)
	if name == "" {
		return fmt.Errorf("no update in place on %s: download the new version from %s", runtime.GOOS, r.URL)
	}
	au, su := r.asset(name), r.asset("SHA256SUMS")
	if au == "" || su == "" {
		return fmt.Errorf("the release %s has no %s or no SHA256SUMS", r.Tag, name)
	}
	sums, err := get(ctx, c, su, 1<<20)
	if err != nil {
		return err
	}
	want, err := sumOf(sums, name)
	if err != nil {
		return err
	}
	archive, err := get(ctx, c, au, maxSize)
	if err != nil {
		return err
	}
	if got := sha256.Sum256(archive); hex.EncodeToString(got[:]) != want {
		return fmt.Errorf("%s does not match its checksum: not installed", name)
	}
	prog, err := extract(archive, name)
	if err != nil {
		return err
	}
	return replace(exe, prog)
}

func sumOf(sums []byte, name string) (string, error) {
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name && len(f[0]) == 64 {
			return strings.ToLower(f[0]), nil
		}
	}
	return "", fmt.Errorf("SHA256SUMS has no line for %s", name)
}

// extract takes the program (nzblnk-turbo or nzblnk-turbo.exe, in the archive's folder)
// out of a release archive.
func extract(archive []byte, name string) ([]byte, error) {
	read := func(r io.Reader) ([]byte, error) {
		b, err := io.ReadAll(io.LimitReader(r, maxSize+1))
		if err == nil && len(b) > maxSize {
			err = errors.New("the program in the archive is too large")
		}
		return b, err
	}
	if strings.HasSuffix(name, ".zip") {
		z, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
		if err != nil {
			return nil, err
		}
		for _, f := range z.File {
			if path.Base(f.Name) == "nzblnk-turbo.exe" {
				rc, err := f.Open()
				if err != nil {
					return nil, err
				}
				defer rc.Close()
				return read(rc)
			}
		}
		return nil, fmt.Errorf("%s has no nzblnk-turbo.exe", name)
	}
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil, fmt.Errorf("%s has no nzblnk-turbo", name)
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag == tar.TypeReg && path.Base(h.Name) == "nzblnk-turbo" {
			return read(tr)
		}
	}
}

// replace writes prog next to exe and moves it into its place.
func replace(exe string, prog []byte) error {
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	mode := os.FileMode(0o755)
	if st, err := os.Stat(exe); err == nil {
		mode = st.Mode().Perm() | 0o100
	}
	dir := filepath.Dir(exe)
	tmp, err := os.CreateTemp(dir, ".nzblnk-turbo-update-*")
	if err != nil {
		return fmt.Errorf("cannot write next to the program (%s): %w", dir, err)
	}
	_, err = tmp.Write(prog)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), mode)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if runtime.GOOS == "windows" {
		old := exe + ".old"
		os.Remove(old)
		if err := os.Rename(exe, old); err != nil && !errors.Is(err, os.ErrNotExist) {
			os.Remove(tmp.Name())
			return err
		}
		if err := os.Rename(tmp.Name(), exe); err != nil {
			os.Rename(old, exe)
			os.Remove(tmp.Name())
			return err
		}
		return nil
	}
	if err := os.Rename(tmp.Name(), exe); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}

// Cleanup removes what an update left behind: on Windows the program before (exe +
// ".old"), on macOS an app put aside that could not be removed then (X.app.old).
func Cleanup(exe string) {
	switch runtime.GOOS {
	case "windows":
		os.Remove(exe + ".old")
	case "darwin":
		if app := BundleOf(exe); app != "" {
			removeOld(app + ".old")
		}
	}
}

func get(ctx context.Context, c *http.Client, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "nzblnk-turbo-update")
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", path.Base(url), resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = fmt.Errorf("%s is too large", path.Base(url))
	}
	return b, err
}
