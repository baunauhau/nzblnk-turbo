package ui

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"
)

// Terminal shows a run on the console.
type Terminal struct {
	Out     io.Writer
	In      io.Reader
	Color   bool // ANSI colours
	Live    bool // overwrite the progress line (a real terminal)
	mu      sync.Mutex
	open    bool // a progress line is shown
	input   *bufio.Reader
	pending chan string // a read still running after a question timed out
}

// Console returns a Terminal on stdout/stdin; colours and the live line only on a terminal.
func Console() *Terminal {
	tty := term.IsTerminal(int(os.Stdout.Fd()))
	return &Terminal{Out: os.Stdout, In: os.Stdin, Color: tty && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb", Live: tty}
}

const (
	reset  = "\x1b[0m"
	bold   = "\x1b[1m"
	green  = "\x1b[32m"
	yellow = "\x1b[33m"
	red    = "\x1b[31m"
)

func (t *Terminal) print(color, prefix, format string, a ...any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.clearLine()
	msg := fmt.Sprintf(format, a...)
	if t.Color && color != "" {
		fmt.Fprintf(t.Out, "%s%s%s%s\n", color, prefix, msg, reset)
		return
	}
	fmt.Fprintf(t.Out, "%s%s\n", prefix, msg)
}

func (t *Terminal) clearLine() {
	if t.open {
		fmt.Fprint(t.Out, "\r\x1b[2K")
		t.open = false
	}
}

func (t *Terminal) Step(format string, a ...any)    { t.print(bold, "", format, a...) }
func (t *Terminal) Info(format string, a ...any)    { t.print("", "   ", format, a...) }
func (t *Terminal) Warn(format string, a ...any)    { t.print(yellow, "   ", format, a...) }
func (t *Terminal) Error(format string, a ...any)   { t.print(red, "", format, a...) }
func (t *Terminal) Success(format string, a ...any) { t.print(green, "", format, a...) }

// Progress shows a status line that the next one replaces (on a terminal), else a line.
func (t *Terminal) Progress(msg string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.Live {
		fmt.Fprintf(t.Out, "   %s\n", msg)
		return
	}
	t.clearLine()
	fmt.Fprintf(t.Out, "   %s", msg)
	t.open = true
}

func (t *Terminal) readLine(timeout time.Duration) (string, bool) {
	if t.input == nil {
		t.input = bufio.NewReader(t.In)
	}
	// a read left running by a question that timed out gets the next line: it answers
	// this question rather than being lost
	if t.pending == nil {
		ch := make(chan string, 1)
		go func() {
			line, _ := t.input.ReadString('\n')
			ch <- strings.TrimSpace(line) // end of input counts as Enter
		}()
		t.pending = ch
	}
	var timer <-chan time.Time
	if timeout > 0 {
		timer = time.After(timeout)
	}
	select {
	case s := <-t.pending:
		t.pending = nil
		return s, true
	case <-timer:
		return "", false
	}
}

// Choose offers options by number (or name); preset (-1 = none) is taken on Enter, after
// timeout without input (0 = wait) and in a run without a terminal. It returns the index
// in options, or -1 for none.
func (t *Terminal) Choose(question string, options []string, none string, preset int, timeout time.Duration) int {
	name := func(i int) string {
		if i < 0 {
			return none
		}
		return options[i]
	}
	if !t.Live || len(options) == 0 {
		return preset
	}
	t.mu.Lock()
	t.clearLine()
	fmt.Fprintf(t.Out, "   %s\n", question)
	for i, o := range options {
		mark := ""
		if i == preset {
			mark = "  <-"
		}
		fmt.Fprintf(t.Out, "     %2d  %s%s\n", i+1, o, mark)
	}
	mark := ""
	if preset < 0 {
		mark = "  <-"
	}
	fmt.Fprintf(t.Out, "      0  %s%s\n", none, mark)
	if timeout > 0 {
		fmt.Fprintf(t.Out, "   Number [Enter or %d s = %s]: ", int(timeout.Seconds()), name(preset))
	} else {
		fmt.Fprintf(t.Out, "   Number [Enter = %s]: ", name(preset))
	}
	t.mu.Unlock()
	wait := timeout
	for {
		s, ok := t.readLine(wait)
		if !ok {
			fmt.Fprintln(t.Out, name(preset))
			return preset
		}
		if s == "" {
			return preset
		}
		if n, err := strconv.Atoi(s); err == nil && n >= 0 && n <= len(options) {
			return n - 1
		}
		for i, o := range options {
			if strings.EqualFold(o, s) {
				return i
			}
		}
		t.mu.Lock()
		fmt.Fprintf(t.Out, "   %q is not on the list - a number from 0 to %d: ", s, len(options))
		t.mu.Unlock()
		wait = 0 // no timeout once the user started typing
	}
}

// AskDate asks for the approximate date of a post; ok is false without an answer in time.
func (t *Terminal) AskDate(timeout time.Duration) (time.Time, bool, bool) {
	if !t.Live {
		return time.Time{}, false, false
	}
	t.Info("No date in the link. Approximate posting date? (DD.MM.YYYY, YYYY-MM-DD, today, yesterday, 3d, 12h)")
	t.mu.Lock()
	fmt.Fprintf(t.Out, "   [Enter or %d s without input = search back from now]: ", int(timeout.Seconds()))
	t.mu.Unlock()
	wait := timeout
	for {
		s, ok := t.readLine(wait)
		if !ok {
			fmt.Fprintln(t.Out)
			return time.Time{}, false, false
		}
		if s == "" {
			return time.Time{}, false, false
		}
		d, exact, err := ParseHint(s, time.Now())
		if err == nil {
			return d, exact, true
		}
		t.mu.Lock()
		fmt.Fprintf(t.Out, "   %v - try again (Enter = back from now): ", err)
		t.mu.Unlock()
		wait = 0 // no timeout once the user started typing
	}
}

// Confirm asks a yes/no question. Enter, no answer within timeout and a run without a
// terminal mean yes; n, no, nein mean no.
func (t *Terminal) Confirm(question string, timeout time.Duration) bool {
	if !t.Live {
		t.Info("%s yes", question)
		return true
	}
	t.mu.Lock()
	t.clearLine()
	if timeout > 0 {
		fmt.Fprintf(t.Out, "   %s [Y/n, Enter or %d s = yes]: ", question, int(timeout.Seconds()))
	} else {
		fmt.Fprintf(t.Out, "   %s [Y/n, Enter = yes]: ", question)
	}
	t.mu.Unlock()
	s, ok := t.readLine(timeout)
	if !ok {
		fmt.Fprintln(t.Out, "yes")
		return true
	}
	switch strings.ToLower(s) {
	case "n", "no", "nein":
		return false
	}
	return true
}

var (
	reISODay    = regexp.MustCompile(`^(\d{4})-(\d{1,2})-(\d{1,2})$`)
	reGermanDay = regexp.MustCompile(`^(\d{1,2})\.(\d{1,2})\.(\d{4})$`)
	reRelative  = regexp.MustCompile(`^(\d+(?:\.\d+)?)\s*([dhm])$`)
)

// ParseHint reads a day (DD.MM.YYYY, YYYY-MM-DD, today/heute, yesterday/gestern: midnight,
// exact false) or a time back from now (3d, 12h, 90m: exact true).
func ParseHint(text string, now time.Time) (time.Time, bool, error) {
	s := strings.ToLower(strings.TrimSpace(text))
	day := func(y, m, d int) (time.Time, bool, error) {
		t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.Local)
		if t.Month() != time.Month(m) || t.Day() != d {
			return time.Time{}, false, fmt.Errorf("no such day %q", text)
		}
		if t.After(now) {
			return time.Time{}, false, fmt.Errorf("%q is in the future", text)
		}
		return t, false, nil
	}
	atoi := func(s string) int { n, _ := strconv.Atoi(s); return n }
	switch s {
	case "today", "heute":
		return day(now.Year(), int(now.Month()), now.Day())
	case "yesterday", "gestern":
		y := now.AddDate(0, 0, -1)
		return day(y.Year(), int(y.Month()), y.Day())
	}
	if m := reISODay.FindStringSubmatch(s); m != nil {
		return day(atoi(m[1]), atoi(m[2]), atoi(m[3]))
	}
	if m := reGermanDay.FindStringSubmatch(s); m != nil {
		return day(atoi(m[3]), atoi(m[2]), atoi(m[1]))
	}
	if m := reRelative.FindStringSubmatch(s); m != nil {
		v, _ := strconv.ParseFloat(m[1], 64)
		unit := map[string]time.Duration{"d": 24 * time.Hour, "h": time.Hour, "m": time.Minute}[m[2]]
		return now.Add(-time.Duration(v * float64(unit))), true, nil
	}
	return time.Time{}, false, fmt.Errorf("cannot read %q", text)
}
