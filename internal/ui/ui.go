package ui

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/baunauhau/nzblnk-turbo/internal/wrap"
	"golang.org/x/term"
)

// Terminal shows a run on the console.
type Terminal struct {
	Out   io.Writer
	In    io.Reader
	Color bool // ANSI colours
	Live  bool // overwrite the progress line (a real terminal)
	// VT: the terminal understands cursor codes; without them the progress line is
	// cleared with spaces (the old Windows console)
	VT bool
	// Width of the terminal in columns (nil or 0: unknown); the progress line is cut to it,
	// so that it never wraps (a wrapped line cannot be overwritten)
	Width  func() int
	mu     sync.Mutex
	open   int         // length of the progress line shown (0 = none)
	keys   chan []byte // the input, read in the background
	rest   []byte      // input not used yet
	skipLF bool        // a \r was the end of a line: a \n right after it belongs to it
	esc    bool        // inside an escape sequence (cursor keys)
	// cancelled: Ctrl+C was pressed at a question; this and every later question then
	// return at once without an answer (the program is ending)
	cancelled atomic.Bool
}

// Console returns a Terminal on stdout/stdin; colours and the live line only on a terminal.
func Console() *Terminal {
	tty := term.IsTerminal(int(os.Stdout.Fd()))
	vt := tty && os.Getenv("TERM") != "dumb" && enableVT(os.Stdout)
	return &Terminal{Out: os.Stdout, In: os.Stdin, Color: vt && os.Getenv("NO_COLOR") == "", Live: tty, VT: vt,
		Width: func() int { w, _, _ := term.GetSize(int(os.Stdout.Fd())); return w }}
}

const (
	reset  = "\x1b[0m"
	bold   = "\x1b[1m"
	green  = "\x1b[32m"
	cyan   = "\x1b[36m"
	yellow = "\x1b[33m"
	red    = "\x1b[31m"
)

// Printable drops what could steer a terminal from text that comes from outside (a link,
// a news server, a downloader): C0 controls but line break and tab, DEL, C1 controls (an
// escape sequence could clear the screen, set the window title or fake output) and the
// marks that turn the direction of text.
func Printable(s string) string {
	bad := func(r rune) bool {
		return r < 0x20 && r != '\n' && r != '\t' || r == 0x7f || r >= 0x80 && r <= 0x9f ||
			r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069
	}
	if strings.IndexFunc(s, bad) < 0 {
		return s
	}
	return strings.Map(func(r rune) rune {
		if bad(r) {
			return -1
		}
		return r
	}, s)
}

// oneLine: Printable without line breaks and tabs (a status line, a window title).
func oneLine(s string) string {
	return strings.NewReplacer("\n", " ", "\t", " ").Replace(Printable(s))
}

func (t *Terminal) print(color, prefix, format string, a ...any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.clearLine()
	lines := []string{prefix + Printable(fmt.Sprintf(format, a...))}
	if t.Live && t.Width != nil { // at spaces, not where the terminal would break a word
		if w := t.Width(); w > 0 {
			lines = wrap.Lines(lines[0], w-1)
		}
	}
	for _, l := range lines {
		if t.Color && color != "" {
			fmt.Fprintf(t.Out, "%s%s%s\n", color, l, reset)
		} else {
			fmt.Fprintf(t.Out, "%s\n", l)
		}
	}
}

func (t *Terminal) clearLine() {
	if t.open == 0 {
		return
	}
	if t.VT {
		fmt.Fprint(t.Out, "\r\x1b[2K")
	} else {
		fmt.Fprint(t.Out, "\r"+strings.Repeat(" ", t.open)+"\r")
	}
	t.open = 0
}

// Title names the terminal window (in the task bar and the window list), on a terminal
// that understands it; the shell sets its own again at its next prompt.
func (t *Terminal) Title(s string) {
	if t.Live && t.VT {
		t.mu.Lock()
		fmt.Fprintf(t.Out, "\x1b]0;%s\x07", oneLine(s))
		t.mu.Unlock()
	}
}

func (t *Terminal) Step(format string, a ...any)    { t.print(bold, "", format, a...) }
func (t *Terminal) Info(format string, a ...any)    { t.print("", "   ", format, a...) }
func (t *Terminal) Warn(format string, a ...any)    { t.print(yellow, "   ", format, a...) }
func (t *Terminal) Error(format string, a ...any)   { t.print(red, "", format, a...) }
func (t *Terminal) Success(format string, a ...any) { t.print(green, "", format, a...) }

// Note: what a cache saved (a lasting, highlighted line).
func (t *Terminal) Note(format string, a ...any) { t.print(cyan, "   ", format, a...) }

// Progress shows a status line that the next one replaces (on a terminal), else a line.
func (t *Terminal) Progress(msg string) {
	msg = oneLine(msg)
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.Live {
		fmt.Fprintf(t.Out, "   %s\n", msg)
		return
	}
	t.clearLine()
	line := "   " + msg
	w := 0
	if t.Width != nil {
		w = t.Width()
	}
	if w <= 0 {
		w = 80
	}
	if r := []rune(line); len(r) > w-1 { // the last column would wrap on some consoles
		line = string(r[:max(w-2, 1)]) + "…"
	}
	fmt.Fprint(t.Out, line)
	t.open = max(len([]rune(line)), 1)
}

func (t *Terminal) readLine(timeout time.Duration) (string, bool) {
	if t.cancelled.Load() {
		return "", false
	}
	// Ctrl+C ends the question (the terminal is restored by the deferred restore below);
	// without this the question would wait on while the program is told to stop
	intr := make(chan os.Signal, 1)
	signal.Notify(intr, os.Interrupt)
	defer signal.Stop(intr)
	t.startReading()
	var timer <-chan time.Time
	if timeout > 0 {
		tm := time.NewTimer(timeout)
		defer tm.Stop()
		timer = tm.C
	}
	// on a terminal the keys come one by one: the first one stops the timer, so an answer
	// being typed is never cut off
	echo := false
	if f, ok := t.In.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		if restore, ok := keyMode(f); ok {
			defer restore()
			echo = true
		}
	}
	show := func(s string) {
		if echo {
			t.mu.Lock()
			fmt.Fprint(t.Out, s)
			t.mu.Unlock()
		}
	}
	var line []byte
	for {
		for len(t.rest) > 0 {
			c := t.rest[0]
			t.rest = t.rest[1:]
			if t.skipLF && c == '\n' {
				t.skipLF = false
				continue
			}
			t.skipLF = false
			timer = nil
			switch {
			case t.esc: // a cursor key and the like: left out
				t.esc = c == '[' || c == 'O' || (c >= '0' && c <= '9') || c == ';'
			case c == 0x1b:
				t.esc = true
			case c == '\r' || c == '\n':
				t.skipLF = c == '\r'
				show("\n")
				return strings.TrimSpace(string(line)), true
			case c == 0x7f || c == 0x08:
				if len(line) > 0 {
					_, n := utf8.DecodeLastRune(line)
					line = line[:len(line)-n]
					show("\b \b")
				}
			case c >= 0x20 || c == '\t':
				line = append(line, c)
				show(string(c))
			}
		}
		select {
		case b, ok := <-t.keys:
			if !ok { // end of input counts as Enter
				return strings.TrimSpace(string(line)), true
			}
			t.rest = b
		case <-timer:
			return "", false
		case <-intr:
			t.cancelled.Store(true)
			show("\n")
			return "", false
		}
	}
}

// WaitEnter waits for Enter, at most timeout; it says whether Enter came. It reads through
// the same background reader as the questions (a reader of its own would not see the keys
// that reader takes).
func (t *Terminal) WaitEnter(timeout time.Duration) bool {
	_, ok := t.readLine(timeout)
	return ok
}

// startReading reads the input in the background, for all questions: what is typed after
// a question timed out answers the next one rather than being lost.
func (t *Terminal) startReading() {
	if t.keys != nil {
		return
	}
	t.keys = make(chan []byte, 16)
	go func() {
		b := make([]byte, 256)
		for {
			n, err := t.In.Read(b)
			if n > 0 {
				t.keys <- append([]byte(nil), b[:n]...)
			}
			if err != nil {
				close(t.keys)
				return
			}
		}
	}()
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
	fmt.Fprintf(t.Out, "   %s\n", Printable(question))
	for i, o := range options {
		mark := ""
		if i == preset {
			mark = "  <-"
		}
		fmt.Fprintf(t.Out, "     %2d  %s%s\n", i+1, oneLine(o), mark)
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
		if t.cancelled.Load() {
			return -1
		}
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
	fmt.Fprintf(t.Out, "   [Enter, or %d s without typing = search back from now]: ", int(timeout.Seconds()))
	t.mu.Unlock()
	wait := timeout
	for {
		s, ok := t.readLine(wait)
		if !ok {
			fmt.Fprintln(t.Out, "(no answer)")
			return time.Time{}, false, false
		}
		if s == "" {
			return time.Time{}, false, false
		}
		d, exact, err := ParseHint(s, time.Now())
		if err == nil {
			if exact {
				t.Info("Date: %s", d.Format("Mon 02.01.2006 15:04"))
			} else {
				t.Info("Date: %s", d.Format("Mon 02.01.2006"))
			}
			return d, exact, true
		}
		t.mu.Lock()
		fmt.Fprintf(t.Out, "   %v - try again (Enter = back from now): ", err)
		t.mu.Unlock()
		wait = 0 // no timeout once the user started typing
	}
}

// Confirm asks a yes/no question. Enter means yes; n, no, nein mean no; no answer within
// timeout and a run without a terminal mean onTimeout.
func (t *Terminal) Confirm(question string, timeout time.Duration, onTimeout bool) bool {
	word := map[bool]string{true: "yes", false: "no"}
	if !t.Live {
		t.Info("%s %s", question, word[onTimeout])
		return onTimeout
	}
	t.mu.Lock()
	t.clearLine()
	switch {
	case timeout > 0 && onTimeout:
		fmt.Fprintf(t.Out, "   %s [Y/n, Enter or %d s = yes]: ", Printable(question), int(timeout.Seconds()))
	case timeout > 0:
		fmt.Fprintf(t.Out, "   %s [Y/n, Enter = yes, %d s = no]: ", Printable(question), int(timeout.Seconds()))
	default:
		fmt.Fprintf(t.Out, "   %s [Y/n, Enter = yes]: ", Printable(question))
	}
	t.mu.Unlock()
	s, ok := t.readLine(timeout)
	if t.cancelled.Load() {
		fmt.Fprintln(t.Out, "   no (Ctrl+C)")
		return false
	}
	if !ok {
		fmt.Fprintln(t.Out, word[onTimeout])
		return onTimeout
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
