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
	s.write(s.frame(w, h-3), h-3)
	fmt.Fprint(s.Out, "\r\n\x1b[J") // the question below, in the terminal's own colours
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
	lines = append(lines, s.Style.c(cFaint, strings.Repeat("─", bw)))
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
	s.write(s.frame(w, h), h)
}

// write draws lines from the top; with colours it fills rows rows with the background.
func (s *Screen) write(lines []string, rows int) {
	w, _ := size()
	h := rows
	var b strings.Builder
	b.WriteString("\x1b[H")
	if !s.Style.Color {
		for _, l := range lines {
			b.WriteString(Cut(l, w))
			b.WriteString("\x1b[K\r\n")
		}
		b.WriteString("\x1b[J")
		fmt.Fprint(s.Out, b.String())
		return
	}
	// with colours the whole terminal is the board's: its dark background on every row,
	// the log below it in the same style (the last row without a line break: no scroll)
	for i := 0; i < h; i++ {
		l := ""
		if i < len(lines) {
			l = lines[i]
		}
		b.WriteString(s.Style.onDark(l, w-1))
		b.WriteString("\x1b[" + bgDark + "m\x1b[K")
		if i < h-1 {
			b.WriteString("\r\n")
		}
	}
	b.WriteString("\x1b[0m")
	fmt.Fprint(s.Out, b.String())
}

// onDark: l on the board's dark background, cut or filled to width columns.
func (st Style) onDark(l string, width int) string {
	l = Cut(l, width)
	return "\x1b[" + bgDark + ";" + cTxt + "m" + l + "\x1b[" + bgDark + ";" + cTxt + "m" + strings.Repeat(" ", max(0, width-visible(l))) + "\x1b[0m"
}

// Stop leaves the alternate screen and prints the final board and the whole log once, so
// they stay in the terminal.
func (s *Screen) Stop() {
	close(s.stop)
	<-s.done
	fmt.Fprint(s.Out, "\x1b[?25h\x1b[?1049l")
	w, _ := size()
	bw := min(w-1, 100)
	// what stays in the terminal: with colours on the same dark background, the full width
	out := func(l string) {
		if s.Style.Color {
			l = s.Style.onDark(l, w-1)
		} else {
			l = Cut(l, w)
		}
		fmt.Fprintln(s.Out, l)
	}
	for _, l := range s.Board.Render(bw, s.Style) {
		out(l)
	}
	out(s.Style.c(cFaint, strings.Repeat("─", bw)))
	for _, l := range s.Board.LogLines(1 << 30) {
		for _, p := range wrap.Lines(l, w-1) { // (the last column would wrap on some consoles)
			out(p)
		}
	}
}
