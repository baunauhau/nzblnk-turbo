package logging

import (
	"bytes"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMask(t *testing.T) {
	var m Masker
	m.Add("pa ss+w/rd", "ab", "user1", `q"uo\te`)
	var buf bytes.Buffer
	log := New(&buf, &m).With("conn", "user1@host")
	log.Info("login user1", "pw", "pa ss+w/rd", "url", "https://x/?p=pa+ss%2Bw%2Frd&q=1", "path", "/a/pa%20ss+w%2Frd",
		"quoted", `q"uo\te`, "err", fmt.Errorf("failed for user1"), slog.Group("g", "k", "user1"), "n", 5)
	out := buf.String()
	for _, s := range []string{"pa ss", "user1", "pa+ss", "%2Bw", "pa%20ss", `uo\`, `uo\\`} {
		if strings.Contains(out, s) {
			t.Fatalf("%q in %s", s, out)
		}
	}
	if !strings.Contains(out, "***") {
		t.Fatalf("nothing masked: %s", out)
	}
	if (&Masker{}).Mask("x") != "x" {
		t.Fatal("empty masker changed text")
	}
	Discard().Info("nothing")
}

func TestFile(t *testing.T) {
	dir := t.TempDir()
	for i := range Keep + 3 {
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("run-20200101-0000%02d-1.log", i)), nil, 0o600)
	}
	var m Masker
	m.Add("secret9")
	log, p, closeFn, err := File(dir, &m)
	if err != nil {
		t.Fatal(err)
	}
	log.Debug("value secret9")
	if err := closeFn(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "value ***") {
		t.Fatalf("%s", b)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	if logs, _ := filepath.Glob(filepath.Join(dir, "run-*.log")); len(logs) != Keep {
		t.Fatalf("%d logs kept", len(logs))
	}
	if _, _, _, err := File(filepath.Join(p, "sub"), &m); err == nil {
		t.Fatal("folder below a file accepted")
	}
}

// TestMaskForms: a secret is masked however a log line carries it: plain, URL encoded,
// quoted with %q (quotes, backslashes), HTML escaped, inside attributes and groups.
func TestMaskForms(t *testing.T) {
	var b bytes.Buffer
	var m Masker
	pass, title := `pa"ss\wörd&x`, `Mein "Titel" – Teil 1`
	m.Add(pass, title)
	l := New(&b, &m)
	l.Info("plain "+pass, "attr", pass, "err", errors.New("x "+pass), "group", slog.GroupValue(slog.String("t", title)))
	l.Info(fmt.Sprintf("quoted %q / %q", pass, title))
	l.Info("url " + url.QueryEscape(pass) + " " + url.PathEscape(title) + " html " + html.EscapeString(pass))
	out := b.String()
	for _, leak := range []string{"pa", "ss", "Titel", "Teil"} {
		if strings.Contains(out, leak) {
			t.Fatalf("%q in the log:\n%s", leak, out)
		}
	}
	if strings.Count(out, "***") < 9 {
		t.Fatalf("not all forms masked:\n%s", out)
	}
}

// TestFileTwice: two runs of one process in the same second get a log each.
func TestFileTwice(t *testing.T) {
	dir := t.TempDir()
	_, p1, c1, err1 := File(dir, &Masker{})
	_, p2, c2, err2 := File(dir, &Masker{})
	if err1 != nil || err2 != nil || p1 == p2 {
		t.Fatalf("%q %v, %q %v", p1, err1, p2, err2)
	}
	c1()
	c2()
}

// TestIndexFileApart: the index's log is not removed by the runs' pruning, nor theirs by
// its own.
func TestIndexFileApart(t *testing.T) {
	dir := t.TempDir()
	_, ip, closeIdx, err := IndexFile(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer closeIdx()
	for i := 0; i < Keep+3; i++ {
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("run-20000101-0000%02d-1.log", i)), nil, 0o600)
	}
	_, _, closeRun, err := File(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	closeRun()
	if _, err := os.Stat(ip); err != nil {
		t.Fatal("index log removed by a run")
	}
	runs, _ := filepath.Glob(filepath.Join(dir, "run-*.log"))
	if len(runs) != Keep {
		t.Fatalf("%d run logs", len(runs))
	}
	if !strings.HasPrefix(filepath.Base(ip), "index-") {
		t.Fatal(ip)
	}
}
