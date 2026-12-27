//go:build linux || darwin

package ui

import (
	"bytes"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestConfirmCtrlC: Ctrl+C at a question that would take yes on Enter answers no at
// once, and later questions do not wait either.
func TestConfirmCtrlC(t *testing.T) {
	keep := make(chan os.Signal, 1) // the test process itself is not ended by the signal
	signal.Notify(keep, os.Interrupt)
	defer signal.Stop(keep)
	r, w := io.Pipe() // keys that never come
	defer w.Close()
	var out bytes.Buffer
	term := &Terminal{Out: &out, In: r, Live: true}
	go func() {
		time.Sleep(200 * time.Millisecond)
		syscall.Kill(os.Getpid(), syscall.SIGINT)
	}()
	done := make(chan bool, 1)
	go func() { done <- term.Confirm("Download it?", 0, true) }()
	select {
	case yes := <-done:
		if yes || !strings.Contains(out.String(), "no (Ctrl+C)") {
			t.Fatalf("answer %v, output %q", yes, out.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Ctrl+C did not end the question")
	}
	t0 := time.Now()
	if term.Choose("Which?", []string{"a"}, "none", 0, 0) != -1 || time.Since(t0) > time.Second {
		t.Fatal("a later question waited or took the preset")
	}
}
