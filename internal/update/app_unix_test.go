//go:build !windows

package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// appRelease serves a release with a macOS app zip whose program prints version; the
// tools of macOS are replaced by Go (unzip) and nothing (signature, LaunchServices).
func appRelease(t *testing.T, tag, version string, badSum bool) {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	w, _ := z.Create("nzblnk-turbo.app/Contents/Info.plist")
	w.Write([]byte("<plist/>"))
	h := &zip.FileHeader{Name: "nzblnk-turbo.app/Contents/Resources/nzblnk-turbo", Method: zip.Deflate}
	h.SetMode(0o755)
	w, _ = z.CreateHeader(h)
	fmt.Fprintf(w, "#!/bin/sh\necho '   nzblnk-turbo %s'\n", version)
	z.Close()
	archive := buf.Bytes()
	sum := sha256.Sum256(archive)
	if badSum {
		sum[0] ^= 1
	}
	name := AppZip(tag)
	sums := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), name)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/" + Repo + "/releases/latest":
			fmt.Fprintf(w, `{"tag_name":%q,"html_url":"%s/rel","assets":[{"name":%q,"browser_download_url":"%s/a"},{"name":"SHA256SUMS","browser_download_url":"%s/s"}]}`,
				tag, srv.URL, name, srv.URL, srv.URL)
		case "/a":
			w.Write(archive)
		case "/s":
			w.Write([]byte(sums))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	oldAPI, oldUnzip, oldCheck, oldReg := API, Unzip, CheckApp, Registered
	API = srv.URL
	Unzip = goUnzip
	CheckApp = func(string) error { return nil }
	t.Cleanup(func() { API, Unzip, CheckApp, Registered = oldAPI, oldUnzip, oldCheck, oldReg })
}

func goUnzip(zf, dir string) error {
	z, err := zip.OpenReader(zf)
	if err != nil {
		return err
	}
	defer z.Close()
	for _, f := range z.File {
		p := filepath.Join(dir, f.Name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		rc, err := f.Open()
		if err != nil {
			return err
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		if err := os.WriteFile(p, b, f.Mode().Perm()); err != nil {
			return err
		}
	}
	return nil
}

// oldApp makes an installed app in a folder of its own and returns it.
func oldApp(t *testing.T) string {
	app := filepath.Join(t.TempDir(), "Applications", "nzblnk-turbo.app")
	res := filepath.Join(app, "Contents", "Resources")
	os.MkdirAll(res, 0o755)
	os.WriteFile(filepath.Join(res, "nzblnk-turbo"), []byte("old program"), 0o755)
	return app
}

func TestBundleOf(t *testing.T) {
	app := oldApp(t)
	if p, err := filepath.EvalSymlinks(app); err == nil {
		app = p // (BundleOf resolves links: macOS's temp folder is behind /var -> /private/var)
	}
	if got := BundleOf(filepath.Join(app, "Contents", "Resources", "nzblnk-turbo")); got != app {
		t.Fatalf("%q", got)
	}
	for _, exe := range []string{"/usr/local/bin/nzblnk-turbo", "/x/Resources/nzblnk-turbo", "/x/y.app/Contents/MacOS/applet"} {
		if got := BundleOf(exe); got != "" {
			t.Fatalf("%s: %q", exe, got)
		}
	}
}

// TestInstallApp: the new app takes the old one's place, the old one is gone, nothing is
// left next to it, and LaunchServices hears of both.
func TestInstallApp(t *testing.T) {
	appRelease(t, "v9.0.0", "v9.0.0", false)
	var reg []string
	Registered = func(app, old string) { reg = append(reg, app, old) }
	app := oldApp(t)
	r, err := Latest(context.Background(), http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	if err := InstallApp(context.Background(), http.DefaultClient, r, app); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(app, "Contents", "Resources", "nzblnk-turbo"))
	if !strings.Contains(string(b), "v9.0.0") {
		t.Fatalf("not replaced: %q", b)
	}
	left, _ := os.ReadDir(filepath.Dir(app))
	if len(left) != 1 || left[0].Name() != "nzblnk-turbo.app" {
		t.Fatalf("left over: %v", left)
	}
	if len(reg) != 2 || reg[0] != app || reg[1] != app+".old" {
		t.Fatalf("registered %v", reg)
	}
	// an app put aside that could not be removed then goes at the next start
	os.MkdirAll(filepath.Join(app+".old", "Contents"), 0o755)
	Cleanup(filepath.Join(app, "Contents", "Resources", "nzblnk-turbo"))
	if _, err := os.Stat(app + ".old"); err == nil && runtimeIsDarwin() {
		t.Fatal("old app not removed at the start")
	}
}

// TestInstallAppRefused: a bad checksum, a program that is not the release's, and a folder
// that may not be written leave the app as it was.
func TestInstallAppRefused(t *testing.T) {
	check := func(name string, app string, wantNotWritable bool) {
		t.Helper()
		r, err := Latest(context.Background(), http.DefaultClient)
		if err != nil {
			t.Fatal(err)
		}
		err = InstallApp(context.Background(), http.DefaultClient, r, app)
		if err == nil || errors.Is(err, ErrNotWritable) != wantNotWritable {
			t.Fatalf("%s: %v", name, err)
		}
		b, _ := os.ReadFile(filepath.Join(app, "Contents", "Resources", "nzblnk-turbo"))
		left, _ := os.ReadDir(filepath.Dir(app))
		if string(b) != "old program" || len(left) != 1 {
			t.Fatalf("%s: app changed: %q, %v", name, b, left)
		}
	}
	appRelease(t, "v9.0.0", "v9.0.0", true)
	check("bad checksum", oldApp(t), false)
	appRelease(t, "v9.0.0", "v8.9.9", false)
	check("other version inside", oldApp(t), false)
	if os.Getuid() != 0 {
		appRelease(t, "v9.0.0", "v9.0.0", false)
		app := oldApp(t)
		os.Chmod(filepath.Dir(app), 0o555)
		t.Cleanup(func() { os.Chmod(filepath.Dir(app), 0o755) })
		check("folder not writable", app, true)
	}
}
