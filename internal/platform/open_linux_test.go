package platform

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestOpenDoesNotWaitForBrowser: xdg-open that starts a browser which stays (and keeps
// the output it was given) returns at once.
func TestOpenDoesNotWaitForBrowser(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\nsleep 20 &\nexit 0\n"
	if err := os.WriteFile(filepath.Join(dir, "xdg-open"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t0 := time.Now()
	if err := Open("http://127.0.0.1:1/", false); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(t0); d > 5*time.Second {
		t.Fatalf("Open waited %v for the browser", d)
	}
}
