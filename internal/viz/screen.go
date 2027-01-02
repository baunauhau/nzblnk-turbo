package viz

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/wrap"
	"golang.org/x/term"
)

// Screen redraws a board in a terminal: the board on top, the last log lines below.
type Screen struct {
	Board *Board
	Out   io.Writer
	Style Style
	FPS   int
	// Signals: Ctrl-C restores the terminal and ends the program (the demo); else the
	// program handles it and calls Stop
	Signals bool
	stop    chan struct{}
	done    chan struct{}
	mu      sync.Mutex
	paused  bool
}

func size() (w, h int) {
	w, h, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil || w <= 0 {
		return 80, 24
	}
	return w, h
}

// Start draws in the alternate screen until Stop; Ctrl-C restores the terminal.
func (s *Screen) Start() {
	if s.FPS <= 0 {
		s.FPS = 10
	}
	s.stop, s.done = make(chan struct{}), make(chan struct{})
	fmt.Fprint(s.Out, "\x1b[?1049h\x1b[?25l") // alternate screen, no cursor
	sig := make(chan os.Signal, 1)
	if s.Signals {
		signal.Notify(sig, os.Interrupt)
	}
	go func() {
		defer close(s.done)
		t := time.NewTicker(time.Second / time.Duration(s.FPS))
		defer t.Stop()
		for {
			s.draw()
			select {
			case <-s.stop:
				return
			case <-sig:
				fmt.Fprint(s.Out, "\x1b[?25h\x1b[?1049l")
				os.Exit(130)
			case <-t.C:
			}
		}
	}()
}

// Pause stops the redraw for a question: the board is drawn once with room below it, and
// the cursor waits after it, visible, for the question and the answer.
func (s *Screen) Pause() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paused = true
	w, h := size()
	s.write(s.frame(w, h-3))
	fmt.Fprint(s.Out, "\x1b[?25h")
}

// Resume redraws again after a question.
func (s *Screen) Resume() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paused = false
	fmt.Fprint(s.Out, "\x1b[?25l")
}

// frame: the board (compact, then cut, when the terminal is short; at least 3 log lines
// stay), a line, and the last log lines. One column stays free: some terminals wrap a
// full line.
func (s *Screen) frame(w, h int) []string {
	bw := min(w-1, 100)
	lines := s.Board.Render(bw, s.Style)
	if len(lines) > h-5 {
		lines = s.Board.RenderCompact(bw, s.Style)
	}
	if len(lines) > h-5 {
		lines = lines[:max(1, h-5)]
	}
	lines = append(lines, s.Style.dim(strings.Repeat("─", bw)))
	return append(lines, s.Board.LogLines(h-len(lines)-1)...)
}

func (s *Screen) draw() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.paused {
		return
	}
	w, h := size()
	s.Board.Do(func(b *Board) { b.Frame++ })
	s.write(s.frame(w, h))
}

func (s *Screen) write(lines []string) {
	w, _ := size()
	var b strings.Builder
	b.WriteString("\x1b[H")
	for _, l := range lines {
		b.WriteString(Cut(l, w))
		b.WriteString("\x1b[K\r\n")
	}
	b.WriteString("\x1b[J")
	fmt.Fprint(s.Out, b.String())
}

// Stop leaves the alternate screen and prints the final board and the whole log once, so
// they stay in the terminal.
func (s *Screen) Stop() {
	close(s.stop)
	<-s.done
	fmt.Fprint(s.Out, "\x1b[?25h\x1b[?1049l")
	w, _ := size()
	bw := min(w-1, 100)
	for _, l := range s.Board.Render(bw, s.Style) {
		fmt.Fprintln(s.Out, Cut(l, w))
	}
	fmt.Fprintln(s.Out, s.Style.dim(strings.Repeat("─", bw)))
	for _, l := range s.Board.LogLines(1 << 30) {
		for _, p := range wrap.Lines(l, w-1) { // (the last column would wrap on some consoles)
			fmt.Fprintln(s.Out, p)
		}
	}
}
