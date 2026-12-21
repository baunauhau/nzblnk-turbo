package targets

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileName(t *testing.T) {
	for in, want := range map[string]string{
		`a/b\c:d*e?f"g<h>i|j`: "a_b_c_d_e_f_g_h_i_j",
		" .hidden. ":          "hidden",
		"con":                 "_con",
		"Aux.nzb":             "_Aux.nzb",
		"tab\there\nnew":      "tab here new",
		"":                    "_",
		"...":                 "_",
		"Grüße – ok":          "Grüße – ok",
	} {
		if got := FileName(in, 200); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if got := FileName(strings.Repeat("ä", 10), 8); got != "ääää" { // 2 bytes each
		t.Errorf("cut: %q", got)
	}
}

func TestFolder(t *testing.T) {
	dir := t.TempDir()
	f := Folder{Path: dir, CategoryFolder: true, PasswordInName: true}
	p, err := f.Send(context.Background(), []byte("<nzb/>"), Meta{Title: "My: Title", Password: "pw1", Category: "tv"})
	if err != nil || p != filepath.Join(dir, "tv", "My_ Title{{pw1}}.nzb") {
		t.Fatalf("%q %v", p, err)
	}
	p, err = f.Send(context.Background(), []byte("<nzb/>"), Meta{Title: "My: Title", Password: "pw1", Category: "tv"})
	if err != nil || !strings.HasSuffix(p, "My_ Title{{pw1}} (2).nzb") {
		t.Fatalf("second: %q %v", p, err)
	}
	// a password a file name cannot hold: saved without it, with a warning
	p, err = Folder{Path: dir, PasswordInName: true}.Send(context.Background(), []byte("x"), Meta{Title: "t", Password: "a/b"})
	if err == nil || p != filepath.Join(dir, "t.nzb") {
		t.Fatalf("%q %v", p, err)
	}
	if b, _ := os.ReadFile(p); string(b) != "x" {
		t.Fatalf("content %q", b)
	}
	if _, err := (Folder{Path: filepath.Join(p, "sub")}).Send(context.Background(), nil, Meta{Title: "t"}); err == nil {
		t.Fatal("folder below a file accepted")
	}
}

func TestSABnzbd(t *testing.T) {
	var got http.Request
	var file string
	answer := `{"status":true,"nzo_ids":["SABnzbd_nzo_1"]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = *r
		if u, p, ok := r.BasicAuth(); !ok || u != "bu" || p != "bp" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f, _, err := r.FormFile("nzbfile")
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		b, _ := io.ReadAll(f)
		file = string(b)
		fmt.Fprint(w, answer)
	}))
	defer srv.Close()
	host, port, _ := strings.Cut(strings.TrimPrefix(srv.URL, "http://"), ":")
	var pn int
	fmt.Sscan(port, &pn)
	s := SABnzbd{Host: host, Port: pn, APIKey: "KEY123", BasicUser: "bu", BasicPass: "bp", BasePath: "/sabnzbd/",
		Category: "default", AddPaused: true}
	id, err := s.Send(context.Background(), []byte("<nzb/>"), Meta{Title: "T", Password: "pw"})
	if err != nil || id != "SABnzbd_nzo_1" || file != "<nzb/>" {
		t.Fatalf("%q %v %q", id, err, file)
	}
	q := got.URL.Query()
	if got.URL.Path != "/sabnzbd/api" || q.Get("apikey") != "KEY123" || q.Get("cat") != "default" ||
		q.Get("priority") != "-2" || q.Get("password") != "pw" || q.Get("nzbname") != "T" || q.Get("mode") != "addfile" {
		t.Fatalf("%s %v", got.URL.Path, q)
	}
	answer = `{"status":false,"error":"API Key Incorrect"}`
	if _, err := s.Send(context.Background(), []byte("<nzb/>"), Meta{Title: "T"}); err == nil || !strings.Contains(err.Error(), "API Key Incorrect") {
		t.Fatalf("%v", err)
	}
	answer = `garbage`
	if _, err := s.Send(context.Background(), []byte("<nzb/>"), Meta{Title: "T"}); err == nil {
		t.Fatal("garbage accepted")
	}
	s.BasicPass = "wrong"
	if _, err := s.Send(context.Background(), []byte("<nzb/>"), Meta{Title: "T"}); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("%v", err)
	}
	// connection errors do not show the API key
	srv.Close()
	_, err = s.Send(context.Background(), []byte("<nzb/>"), Meta{Title: "T", Password: "pw"})
	if err == nil || strings.Contains(err.Error(), "KEY123") || strings.Contains(err.Error(), "pw") {
		t.Fatalf("%v", err)
	}
	if (SABnzbd{SSL: true, Host: "h"}).endpoint() != "https://h/api" || s.Name() == "" || (Folder{}).Name() == "" {
		t.Fatal("endpoint or names")
	}
}
