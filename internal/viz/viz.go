// Package viz draws the live board of a search: the sources, the date lookup with its
// probes, the search window with the battleship samples and the outward scan, and the
// post as it fills. The board is a model; Render turns it into lines, Screen redraws them
// in a terminal. A search (or the demo) changes the model under its lock.
package viz

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
)

// State of a source.
type State int

const (
	Waiting State = iota
	Running
	Done    // found something
	Nothing // found nothing, or failed
)

// Source is one line of the board: a search engine or a server.
type Source struct {
	Name   string
	State  State
	Result string        // "13/14 files" when done
	Took   time.Duration // when done
}

// Probe of the date lookup: a position in the group (0..1) and how it matters now.
type Probe struct {
	Pos   float64
	State ProbeState
}

// ProbeState: a probe is first asked, then far from the date (grey) or one of the two
// that hold the date between them (bold).
type ProbeState int

const (
	Asking ProbeState = iota
	Far
	Near
)

// Dates is the date lookup of a group.
type Dates struct {
	Group  string
	Target string  // the date looked for, as shown
	Lo, Hi float64 // the range that still holds the date (0..1 of the group)
	// LoText, HiText: the bounds as shown left and right below the zoom ("25.12. 13:41")
	LoText, HiText string
	Probes         []Probe
	Round          int // the demo's rounds; 0 = none (the real lookup has no rounds)
	InFlight       int // probes not answered yet
	Done           bool
	Article        int64  // the result
	Result         string // the result as shown (else Article)
	Note           string // "from the date cache"
	Cached         bool   // the lookup started from the date cache
}

// Span is a range of article numbers.
type Span struct{ From, To int64 }

// Scan is the search in one group's window.
type Scan struct {
	Group       string
	First, Last int64  // the window
	Center      int64  // where reading starts
	Start       string // what Center is: "" = the date of the link
	Read        []Span
	Samples     []Span // battleship samples read
	Hits        []Span // articles of the post found
	Note        string // "only around the files found before"
}

// Load is the loading of the post: the overview lines of its articles (message-ids,
// sizes), asked for in ranges while the scan goes on and after it.
type Load struct {
	Group       string
	First, Last int64  // from the first range to the last
	Ranges      []Span // asked for
	Read        []Span // read
}

// Post is what has been found of the post.
type Post struct {
	Files        []FileState
	Segments, Of int
}

// FileState of one file of the post.
type FileState int

const (
	Missing FileState = iota
	Partial
	Complete
)

// Board is the whole display.
type Board struct {
	mu       sync.Mutex
	Title    string
	Version  string
	Start    time.Time
	End      time.Time // zero while running
	Sources  []*Source
	Conns    int // in use
	MaxConns int
	Rate     float64 // MB/s
	Articles float64 // articles per second
	// Owner is the source the dates, scan and post belong to: drawn below it while it
	// runs and after it ended, until another source takes them over
	Owner *Source
	Dates []*Dates // one per group
	Scan  *Scan
	Post  *Post
	Load  *Load
	Log   []string
}

// Do changes the board under its lock.
func (b *Board) Do(f func(b *Board)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	f(b)
}

// Logf adds a line to the text part below the board.
func (b *Board) Logf(format string, a ...any) {
	b.Do(func(b *Board) { b.Log = append(b.Log, fmt.Sprintf(format, a...)) })
}

// Addf is Logf for use inside Do (the lock is held there).
func (b *Board) Addf(format string, a ...any) { b.Log = append(b.Log, fmt.Sprintf(format, a...)) }

// Style: the few attributes the board uses.
type Style struct{ Color bool }

func (s Style) wrap(code, text string) string {
	if !s.Color || text == "" {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}
func (s Style) dim(t string) string  { return s.wrap("2", t) }
func (s Style) bold(t string) string { return s.wrap("1", t) }
func (s Style) scan(t string) string { return s.wrap("36", t) }   // cyan: read
func (s Style) hit(t string) string  { return s.wrap("1;33", t) } // bold yellow: near probes
func (s Style) post(t string) string { return s.wrap("1;32", t) } // bold green: the post
func (s Style) part(t string) string { return s.wrap("33", t) }   // yellow: part of a file
func (s Style) good(t string) string { return s.wrap("32", t) }
func (s Style) bad(t string) string  { return s.wrap("31", t) }

// Render returns the board as lines of at most width columns (the board part only; the
// log comes from LogLines).
func (b *Board) Render(width int, st Style) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.render(width, st, false)
}

// RenderCompact is Render for a short terminal: a finished date lookup is one line, a
// running one has no zoom, and the legend is left out.
func (b *Board) RenderCompact(width int, st Style) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.render(width, st, true)
}

func (b *Board) render(width int, st Style, compact bool) []string {
	if width < 40 {
		width = 40
	}
	bar := width - 4 // the bars, inside "  │…│"
	var out []string
	end := b.End
	if end.IsZero() {
		end = time.Now()
	}
	left := " nzblnk-turbo " + b.Version
	if b.Title != "" {
		left += " · " + b.Title
	}
	out = append(out, st.bold(pad(left, fmt.Sprintf("%.1f s", end.Sub(b.Start).Seconds()), width)))
	nameW := 14
	for _, s := range b.Sources {
		nameW = max(nameW, len(s.Name))
	}
	for _, s := range b.Sources {
		var mark string
		switch s.State {
		case Waiting:
			mark = st.dim(" · ")
		case Running:
			mark = st.bold(" ▸ ")
		case Done:
			mark = st.good(" ✓ ")
		default:
			mark = st.dim(" ✗ ")
		}
		name := fmt.Sprintf("%-*s", nameW, s.Name)
		right := ""
		if s.State == Done || s.State == Nothing {
			right = fmt.Sprintf("%.1f s", s.Took.Seconds())
		}
		text := s.Result
		looking := false
		for _, d := range b.Dates {
			looking = looking || !d.Done && d.Note == ""
		}
		if s.State == Running && looking && b.Scan == nil {
			text = "looking up where the dates lie in the groups"
		} else if s.State == Running && b.MaxConns > 0 {
			text = fmt.Sprintf("%d/%d connections", b.Conns, b.MaxConns)
			if b.Rate > 0 {
				text += fmt.Sprintf(" · %.1f MB/s", b.Rate)
			}
			if b.Articles > 0 {
				text += fmt.Sprintf(" · %s articles/s", short(b.Articles))
			}
		}
		if s.State == Waiting {
			text = "waiting"
			name, text = st.dim(name), st.dim(text)
		}
		line := mark + name + " " + text
		out = append(out, pad(line, right, width))
		if s != b.Owner {
			continue
		}
		// the three phases, a blank line before each
		for i, d := range b.Dates {
			if i == 0 {
				out = append(out, "")
			}
			out = append(out, b.renderDates(d, bar, st, compact)...)
		}
		if sc := b.Scan; sc != nil {
			out = append(out, "")
			out = append(out, b.renderScan(sc, bar, st, compact)...)
		}
		if p := b.Post; p != nil {
			out = append(out, renderPost(p, bar-46, st))
		}
		if ld := b.Load; ld != nil {
			out = append(out, "")
			out = append(out, renderLoad(ld, bar, st)...)
		}
	}
	for i, l := range out { // (the phase names take room: a long head line is cut)
		out[i] = Cut(l, width)
	}
	return out
}

// renderDates: the probes over the whole group, the range that still holds the date in
// normal weight, the rest grey; below, the range itself zoomed to the full width.
func (b *Board) renderDates(d *Dates, bar int, st Style, compact bool) []string {
	head := fmt.Sprintf("   %s%s · %s", label("Find date"), shortGroup(d.Group), d.Target)
	switch {
	case d.Note != "":
		head += " · " + d.Note
	case d.Done && d.Result != "":
		head += " → " + d.Result
	case d.Done:
		head += fmt.Sprintf(" → article %s", group(d.Article))
	case d.Cached:
		head += fmt.Sprintf(" · from the cache, %d probes, %d out", len(d.Probes), d.InFlight)
	case d.Round > 0:
		head += fmt.Sprintf(" · round %d, %d probes", d.Round, len(d.Probes))
	default:
		head += fmt.Sprintf(" · %d probes, %d out", len(d.Probes), d.InFlight)
	}
	lines := []string{head}
	if compact && d.Done {
		return lines
	}
	whole := make([]string, bar)
	for i := range whole {
		x := (float64(i) + 0.5) / float64(bar)
		if x >= d.Lo && x <= d.Hi {
			whole[i] = st.bold("─")
		} else {
			whole[i] = st.dim("─")
		}
	}
	zw := bar - 6 // "╰zoom " and "╯"
	zoom := make([]string, zw)
	for i := range zoom {
		zoom[i] = st.dim("·")
	}
	span := math.Max(d.Hi-d.Lo, 1e-12)
	// several probes in one cell: the one that matters most is shown
	rank := func(s ProbeState) int { return map[ProbeState]int{Far: 1, Asking: 2, Near: 3}[s] }
	wr, zr := make([]int, bar), make([]int, zw)
	for _, p := range d.Probes {
		r := rank(p.State)
		if i := clamp(int(p.Pos*float64(bar)), bar); r > wr[i] {
			whole[i], wr[i] = probeMark(p.State, st), r
		}
		if p.Pos >= d.Lo && p.Pos <= d.Hi {
			if i := clamp(int((p.Pos-d.Lo)/span*float64(zw)), zw); r > zr[i] {
				zoom[i], zr[i] = probeMark(p.State, st), r
			}
		}
	}
	lines = append(lines, "  │"+strings.Join(whole, "")+"│")
	if !d.Done && d.Note == "" {
		if !compact {
			lines = append(lines, "  "+st.dim("╰zoom")+" "+strings.Join(zoom, "")+" "+st.dim("╯"))
		}
		if d.LoText != "" || d.HiText != "" {
			lines = append(lines, pad("        "+st.hit("┃")+" "+d.LoText, d.HiText+" "+st.hit("┃")+" ", bar+4))
		}
	}
	return lines
}

func probeMark(s ProbeState, st Style) string {
	switch s {
	case Asking:
		return st.bold("○")
	case Near:
		return st.hit("┃")
	default:
		return st.dim("│")
	}
}

// renderScan: the whole window over the full width. Grey dots are not read yet; thin
// marks are battleship samples (bold yellow when they hit the post); cyan is read by the
// outward scan; the found parts of the post are thick yellow blocks. Below, the start.
func (b *Board) renderScan(sc *Scan, bar int, st Style, compact bool) []string {
	size := sc.Last - sc.First + 1
	read := SpanTotal(append(append([]Span{}, sc.Read...), sc.Samples...), sc.First, sc.Last)
	head := fmt.Sprintf("   %s%s · %s articles · %d %% read", label("Find headers"), shortGroup(sc.Group), short(float64(size)), int(100*float64(read)/float64(max(size, 1))))
	if n := len(sc.Samples); n > 0 {
		head += fmt.Sprintf(" · %d samples, %d hit", n, countHits(sc.Samples, sc.Hits))
	}
	cells := make([]string, bar)
	per := float64(size) / float64(bar)
	for i := range cells {
		from := sc.First + int64(float64(i)*per)
		to := sc.First + int64(float64(i+1)*per) - 1
		if to < from {
			to = from
		}
		c := Span{from, to}
		hit, sample, sampleHit := overlaps(sc.Hits, c), overlaps(sc.Samples, c), false
		if sample && hit {
			for _, s := range sc.Samples {
				if s.From <= to && s.To >= from && overlaps(sc.Hits, s) {
					sampleHit = true
				}
			}
		}
		frac := float64(SpanTotal(sc.Read, from, to)) / float64(to-from+1)
		switch {
		case sampleHit:
			cells[i] = st.post("▌")
		case hit:
			cells[i] = st.post("█")
		case frac >= 0.95:
			cells[i] = st.scan("━")
		case frac > 0.05:
			cells[i] = st.scan("╌")
		case sample:
			cells[i] = "╷"
		default:
			cells[i] = st.dim("·")
		}
	}
	at := clamp(int(float64(sc.Center-sc.First)/per), bar)
	label := sc.Start
	if label == "" {
		label = "date of the link"
	}
	marker := strings.Repeat(" ", at) + "▲ " + label
	if at > bar-len([]rune(label))-3 {
		marker = strings.Repeat(" ", max(at-len([]rune(label))-1, 0)) + label + " ▲"
	}
	// a note goes on the side of the marker line that is free
	if n := []rune(sc.Note); len(n) > 0 {
		if room := bar - len([]rune(marker)) - 3; at < bar/2 && room >= len(n) {
			marker += strings.Repeat(" ", room-len(n)+2) + sc.Note
		} else if at >= bar/2 && at-len([]rune(label))-4 >= len(n) {
			m := []rune(marker)
			copy(m, n)
			marker = string(m)
		} else {
			head += " · " + sc.Note
		}
	}
	legend := st.post("█") + " post found  " + st.post("▌") + " sample hit  " + st.scan("━") + " read  " +
		"╷ sample  " + st.dim("·") + " not read yet"
	if compact {
		return []string{head, "  │" + strings.Join(cells, "") + "│", "   " + st.dim(marker)}
	}
	return []string{head, "  │" + strings.Join(cells, "") + "│", "   " + st.dim(marker), "   " + legend}
}

// renderPost: one box per file (full, part, missing) and the segments.
func renderPost(p *Post, boxes int, st Style) string {
	var b strings.Builder
	done := 0
	for _, f := range p.Files {
		if f == Complete {
			done++
		}
	}
	// at most boxes boxes: a box then stands for several files (full only when all are)
	boxes = max(min(boxes, 40), 8)
	per := (len(p.Files) + boxes - 1) / boxes
	for i := 0; i < len(p.Files); i += per {
		f := Complete
		some := false
		for _, g := range p.Files[i:min(i+per, len(p.Files))] {
			if g != Complete {
				f = Partial
			}
			if g != Missing {
				some = true
			}
		}
		if !some {
			f = Missing
		}
		switch f {
		case Complete:
			b.WriteString(st.post("■"))
		case Partial:
			b.WriteString(st.part("◧"))
		default:
			b.WriteString(st.dim("□"))
		}
	}
	segs := group(int64(p.Segments)) + " segments"
	if p.Of > 0 {
		segs = group(int64(p.Segments)) + "/" + group(int64(p.Of)) + " segments"
	}
	return fmt.Sprintf("   %s%s  %d/%d files complete · %s", label("  files"), b.String(), done, len(p.Files), segs)
}

// labelW: the width of the phase names, so what follows them lines up
const labelW = 14

func label(s string) string { return fmt.Sprintf("%-*s", labelW, s) }

// shortGroup: alt.binaries.x as a.b.x (as on the index page)
func shortGroup(g string) string {
	if r, ok := strings.CutPrefix(g, "alt.binaries."); ok {
		return "a.b." + r
	}
	return g
}

// renderLoad: the span of the post's ranges over the full width; grey dots are asked for,
// green is read, blank holds none of the post.
func renderLoad(ld *Load, bar int, st Style) []string {
	size := ld.Last - ld.First + 1
	want := SpanTotal(ld.Ranges, ld.First, ld.Last)
	got := SpanTotal(ld.Read, ld.First, ld.Last)
	head := fmt.Sprintf("   %s%s · %d ranges · %d %% loaded", label("Load posts"), shortGroup(ld.Group), len(ld.Ranges), int(100*float64(got)/float64(max(want, 1))))
	cells := make([]string, bar)
	per := float64(size) / float64(bar)
	for i := range cells {
		from := ld.First + int64(float64(i)*per)
		to := max(from, ld.First+int64(float64(i+1)*per)-1)
		w := SpanTotal(ld.Ranges, from, to)
		r := SpanTotal(ld.Read, from, to)
		switch {
		case w == 0:
			cells[i] = " "
		case r >= w:
			cells[i] = st.post("━")
		case r > 0:
			cells[i] = st.post("╌")
		default:
			cells[i] = st.dim("·")
		}
	}
	return []string{head, "  │" + strings.Join(cells, "") + "│"}
}

// LogLines: the last n lines of the log.
func (b *Board) LogLines(n int) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if n <= 0 {
		return nil
	}
	if len(b.Log) > n {
		return append([]string{}, b.Log[len(b.Log)-n:]...)
	}
	return append([]string{}, b.Log...)
}

// Cut shortens s to width visible columns, keeping its escape sequences.
func Cut(s string, width int) string {
	if visible(s) <= width {
		return s
	}
	var b strings.Builder
	n, esc := 0, false
	for _, r := range s {
		switch {
		case esc:
			b.WriteRune(r)
			if r == 'm' {
				esc = false
			}
			continue
		case r == '\x1b':
			esc = true
			b.WriteRune(r)
			continue
		}
		if n >= width-1 {
			break
		}
		b.WriteRune(r)
		n++
	}
	return b.String() + "…\x1b[0m"
}

func pad(left, right string, width int) string {
	n := width - visible(left) - visible(right)
	if n < 1 {
		n = 1
	}
	return left + strings.Repeat(" ", n) + right
}

// visible counts the runes outside escape sequences.
func visible(s string) int {
	n, esc := 0, false
	for _, r := range s {
		switch {
		case esc:
			if r == 'm' {
				esc = false
			}
		case r == '\x1b':
			esc = true
		default:
			n++
		}
	}
	return n
}

func clamp(i, n int) int {
	if i < 0 {
		return 0
	}
	if i >= n {
		return n - 1
	}
	return i
}

func overlaps(list []Span, c Span) bool {
	for _, s := range list {
		if s.From <= c.To && s.To >= c.From {
			return true
		}
	}
	return false
}

func countHits(samples, hits []Span) int {
	n := 0
	for _, s := range samples {
		if overlaps(hits, s) {
			n++
		}
	}
	return n
}

// SpanTotal: articles of list inside [from, to] (spans may overlap; small lists).
func SpanTotal(list []Span, from, to int64) int64 {
	var marks []Span
	for _, s := range list {
		a, b := max(s.From, from), min(s.To, to)
		if a <= b {
			marks = append(marks, Span{a, b})
		}
	}
	if len(marks) == 0 {
		return 0
	}
	// merge
	for i := 1; i < len(marks); i++ {
		for j := i; j > 0 && marks[j].From < marks[j-1].From; j-- {
			marks[j], marks[j-1] = marks[j-1], marks[j]
		}
	}
	var total int64
	cur := marks[0]
	for _, m := range marks[1:] {
		if m.From <= cur.To+1 {
			cur.To = max(cur.To, m.To)
			continue
		}
		total += cur.To - cur.From + 1
		cur = m
	}
	return total + cur.To - cur.From + 1
}

// short: 1.4 M, 182 k.
func short(v float64) string {
	switch {
	case v >= 1e9:
		return fmt.Sprintf("%.2f G", v/1e9)
	case v >= 1e6:
		return fmt.Sprintf("%.2f M", v/1e6)
	case v >= 1e3:
		return fmt.Sprintf("%.0f k", v/1e3)
	}
	return fmt.Sprintf("%.0f", v)
}

// group: 2,259,132,466.
func group(n int64) string {
	s := fmt.Sprint(n)
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Ago: a signed distance in time, short ("-2 h 19 min", "+41 min", "±0").
func Ago(d time.Duration) string {
	sign := "+"
	if d < 0 {
		sign, d = "-", -d
	}
	switch {
	case d < time.Minute:
		return "±0 min"
	case d < time.Hour:
		return fmt.Sprintf("%s%d min", sign, int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%s%d h %d min", sign, int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%s%d days", sign, int(d.Hours()/24))
}
