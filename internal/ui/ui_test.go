package ui

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

func TestParseHint(t *testing.T) {
	now := time.Date(2026, 12, 21, 15, 0, 0, 0, time.Local)
	for in, want := range map[string]time.Time{
		"21.12.2026": time.Date(2026, 12, 21, 0, 0, 0, 0, time.Local),
		"2026-12-01": time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local),
		"Heute":      time.Date(2026, 12, 21, 0, 0, 0, 0, time.Local),
		"yesterday":  time.Date(2026, 12, 20, 0, 0, 0, 0, time.Local),
	} {
		got, exact, err := ParseHint(in, now)
		if err != nil || exact || !got.Equal(want) {
			t.Errorf("%s: %v %v %v", in, got, exact, err)
		}
	}
	if got, exact, err := ParseHint("1.5d", now); err != nil || !exact || !got.Equal(now.Add(-36*time.Hour)) {
		t.Errorf("1.5d: %v %v %v", got, exact, err)
	}
	for _, bad := range []string{"31.02.2026", "22.12.2026", "soon", ""} {
		if _, _, err := ParseHint(bad, now); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestOutput(t *testing.T) {
	var out bytes.Buffer
	u := &Terminal{Out: &out, Color: true, Live: true, VT: true}
	u.Progress("12 %")
	u.Progress("50 %")
	u.Step("Searching %s", "X")
	u.Info("info")
	u.Warn("warn")
	u.Error("err")
	u.Success("ok")
	s := out.String()
	if !strings.Contains(s, "   12 %\r\x1b[2K   50 %\r\x1b[2K\x1b[1mSearching X") || !strings.Contains(s, "\x1b[33m   warn") {
		t.Fatalf("%q", s)
	}
	out.Reset()
	u = &Terminal{Out: &out}
	u.Progress("p")
	u.Warn("w")
	if out.String() != "   p\n   w\n" {
		t.Fatalf("%q", out.String())
	}
	if Console() == nil {
		t.Fatal("no console")
	}
}

func TestAskDate(t *testing.T) {
	var out bytes.Buffer
	u := &Terminal{Out: &out, In: strings.NewReader("garbage\n01.12.2026\n"), Live: true}
	d, exact, ok := u.AskDate(time.Second)
	if !ok || exact || d.Day() != 1 || !strings.Contains(out.String(), "try again") {
		t.Fatalf("%v %v %v %q", d, exact, ok, out.String())
	}
	u = &Terminal{Out: &out, In: strings.NewReader("\n"), Live: true}
	if _, _, ok := u.AskDate(time.Second); ok {
		t.Fatal("empty line gave a date")
	}
	r, w := io.Pipe() // no input at all: the timeout answers
	defer w.Close()
	u = &Terminal{Out: &out, In: r, Live: true}
	t0 := time.Now()
	if _, _, ok := u.AskDate(50 * time.Millisecond); ok || time.Since(t0) > time.Second {
		t.Fatal("timeout")
	}
	if _, _, ok := (&Terminal{Out: &out}).AskDate(time.Second); ok {
		t.Fatal("asked without a terminal")
	}
}

func TestConfirm(t *testing.T) {
	var out bytes.Buffer
	for in, want := range map[string]bool{"\n": true, "y\n": true, "ja\n": true, "n\n": false, "Nein\n": false, "no\n": false} {
		u := &Terminal{Out: &out, In: strings.NewReader(in), Live: true}
		if got := u.Confirm("Wider?", time.Second, true); got != want {
			t.Errorf("%q: %v", in, got)
		}
	}
	for _, onTimeout := range []bool{true, false} { // no answer: onTimeout after the timeout
		r, w := io.Pipe()
		u := &Terminal{Out: &out, In: r, Live: true}
		t0 := time.Now()
		if u.Confirm("Wider?", 50*time.Millisecond, onTimeout) != onTimeout || time.Since(t0) > time.Second {
			t.Fatal("timeout", onTimeout)
		}
		w.Close()
		if (&Terminal{Out: &out}).Confirm("Wider?", time.Second, onTimeout) != onTimeout {
			t.Fatal("no terminal", onTimeout)
		}
	}
	var no bytes.Buffer
	if !(&Terminal{Out: &no, In: strings.NewReader("\n"), Live: true}).Confirm("Wider?", time.Second, false) ||
		!strings.Contains(no.String(), "Wider? [Y/n, Enter = yes, 1 s = no]") {
		t.Fatalf("Enter, no on timeout: %q", no.String())
	}
	if (&Terminal{Out: &out, In: strings.NewReader("n\n"), Live: true}).Confirm("Install?", 0, true) {
		t.Fatal("no without a time limit")
	}
	if !(&Terminal{Out: &out, In: strings.NewReader(""), Live: true}).Confirm("Install?", 0, true) {
		t.Fatal("end of input: yes")
	}
	if !strings.Contains(out.String(), "Install? [Y/n, Enter = yes]") {
		t.Fatalf("%q", out.String())
	}
	if !strings.Contains(out.String(), "[Y/n, Enter or 1 s = yes]") {
		t.Fatalf("%q", out.String())
	}
}

func TestChoose(t *testing.T) {
	opts := []string{"TV", "Movies", "Music"}
	for in, want := range map[string]int{"\n": 1, "1\n": 0, "3\n": 2, "0\n": -1, "movies\n": 1, "9\nx\n2\n": 1, "": 1} {
		var out bytes.Buffer
		u := &Terminal{Out: &out, In: strings.NewReader(in), Live: true}
		if got := u.Choose("Category?", opts, "none", 1, time.Second); got != want {
			t.Errorf("%q: %d, want %d\n%s", in, got, want, out.String())
		}
	}
	var out bytes.Buffer
	if (&Terminal{Out: &out}).Choose("Category?", opts, "none", 2, time.Second) != 2 {
		t.Fatal("no terminal: preset")
	}
	r, w := io.Pipe()
	defer w.Close()
	u := &Terminal{Out: &out, In: r, Live: true}
	if u.Choose("Category?", opts, "none (SABnzbd takes tv)", -1, 50*time.Millisecond) != -1 {
		t.Fatal("timeout: preset")
	}
	if s := out.String(); !strings.Contains(s, "   2  Movies") || !strings.Contains(s, "0  none (SABnzbd takes tv)  <-") ||
		!strings.Contains(s, " s = none (SABnzbd takes tv)]: ") {
		t.Fatalf("%s", s)
	}
	// the read left by the timed-out question answers the next one, the line is not lost
	go fmt.Fprintln(w, "yesterday")
	if _, _, ok := u.AskDate(time.Second); !ok {
		t.Fatal("the line typed after a timeout was lost")
	}
}

// The progress line is cut to the terminal's width (a wrapped line cannot be overwritten)
// and, without cursor codes (the old Windows console), cleared with spaces.
func TestProgressLine(t *testing.T) {
	var b strings.Builder
	tm := &Terminal{Out: &b, Live: true, Width: func() int { return 20 }}
	tm.Progress("Searching alt.binaries.test: articles 1 to 3000000")
	tm.Info("done")
	got := b.String()
	if strings.Contains(got, "\x1b") {
		t.Fatalf("cursor codes without VT: %q", got)
	}
	first, _, _ := strings.Cut(got, "\r")
	if n := len([]rune(first)); n != 19 || !strings.HasSuffix(first, "…") {
		t.Fatalf("%d runes: %q", n, first)
	}
	if !strings.Contains(got, "\r"+strings.Repeat(" ", 19)+"\r   done\n") {
		t.Fatalf("not cleared with spaces: %q", got)
	}
	b.Reset()
	tm.VT = true
	tm.Progress("short")
	tm.Info("next")
	if got := b.String(); got != "   short\r\x1b[2K   next\n" {
		t.Fatalf("%q", got)
	}
}

// A date question without an answer ends its line with a word, not an empty line.
func TestAskDateNoAnswer(t *testing.T) {
	var b strings.Builder
	r, w := io.Pipe()
	defer w.Close()
	tm := &Terminal{Out: &b, In: r, Live: true}
	if _, _, ok := tm.AskDate(50 * time.Millisecond); ok {
		t.Fatal("answered")
	}
	if !strings.HasSuffix(b.String(), "search back from now]: (no answer)\n") {
		t.Fatalf("%q", b.String())
	}
}

// TestMessagesWrapAtSpaces: on a terminal a message longer than the line breaks at a
// space, indented; in a file (not live) it stays one line.
func TestMessagesWrapAtSpaces(t *testing.T) {
	var out bytes.Buffer
	u := &Terminal{Out: &out, Color: true, Live: true, VT: true, Width: func() int { return 40 }}
	u.Warn("Configuration: [directsearch.second] is not in [sources] order: not used")
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) < 2 {
		t.Fatalf("%q", out.String())
	}
	for _, l := range lines {
		plain := strings.ReplaceAll(strings.ReplaceAll(l, yellow, ""), reset, "")
		if len([]rune(plain)) > 39 || !strings.HasPrefix(l, yellow) {
			t.Fatalf("%q", l)
		}
	}
	out.Reset()
	u = &Terminal{Out: &out, Width: func() int { return 40 }}
	u.Warn("Configuration: [directsearch.second] is not in [sources] order: not used")
	if strings.Count(out.String(), "\n") != 1 {
		t.Fatalf("%q", out.String())
	}
}

// TestNoTerminalControl: text from outside (a link's title, a server's subject) cannot
// steer the terminal: escape sequences, C1 controls and direction marks are dropped, line
// breaks stay in messages, a status line and the window title stay one line.
func TestNoTerminalControl(t *testing.T) {
	var b bytes.Buffer
	term := &Terminal{Out: &b, Live: true, VT: true}
	term.Info("title %s", "a\x1b[2Jb\u009b31mc\u202ed\x07e\nf")
	term.Progress("p\x1b]0;evil\x07q\nr")
	term.Title("t\x07\x1b[31mu\nv")
	out := b.String()
	for _, bad := range []string{"\x1b[2J", "\u009b", "\u202e", "\x1b]0;evil", "\x1b[31m"} {
		if strings.Contains(out, bad) {
			t.Fatalf("%q got through: %q", bad, out)
		}
	}
	for _, want := range []string{"   title a[2Jb31mcde\n", "f\n", "p]0;evilq r", "\x1b]0;t[31mu v\x07"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %q", want, out)
		}
	}
}
