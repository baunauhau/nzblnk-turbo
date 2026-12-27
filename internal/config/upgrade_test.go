package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpgradeWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nzblnk-turbo.conf")
	in := "[general]\nhours = 72\n\n[directsearch]\nhost = news.example.com\nhours = 72\nforward_hours = 72\nconnections = 50\n\n" +
		"[directsearch.block]\nhost = b.example.com\nhours = 48\nforward_hours = 72\n\n[directsearch.eu]\nhost = e.example.com\nhours = 96\n"
	os.WriteFile(path, []byte(in), 0o600)
	changed, err := UpgradeWindow(path)
	if err != nil || !changed {
		t.Fatal(changed, err)
	}
	b, _ := os.ReadFile(path)
	want := "[general]\nhours = 72\n\n[directsearch]\nhost = news.example.com\n" + windowNote + "\nhours = 30\nforward_hours = 12\nconnections = 50\n\n" +
		"[directsearch.block]\nhost = b.example.com\nhours = 48\nforward_hours = 12\n\n[directsearch.eu]\nhost = e.example.com\nhours = 96\n"
	if string(b) != want {
		t.Fatalf("got\n%s", b)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
	c, err := Load(path)
	if err != nil || c.DirectSearch.Hours != 30 || c.DirectSearch.ForwardHours != 12 {
		t.Fatalf("%v %+v", err, c.DirectSearch)
	}
	// once only: 72 set again by hand stays
	os.WriteFile(path, []byte(strings.Replace(string(b), "hours = 30", "hours = 72", 1)), 0o600)
	if changed, _ := UpgradeWindow(path); changed {
		t.Fatal("changed a second time")
	}
	// CRLF files keep their line ends; a file without the old values is left alone
	os.WriteFile(path, []byte("[directsearch]\r\nhours = 72\r\n"), 0o600)
	UpgradeWindow(path)
	if b, _ := os.ReadFile(path); string(b) != "[directsearch]\r\n"+windowNote+"\r\nhours = 30\r\n" {
		t.Fatalf("crlf: %q", b)
	}
	os.WriteFile(path, []byte("[directsearch]\nhours = 30\n"), 0o600)
	if changed, _ := UpgradeWindow(path); changed {
		t.Fatal("changed a file without the old values")
	}
	if changed, err := UpgradeWindow(filepath.Join(t.TempDir(), "none.conf")); changed || err != nil {
		t.Fatal(changed, err)
	}
}
