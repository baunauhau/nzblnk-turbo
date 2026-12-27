package update

import (
	"archive/tar"
	"archive/zip"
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
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"v1.10.2", "v1.10.1", true},
		{"v1.10.1", "v1.10.1", false},
		{"v1.9.9", "v1.10.0", false},
		{"v2.0.0", "v1.99.99", true},
		{"v1.10.2", "v1.10.2-dev.a724dec", true}, // a release after its pre-release
		{"v1.10.1", "v1.10.2-dev.a724dec", false},
		{"v1.10.1", "dev", true}, // a build without a version
		{"junk", "v1.0.0", false},
	} {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%s, %s) = %v", c.a, c.b, got)
		}
	}
}

// release serves a fake latest release with the archive for this system holding prog;
// badSum breaks its checksum.
func release(t *testing.T, tag string, prog []byte, badSum bool) {
	name := ArchiveName(tag, runtime.GOOS, runtime.GOARCH)
	if name == "" {
		t.Skip("no update in place on " + runtime.GOOS)
	}
	dir := strings.TrimSuffix(strings.TrimSuffix(name, ".tar.gz"), ".zip")
	var buf bytes.Buffer
	if strings.HasSuffix(name, ".zip") {
		z := zip.NewWriter(&buf)
		w, _ := z.Create(dir + "/LICENSE")
		w.Write([]byte("license"))
		w, _ = z.Create(dir + "/nzblnk-turbo.exe")
		w.Write(prog)
		z.Close()
	} else {
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		for _, f := range []struct {
			n string
			b []byte
		}{{dir + "/LICENSE", []byte("license")}, {dir + "/nzblnk-turbo", prog}} {
			tw.WriteHeader(&tar.Header{Name: f.n, Mode: 0o755, Size: int64(len(f.b)), Typeflag: tar.TypeReg})
			tw.Write(f.b)
		}
		tw.Close()
		gz.Close()
	}
	archive := buf.Bytes()
	sum := sha256.Sum256(archive)
	if badSum {
		sum[0] ^= 1
	}
	sums := fmt.Sprintf("%s  other.zip\n%s  %s\n", strings.Repeat("0", 64), hex.EncodeToString(sum[:]), name)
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
	old := API
	API = srv.URL
	t.Cleanup(func() { API = old })
}

func TestInstall(t *testing.T) {
	release(t, "v9.0.0", []byte("new program"), false)
	exe := filepath.Join(t.TempDir(), "nzblnk-turbo")
	os.WriteFile(exe, []byte("old program"), 0o755)
	r, err := Latest(context.Background(), http.DefaultClient)
	if err != nil || r.Tag != "v9.0.0" || !Newer(r.Tag, "v1.10.1") {
		t.Fatalf("%+v %v", r, err)
	}
	if err := Install(context.Background(), http.DefaultClient, r, exe); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(exe)
	st, _ := os.Stat(exe)
	if string(b) != "new program" || st.Mode().Perm()&0o100 == 0 {
		t.Fatalf("%q %v", b, st.Mode())
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(exe), ".nzblnk-turbo-update-*"))
	if len(left) != 0 {
		t.Fatalf("left over: %v", left)
	}
}

func TestInstallBadSum(t *testing.T) {
	release(t, "v9.0.0", []byte("new program"), true)
	exe := filepath.Join(t.TempDir(), "nzblnk-turbo")
	os.WriteFile(exe, []byte("old program"), 0o755)
	r, err := Latest(context.Background(), http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	if err := Install(context.Background(), http.DefaultClient, r, exe); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("err %v", err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "old program" {
		t.Fatalf("replaced: %q", b)
	}
}
