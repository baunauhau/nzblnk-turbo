package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSettingsNoSecrets: the Settings tab gets servers, search and paths from the file,
// never a login or a password; a missing file is said, not an error.
func TestSettingsNoSecrets(t *testing.T) {
	env, _ := testEnv(t)
	env.Version = "v9.9.9"
	cfg := filepath.Join(env.Dirs.Config, "nzblnk-turbo.conf")
	if v := env.settingsOf(cfg); v.Written || v.Version != "v9.9.9" || len(v.Paths) == 0 {
		t.Fatalf("no file: %+v", v)
	}
	os.MkdirAll(env.Dirs.Config, 0o700)
	os.WriteFile(cfg, []byte("[directsearch]\nhost = \"news.example.com\"\nusername = \"LoginName7\"\npassword = \"Secret-Pass-9\"\n"+
		"connections = 40\nindex_chunk = 5000\nhours = 24\n"+
		"[directsearch.second]\nhost = \"other.example.com\"\nusername = \"OtherLogin\"\npassword = \"Other-Secret\"\nindex = true\nindex_from = 2023-09\n"), 0o600)
	v := env.settingsOf(cfg)
	b, _ := json.Marshal(v)
	for _, secret := range []string{"LoginName7", "Secret-Pass-9", "OtherLogin", "Other-Secret"} {
		if strings.Contains(string(b), secret) {
			t.Fatalf("%q in the settings: %s", secret, b)
		}
	}
	if !v.Written || v.Error != "" || len(v.Servers) != 2 || v.Search.Hours != 24 {
		t.Fatalf("%s", b)
	}
	if f, s := v.Servers[0], v.Servers[1]; !f.First || f.IndexChunk != 5000 || f.Connections != 40 ||
		s.First || !s.Index || s.IndexFrom != "2023-09" || s.IndexChunk != 0 || s.Section != "directsearch.second" {
		t.Fatalf("servers %+v", v.Servers)
	}
	// the main server leaves the index: the first one that reads maps (and shows so)
	os.WriteFile(cfg, []byte("[directsearch]\nhost = \"news.example.com\"\nindex = false\n"+
		"[directsearch.second]\nhost = \"other.example.com\"\nindex = true\nindex_until = 2023-08\n"), 0o600)
	v = env.settingsOf(cfg)
	if f, s := v.Servers[0], v.Servers[1]; f.First || f.Index || !s.First || !s.Index || s.IndexUntil != "2023-08" {
		t.Fatalf("servers %+v", v.Servers)
	}
}
