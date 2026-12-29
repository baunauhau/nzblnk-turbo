package app

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/testkit"
)

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// TestMainBoard: a search on the live board (race detector: the search reports from many
// goroutines while the board redraws) ends with the final board and every message.
func TestMainBoard(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)
	g := testkit.Group{Name: "alt.binaries.test", First: 1, Last: 400_000, Article: func(n int) testkit.Article {
		a := testkit.DefaultArticle(n)
		a.Date = base.Add(time.Duration(n) * time.Second)
		if n >= 200_000 && n < 200_040 {
			f := (n-200_000)/4 + 1
			a.Subject = fmt.Sprintf(`Board Post [%d/10] - "b%d.rar" yEnc (%d/4)`, f, f, (n-200_000)%4+1)
			a.MessageID = fmt.Sprintf("<b%d@testkit>", n)
		}
		return a
	}}
	s := testkit.Start(t, testkit.Options{User: "u", Pass: "p", Groups: []testkit.Group{g}, MaxConns: 8})
	host, port, _ := strings.Cut(s.Addr(), ":")
	env, u := testEnv(t)
	board := &syncBuf{}
	env.Board = board
	out := filepath.Join(t.TempDir(), "nzb")
	cfg := filepath.Join(env.Dirs.Config, "nzblnk-turbo.conf")
	os.MkdirAll(env.Dirs.Config, 0o700)
	os.WriteFile(cfg, []byte(fmt.Sprintf(`[general]
target = folder
success_wait = 0
[folder]
path = "%s"
[sources]
order = directsearch
[directsearch]
host = %s
port = %s
ssl = false
username = u
password = p
connections = 8
hours = 30
forward_hours = 30
`, out, host, port)), 0o600)
	code := Main(context.Background(), env, []string{"nzblnk:?t=Board&h=Board%20Post&g=a.b.test&d=" + fmt.Sprint(base.Add(190_000*time.Second).Unix())})
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, u.text(), board.String())
	}
	text := board.String()
	// the final board, printed after leaving the alternate screen
	final := text[strings.LastIndex(text, "\x1b[?1049l"):]
	plain := regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`).ReplaceAllString(final, "")
	if os.Getenv("SHOW_BOARD") != "" {
		t.Log("\n" + plain)
		frames := strings.Split(text[:strings.LastIndex(text, "\x1b[?1049l")], "\x1b[H")
		for _, f := range frames {
			if strings.Contains(f, " out") {
				t.Log("\n" + regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`).ReplaceAllString(f, ""))
				break
			}
		}
	}
	for _, want := range []string{"✓ Direct search", "10/10 files", "Find headers  a.b.test", "Load posts", "Find date", "post found",
		"■■■■■■■■■■", "Done in", "Searching Direct search ..."} {
		if !strings.Contains(plain, want) {
			t.Errorf("no %q in the final board:\n%s", want, plain)
		}
	}
	// the messages went to the board, not to the plain terminal
	if strings.Contains(u.text(), "Done in") {
		t.Errorf("printed twice:\n%s", u.text())
	}
}
