package targets

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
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

func TestNZBGet(t *testing.T) {
	var path, user, pass string
	var call struct {
		Method string `json:"method"`
		Params []any  `json:"params"`
	}
	answer := `{"version":"1.1","result":42}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		user, pass, _ = r.BasicAuth()
		if user != "adder" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &call); err != nil {
			t.Errorf("body: %v", err)
		}
		fmt.Fprint(w, answer)
	}))
	defer srv.Close()
	host, port, _ := strings.Cut(strings.TrimPrefix(srv.URL, "http://"), ":")
	n := NZBGet{Host: host, BasePath: "/nzbget/", User: "adder", Pass: "s3cret", Category: "movies", Priority: 50}
	fmt.Sscan(port, &n.Port)

	id, err := n.Send(context.Background(), []byte("<nzb/>"), Meta{Title: "My: Title", Password: "pw1"})
	if err != nil || id != "42" {
		t.Fatalf("%q %v", id, err)
	}
	if path != "/nzbget/jsonrpc" || pass != "s3cret" || call.Method != "append" || len(call.Params) != 10 {
		t.Fatalf("%s %s %s %v", path, pass, call.Method, call.Params)
	}
	content, _ := base64.StdEncoding.DecodeString(call.Params[1].(string))
	pp, _ := json.Marshal(call.Params[9])
	if call.Params[0] != "My_ Title.nzb" || string(content) != "<nzb/>" || call.Params[2] != "movies" ||
		call.Params[3] != 50.0 || call.Params[5] != false || call.Params[8] != "ALL" ||
		string(pp) != `{"*unpack:password":"pw1"}` {
		t.Fatalf("params %v %s", call.Params, pp)
	}
	// the category of the link wins; no password: no parameter
	if _, err := n.Send(context.Background(), nil, Meta{Title: "t", Category: "tv"}); err != nil || call.Params[2] != "tv" {
		t.Fatalf("%v %v", err, call.Params[2])
	}
	if pp, _ := json.Marshal(call.Params[9]); string(pp) != "{}" {
		t.Fatalf("pp %s", pp)
	}
	for _, tc := range []struct{ answer, want string }{
		{`{"version":"1.1","result":0}`, "not added"},
		{`{"version":"1.1","error":{"name":"JSONRPCError","code":1,"message":"Invalid parameter"}}`, "Invalid parameter"},
		{`<html>`, "unexpected answer"},
	} {
		answer = tc.answer
		if _, err := n.Send(context.Background(), nil, Meta{Title: "t"}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", tc.answer, err)
		}
	}
	n.User = "wrong"
	if _, err := n.Send(context.Background(), nil, Meta{Title: "t"}); err == nil || !strings.Contains(err.Error(), "check username") {
		t.Fatalf("%v", err)
	}
}

func TestCategoryLists(t *testing.T) {
	sab := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("mode") != "get_cats" || r.URL.Query().Get("apikey") != "k" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		fmt.Fprint(w, `{"categories":["*","movies","tv"]}`)
	}))
	defer sab.Close()
	host, port := hostPort(t, sab.URL)
	if got, err := (SABnzbd{Host: host, Port: port, APIKey: "k"}).Categories(context.Background()); err != nil ||
		strings.Join(got, ",") != "movies,tv" {
		t.Fatalf("SABnzbd %v %v", got, err)
	}
	if _, err := (SABnzbd{Host: host, Port: port, APIKey: "bad"}).Categories(context.Background()); err == nil || strings.Contains(err.Error(), "bad") {
		t.Fatalf("SABnzbd error %v (must not show the key)", err)
	}
	get := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "u" || p != "p" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"result":[{"Name":"Category10.Name","Value":"Later"},{"Name":"Category2.Name","Value":"Series"},
			{"Name":"Category1.Name","Value":"Movies"},{"Name":"Category1.DestDir","Value":"/x"},{"Name":"Category3.Name","Value":""}]}`)
	}))
	defer get.Close()
	host, port = hostPort(t, get.URL)
	if got, err := (NZBGet{Host: host, Port: port, User: "u", Pass: "p"}).Categories(context.Background()); err != nil ||
		strings.Join(got, ",") != "Movies,Series,Later" {
		t.Fatalf("NZBGet %v %v", got, err)
	}
	if _, err := (NZBGet{Host: host, Port: port, User: "u", Pass: "x"}).Categories(context.Background()); err == nil ||
		!strings.Contains(err.Error(), "check username and password in [nzbget]") {
		t.Fatalf("NZBGet login %v", err)
	}
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "TV"), 0o755)
	os.Mkdir(filepath.Join(dir, ".hidden"), 0o755)
	os.WriteFile(filepath.Join(dir, "a.nzb"), nil, 0o644)
	if got, err := (Folder{Path: dir, CategoryFolder: true}).Categories(context.Background()); err != nil || strings.Join(got, ",") != "TV" {
		t.Fatalf("folder %v %v", got, err)
	}
	if _, err := (Folder{Path: dir}).Categories(context.Background()); err == nil {
		t.Fatal("folder without category_folder")
	}
}

func hostPort(t *testing.T, u string) (string, int) {
	host, port, _ := strings.Cut(strings.TrimPrefix(u, "http://"), ":")
	n, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	return host, n
}
