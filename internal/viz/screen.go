package viz

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	"golang.org/x/term"
)

// Screen redraws a board in a terminal: the board on top, the last log lines below.
type Screen struct {
	Board *Board
	Out   io.Writer
	Style Style
	FPS   int
	stop  chan struct{}
	done  chan struct{}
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
	signal.Notify(sig, os.Interrupt)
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

func (s *Screen) frame(w, h int) []string {
	lines := s.Board.Render(min(w, 100), s.Style)
	lines = append(lines, s.Style.dim(strings.Repeat("─", min(w, 100))))
	return append(lines, s.Board.LogLines(h-len(lines)-1)...)
}

func (s *Screen) draw() {
	w, h := size()
	var b strings.Builder
	b.WriteString("\x1b[H")
	for _, l := range s.frame(w, h) {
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
	for _, l := range s.Board.Render(min(w, 100), s.Style) {
		fmt.Fprintln(s.Out, Cut(l, w))
	}
	fmt.Fprintln(s.Out, s.Style.dim(strings.Repeat("─", min(w, 100))))
	for _, l := range s.Board.LogLines(1 << 30) {
		fmt.Fprintln(s.Out, l)
	}
}
