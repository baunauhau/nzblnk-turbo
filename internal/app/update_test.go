package app

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/baunauhau/nzblnk-turbo/internal/update"
)

// TestMainUpdate: --update replaces the program with a newer release, and leaves it alone
// when it is the newest already.
func TestMainUpdate(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the archive here is the Linux one")
	}
	tag := "v9.0.0"
	name := update.ArchiveName(tag, runtime.GOOS, runtime.GOARCH)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	prog := []byte("new program")
	tw.WriteHeader(&tar.Header{Name: strings.TrimSuffix(name, ".tar.gz") + "/nzblnk-turbo", Mode: 0o755, Size: int64(len(prog)), Typeflag: tar.TypeReg})
	tw.Write(prog)
	tw.Close()
	gz.Close()
	sum := sha256.Sum256(buf.Bytes())
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/" + update.Repo + "/releases/latest":
			fmt.Fprintf(w, `{"tag_name":%q,"html_url":"%s/rel","assets":[{"name":%q,"browser_download_url":"%s/a"},{"name":"SHA256SUMS","browser_download_url":"%s/s"}]}`,
				tag, srv.URL, name, srv.URL, srv.URL)
		case "/a":
			w.Write(buf.Bytes())
		case "/s":
			fmt.Fprintf(w, "%s  %s\n", hex.EncodeToString(sum[:]), name)
		}
	}))
	defer srv.Close()
	old := update.API
	update.API = srv.URL
	defer func() { update.API = old }()

	env, u := testEnv(t)
	env.Exe = filepath.Join(t.TempDir(), "nzblnk-turbo")
	os.WriteFile(env.Exe, []byte("old program"), 0o755)
	env.Version = "v9.0.0"
	if code := Main(context.Background(), env, []string{"--update"}); code != 0 || !strings.Contains(u.text(), "up to date") {
		t.Fatalf("same version: %d %s", code, u.text())
	}
	env.Version, u.yes, u.lines = "v1.10.2-dev.abc", true, nil
	if code := Main(context.Background(), env, []string{"--update"}); code != 0 || !strings.Contains(u.text(), "Updated to v9.0.0") {
		t.Fatalf("update: %d %s", code, u.text())
	}
	if b, _ := os.ReadFile(env.Exe); string(b) != "new program" {
		t.Fatalf("program: %q", b)
	}
}
