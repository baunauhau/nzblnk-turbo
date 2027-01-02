package viz

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// The search part of the board: one lane per group, in four phases.
//
//	1 dating    the article numbers of the two ends dial in on the post's date: the digits
//	            the two share are fixed, the others spin; the stars close in from both sides
//	2 probing   battleship probes of 100 subjects at spots of the window
//	3 scanning  every subject, the 5,000-article ranges nearest the start or a hit first
//	4 reading   the post's overview lines (message-ids, sizes): the NZB
//
// The scan bar shows where was read (█ read, ▓▒ partly, · a probe, ♦ the post), not a
// share. Glyphs only from CP437 (every console font has them).

// the xterm-256 colours (Terminal.app, GNOME/MATE, Windows Terminal all have them), drawn
// on their own dark background whatever the terminal's theme
const (
	cHi    = "38;5;84" // bright green: fixed digits, the phase texts
	cMid   = "38;5;35" // green: read
	cDim   = "38;5;22" // dark green: the spinner
	cFaint = "38;5;236"
	cTxt   = "38;5;194" // the text
	cGray  = "38;5;108"
	cAmb   = "38;5;214" // amber: spinning digits, stars, the post
	cCyan  = "38;5;81"  // a probe in flight
	cRed   = "38;5;209"
	bgDark = "48;5;232"
)

// c colours text in the board's palette (plain without colour).
func (s Style) c(code, text string) string {
	if !s.Color || text == "" {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[22;" + cTxt + "m"
}
func (s Style) cb(code, text string) string { return s.c("1;"+code, text) } // bold

// phase of a lane
type phase int

const (
	phDating phase = iota
	phFound        // the date is found, the scan has not started
	phProbing
	phScanning
	phReading
	phReady   // the post is loaded
	phNothing // not in this group (or the lookup failed)
)

type lane struct {
	group string
	d     *Dates
	sc    *Scan
}

// lanes: the groups in the order their lookup or scan started.
func (b *Board) lanes() []lane {
	var out []lane
	at := map[string]int{}
	for _, d := range b.Dates {
		at[d.Group] = len(out)
		out = append(out, lane{group: d.Group, d: d})
	}
	scans := b.Scans
	if len(scans) == 0 && b.Scan != nil { // (the demo sets one scan)
		scans = []*Scan{b.Scan}
		if b.Scan.Post == nil {
			b.Scan.Post = b.Post
		}
		if b.Scan.Load == nil {
			b.Scan.Load = b.Load
		}
	}
	for _, sc := range scans {
		if i, ok := at[sc.Group]; ok {
			out[i].sc = sc
			continue
		}
		at[sc.Group] = len(out)
		out = append(out, lane{group: sc.Group, sc: sc})
	}
	return out
}

func (l lane) phase(now time.Time) phase {
	if l.sc == nil {
		switch {
		case l.d == nil || !l.d.Done:
			return phDating
		case l.d.Result == "failed":
			return phNothing
		}
		return phFound
	}
	sc := l.sc
	if l.d != nil && l.d.Done && now.Sub(l.d.DoneAt) < 1200*time.Millisecond && len(sc.Hits) == 0 {
		return phFound // a moment for the FOUND
	}
	loaded := sc.Load != nil && SpanTotal(sc.Load.Read, sc.Load.First, sc.Load.Last) >= SpanTotal(sc.Load.Ranges, sc.Load.First, sc.Load.Last)
	switch {
	case sc.Done && len(sc.Hits) == 0:
		return phNothing
	case sc.Done && (sc.Load == nil || loaded):
		return phReady
	case sc.Done:
		return phReading
	case len(sc.Hits) == 0:
		return phProbing
	}
	return phScanning
}

// renderLanes: the phase counts, a rule, then each group's lane.
func (b *Board) renderLanes(width int, st Style, compact bool) []string {
	ls := b.lanes()
	if len(ls) == 0 {
		return nil
	}
	now := time.Now()
	if !b.End.IsZero() {
		now = b.End.Add(time.Hour) // (a finished board shows no flash)
	}
	var n [7]int
	for _, l := range ls {
		n[l.phase(now)]++
	}
	cnt := func(i int) string {
		if i == 0 {
			return st.c(cGray, "0")
		}
		return st.cb(cAmb, fmt.Sprint(i))
	}
	// what each phase reads, where there is room
	cmd := func(c string) string {
		if width < 92 {
			return ""
		}
		return st.c(cGray, " ("+c+")")
	}
	out := []string{"",
		" " + st.c(cGray, "1 dating ") + cnt(n[phDating]) + cmd("HDR Date") + st.c(cGray, "   2 probing ") + cnt(n[phProbing]) +
			st.c(cGray, "   3 scanning ") + cnt(n[phScanning]) + cmd("HDR Subject") + st.c(cGray, "   4 reading ") + cnt(n[phReading]) + cmd("XOVER"),
		" " + st.c(cFaint, strings.Repeat("═", width-2))}
	// the numbers' width: the largest end of any lane
	nw := 11
	for _, l := range ls {
		if l.d != nil {
			nw = max(nw, len(group(l.d.Last)))
		}
		if l.sc != nil {
			nw = max(nw, len(group(l.sc.Last)))
		}
	}
	m := width - 2 - 2*nw - 4 // the bar between the numbers
	for _, l := range ls {
		if !compact {
			out = append(out, "")
		}
		out = append(out, b.laneLines(l, now, nw, m, st, compact)...)
	}
	return out
}

func (b *Board) laneLines(l lane, now time.Time, nw, m int, st Style, compact bool) []string {
	ph := l.phase(now)
	d, sc := l.d, l.sc
	var status string
	switch ph {
	case phDating:
		_, _, k, ln := dialEnds(d)
		status = st.c(cAmb, fmt.Sprintf("1 dating    %d/%d digits", k, ln))
	case phFound:
		status = st.cb(cHi, "■ DATE FOUND")
	case phProbing:
		status = st.c(cAmb, fmt.Sprintf("2 probing   %d spots", len(sc.Samples)))
	case phScanning:
		read := SpanTotal(sc.Read, sc.First, sc.Last)
		status = st.c(cAmb, fmt.Sprintf("3 scanning  %s of %s articles", short(float64(read)), short(float64(sc.Last-sc.First+1))))
	case phReading:
		status = st.c(cAmb, "4 reading   "+files(sc.Post))
	case phReady:
		status = st.cb(cHi, "√ NZB ready")
		if sc.Post != nil {
			status += st.c(cHi, "  "+files(sc.Post))
		}
	case phNothing:
		status = st.c(cGray, "· not in this group")
		if sc != nil && sc.Note != "" {
			status = st.c(cRed, "x "+sc.Note)
		} else if d != nil && d.Result == "failed" {
			status = st.c(cRed, "x date lookup failed")
		}
	}
	right := ""
	if d != nil && d.Sent > 0 {
		right = fmt.Sprintf("   %d date probe", d.Sent)
		if d.Sent != 1 {
			right += "s"
		}
		if d.Cached {
			right += ", from the cache"
		}
	}
	if sc != nil && len(sc.Hits) > 0 {
		h := hitCount(sc)
		right += fmt.Sprintf("   %s hit", group(h))
		if h != 1 {
			right += "s"
		}
	}
	head := "  " + st.cb(cTxt, shortGroup(l.group)) + "   " + status + st.c(cGray, right)
	// the numbers and the bar
	var left, mid, rightNum string
	switch ph {
	case phDating:
		lo, hi, k, _ := dialEnds(d)
		left = dial(lo, k, nw, -1, b.Frame, st)
		rightNum = dial(hi, k, nw, 1, b.Frame, st)
		mid = closing(d, m, b.Frame, st)
	case phFound:
		a := fmt.Sprint(d.Article)
		if d.Article == 0 && sc != nil {
			a = fmt.Sprint(sc.Center)
		}
		left, rightNum = dial(a, len(a), nw, -1, 0, st), dial(a, len(a), nw, 1, 0, st)
		mid = found(m, b.Frame, st)
	default:
		if sc == nil { // a failed lookup
			return []string{head}
		}
		left = st.c(cGray, fmt.Sprintf("%*s", nw, group(sc.First)))
		rightNum = st.c(cGray, fmt.Sprintf("%-*s", nw, group(sc.Last)))
		mid = scanBar(sc, m, st)
	}
	bar := "  " + left + "  " + mid + "  " + rightNum
	if compact {
		return []string{head, bar}
	}
	return []string{head, bar, b.below(l, ph, nw, m, st)}
}

// below: the dates of the two ends while dating, else what happens now, centred.
func (b *Board) below(l lane, ph phase, nw, m int, st Style) string {
	d, sc := l.d, l.sc
	width := 2*nw + m + 4
	if ph == phDating {
		L, R := "start of the group", "newest article"
		if !d.LoAt.IsZero() {
			L = d.LoAt.Format("02.01.2006") + " (" + delta(d.LoAt.Sub(d.Want)) + ")"
		}
		if !d.HiAt.IsZero() {
			R = "(" + delta(d.HiAt.Sub(d.Want)) + ") " + d.HiAt.Format("02.01.2006")
		}
		// the end farther from the date in amber
		far := -1
		if !d.LoAt.IsZero() && !d.HiAt.IsZero() && d.HiAt.Sub(d.Want) > d.Want.Sub(d.LoAt) {
			far = 1
		}
		lc, rc := cAmb, cGray
		if far > 0 {
			lc, rc = cGray, cAmb
		}
		return "  " + st.c(lc, L) + strings.Repeat(" ", max(1, width-len([]rune(L))-len([]rune(R)))) + st.c(rc, R)
	}
	var text string
	switch ph {
	case phFound:
		text = d.Want.Format("02.01.2006 15:04")
	case phProbing:
		text = "probing spots · scanning from the start point"
		if sc.Start != "" && sc.Start != "start" {
			text = "probing spots · scanning from " + sc.Start
		}
	case phScanning:
		text = "post hit · every connection reads the ranges nearest it"
	case phReading:
		text = "reading the overview of the post's articles"
	case phReady:
		text = "NZB ready"
		if sc.Post != nil {
			text += " · " + files(sc.Post)
		}
	case phNothing:
		text = "no article of the post in the window"
	}
	if sc != nil && sc.Note != "" && ph != phNothing {
		text += " · " + sc.Note
	}
	pos := max(0, nw+2+(m-len([]rune(text)))/2)
	return "  " + strings.Repeat(" ", pos) + st.cb(cHi, text)
}

// dialEnds: the article numbers of the bracket around the date (the group's ends before
// the first answers), as digits of one length, and how many leading digits they share.
func dialEnds(d *Dates) (lo, hi string, k, n int) {
	a, z := d.LoArt, d.HiArt
	if a <= 0 {
		a = d.First
	}
	if z <= 0 {
		z = d.Last
	}
	n = len(fmt.Sprint(max(d.Last, z)))
	lo, hi = fmt.Sprintf("%0*d", n, a), fmt.Sprintf("%0*d", n, z)
	for k < n && lo[k] == hi[k] {
		k++
	}
	return lo, hi, k, n
}

// dial: the digits with thousands commas, the first k fixed (bold), the others spinning
// with the frame; side -1 right-aligned (the left end), +1 left-aligned.
func dial(digits string, k, nw int, side int, frame int, st Style) string {
	var b strings.Builder
	w := 0
	n := len(digits)
	lead := true // fixed leading zeros (a group whose ends differ in length) are blank
	for i := 0; i < n; i++ {
		lead = lead && i < k && digits[i] == '0' && i < n-1
		if i > 0 && (n-i)%3 == 0 {
			if lead {
				b.WriteString(" ")
			} else {
				b.WriteString(st.c(cDim, ","))
			}
			w++
		}
		if lead {
			b.WriteString(" ")
		} else if i < k {
			b.WriteString(st.cb(cHi, digits[i:i+1]))
		} else {
			spin := (frame*(2+i%3) + i*7 + max(0, side)*3) % 10
			col := cAmb
			if i == k {
				col = "1;" + cAmb
			}
			b.WriteString(st.c(col, fmt.Sprint(spin)))
		}
		w++
	}
	pad := strings.Repeat(" ", max(0, nw-w))
	if side < 0 {
		return pad + b.String()
	}
	return b.String() + pad
}

// closing: the stars close in from both sides as the bracket narrows; in the middle the
// time still between the two ends and a spinner.
func closing(d *Dates, m, frame int, st Style) string {
	r0 := float64(max(d.Last-d.First, 2))
	lo, hi := d.LoArt, d.HiArt
	if lo <= 0 {
		lo = d.First
	}
	if hi <= 0 {
		hi = d.Last
	}
	const tol = 5000.0
	p := math.Log(r0/math.Max(float64(hi-lo), tol)) / math.Log(r0/tol)
	p = math.Max(0, math.Min(1, p))
	s := int(p * float64(m/2-8))
	inner := m - 2*s
	label := ""
	if !d.LoAt.IsZero() && !d.HiAt.IsZero() {
		label = " ±" + delta(d.HiAt.Sub(d.LoAt) / 2)[1:] + " "
	}
	var b strings.Builder
	b.WriteString(st.cb(cAmb, strings.Repeat("*", s)))
	from := (inner - len(label)) / 2
	spin := `|/-\`
	for x := 0; x < inner; x++ {
		if label != "" && x >= from && x < from+len(label) {
			b.WriteString(st.cb(cTxt, label[x-from:x-from+1]))
			continue
		}
		ch := string(spin[(frame+x)%4])
		if d.InFlight > 0 && x == (frame*2)%inner {
			b.WriteString(st.cb(cCyan, "○"))
			continue
		}
		if math.Abs(math.Mod(float64(frame)*0.8, float64(inner))-float64(x)) < 3 {
			b.WriteString(st.c(cMid, ch))
		} else {
			b.WriteString(st.c(cDim, ch))
		}
	}
	b.WriteString(st.cb(cAmb, strings.Repeat("*", s)))
	return b.String()
}

// found: ***** FOUND *****, flashing.
func found(m, frame int, st Style) string {
	word := " FOUND "
	side := (m - len(word)) / 2
	a, z := cAmb, cHi
	if (frame>>1)%2 == 0 {
		a, z = z, a
	}
	return st.cb(a, strings.Repeat("*", side)) + st.cb(z, word) + st.cb(a, strings.Repeat("*", m-side-len(word)))
}

// scanBar: the window in m cells: where was read.
func scanBar(sc *Scan, m int, st Style) string {
	var b strings.Builder
	size := sc.Last - sc.First + 1
	per := float64(size) / float64(m)
	for i := 0; i < m; i++ {
		from := sc.First + int64(float64(i)*per)
		to := max(from, sc.First+int64(float64(i+1)*per)-1)
		c := Span{from, to}
		frac := float64(SpanTotal(sc.Read, from, to)) / float64(to-from+1)
		switch {
		case overlaps(sc.Hits, c):
			b.WriteString(st.cb(cAmb, "♦"))
		case frac >= 0.95:
			b.WriteString(st.c(cMid, "█"))
		case frac > 0.5:
			b.WriteString(st.c(cMid, "▓"))
		case frac > 0.02:
			b.WriteString(st.c(cMid, "▒"))
		case overlaps(sc.Samples, c):
			b.WriteString(st.cb(cGray, "·"))
		default:
			b.WriteString(st.c(cFaint, "░"))
		}
	}
	return b.String()
}

func files(p *Post) string {
	if p == nil {
		return ""
	}
	done := 0
	for _, f := range p.Files {
		if f == Complete {
			done++
		}
	}
	return fmt.Sprintf("%d/%d files", done, len(p.Files))
}

func hitCount(sc *Scan) int64 {
	var n int64
	for _, h := range sc.Hits {
		n += h.To - h.From + 1
	}
	if sc.HitN > 0 {
		return int64(sc.HitN)
	}
	return n
}

// delta: -0d 08h 40m.
func delta(d time.Duration) string {
	s := "+"
	if d < 0 {
		s, d = "-", -d
	}
	return fmt.Sprintf("%s%dd %02dh %02dm", s, int(d.Hours())/24, int(d.Hours())%24, int(d.Minutes())%60)
}
