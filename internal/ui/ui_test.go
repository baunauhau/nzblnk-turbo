package ui

import (
	"bytes"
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
	u := &Terminal{Out: &out, Color: true, Live: true}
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
