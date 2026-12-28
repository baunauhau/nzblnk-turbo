package nzb

import (
	"errors"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Overview is one parsed XOVER line.
type Overview struct {
	Number    int
	Subject   string
	From      string
	Date      time.Time // zero if the field cannot be parsed
	MessageID string
	Bytes     int
	Lines     int
}

// ErrOverview: the line is not a valid overview line.
var ErrOverview = errors.New("nzb: bad overview line")

// ParseOverview parses an XOVER line (number, subject, from, date, message-id,
// references, bytes, lines, ...).
func ParseOverview(line string) (Overview, error) {
	// the first 8 fields (as strings.SplitN(line, "\t", 9) without the allocation)
	var f [8]string
	rest := strings.TrimSpace(line)
	for i := 0; i < 8; i++ {
		k := strings.IndexByte(rest, '\t')
		if k < 0 {
			if i < 7 {
				return Overview{}, ErrOverview
			}
			f[i] = rest
			break
		}
		f[i], rest = rest[:k], rest[k+1:]
	}
	var o Overview
	var err error
	if o.Number, err = strconv.Atoi(f[0]); err != nil {
		return Overview{}, ErrOverview
	}
	o.Subject, o.From, o.MessageID = f[1], f[2], f[4]
	o.Date, _ = ParseDate(f[3]) // a broken date is not fatal
	if f[6] != "" {
		if o.Bytes, err = strconv.Atoi(f[6]); err != nil {
			return Overview{}, ErrOverview
		}
	}
	if f[7] != "" {
		if o.Lines, err = strconv.Atoi(f[7]); err != nil {
			return Overview{}, ErrOverview
		}
	}
	return o, nil
}

// Date layouts of RFC 5322, section 3.3 (as in Go's net/mail, BSD licence, The Go
// Authors), tried in order.
var dateLayouts = func() []string {
	var out []string
	for _, dow := range []string{"", "Mon, "} {
		for _, day := range []string{"2", "02"} {
			for _, year := range []string{"2006", "06"} {
				for _, sec := range []string{":05", ""} {
					for _, zone := range []string{"-0700", "MST", "-0700 (MST)"} {
						out = append(out, dow+day+" Jan "+year+" 15:04"+sec+" "+zone)
					}
				}
			}
		}
	}
	return out
}()

// ParseDate parses an article date. A trailing comment like "-0800 (UTC)" is dropped: it
// would make time.Parse prefer the zone name over the numeric offset.
func ParseDate(date string) (time.Time, error) {
	date = strings.TrimSpace(date)
	if strings.HasSuffix(date, ")") {
		if i := strings.LastIndex(date, " ("); i > 0 {
			date = date[:i]
		}
	}
	if t, ok := fastDate(date); ok {
		return t, nil
	}
	return slowDate(date)
}

// slowDate tries the layouts (a failed time.Parse builds an error value: for millions of
// overview lines that was most of the program's CPU, hence fastDate first), the one that
// fitted last first: a group's posts mostly share their form. It is tried only for a zone
// of its kind: a layout with a zone name also takes "+0100", but as offset 0 (in order,
// the numeric layout comes first). Otherwise no two layouts read a string differently
// (TestSlowDateOrder).
func slowDate(date string) (time.Time, error) {
	if i := lastLayout.Load(); zoneKind(dateLayouts[i]) == zoneKind(date) {
		if t, err := time.Parse(dateLayouts[i], date); err == nil {
			return t, nil
		}
	}
	for i, layout := range dateLayouts {
		if t, err := time.Parse(layout, date); err == nil {
			lastLayout.Store(int32(i))
			return t, nil
		}
	}
	return time.Time{}, errors.New("nzb: date cannot be parsed")
}

var lastLayout atomic.Int32

// zoneKind: how a date (or layout) gives its zone: 'n' a number, 'c' a number and a
// comment, 'a' a name.
func zoneKind(s string) byte {
	if strings.HasSuffix(s, ")") {
		return 'c'
	}
	i := strings.LastIndexByte(s, ' ')
	if i >= 0 && i+1 < len(s) && (s[i+1] == '+' || s[i+1] == '-') {
		return 'n'
	}
	return 'a'
}

func month(s string) time.Month {
	switch s {
	case "Jan":
		return 1
	case "Feb":
		return 2
	case "Mar":
		return 3
	case "Apr":
		return 4
	case "May":
		return 5
	case "Jun":
		return 6
	case "Jul":
		return 7
	case "Aug":
		return 8
	case "Sep":
		return 9
	case "Oct":
		return 10
	case "Nov":
		return 11
	case "Dec":
		return 12
	}
	return 0
}

func weekday(s string) bool {
	switch s {
	case "Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun":
		return true
	}
	return false
}

// daysIn: the days of a month.
func daysIn(m time.Month, year int) int {
	switch m {
	case 2:
		if year%4 == 0 && (year%100 != 0 || year%400 == 0) {
			return 29
		}
		return 28
	case 4, 6, 9, 11:
		return 30
	}
	return 31
}

// fastDate reads the usual form "[Mon, ]2 Jan 2006 15:04[:05] -0700" (year also "06",
// zone also GMT, UTC) by hand; ok false for anything else (slowDate then decides).
func fastDate(s string) (t time.Time, ok bool) {
	if len(s) > 5 && s[3] == ',' && s[4] == ' ' {
		if !weekday(s[:3]) {
			return t, false
		}
		s = s[5:]
	}
	num := func(n int) (int, bool) { // exactly n digits
		if len(s) < n {
			return 0, false
		}
		v := 0
		for i := 0; i < n; i++ {
			c := s[i]
			if c < '0' || c > '9' {
				return 0, false
			}
			v = v*10 + int(c-'0')
		}
		s = s[n:]
		return v, true
	}
	lit := func(c byte) bool {
		if len(s) == 0 || s[0] != c {
			return false
		}
		s = s[1:]
		return true
	}
	var day int
	if len(s) > 1 && s[1] == ' ' {
		day, ok = num(1)
	} else {
		day, ok = num(2)
	}
	if !ok || !lit(' ') || len(s) < 4 {
		return t, false
	}
	mon := month(s[:3])
	if mon == 0 || s[3] != ' ' {
		return t, false
	}
	s = s[4:]
	year, ok := num(4)
	if !ok {
		// two digits, as time.Parse reads "06": 69-99 the 1900s, else the 2000s
		if year, ok = num(2); !ok {
			return t, false
		}
		if year >= 69 {
			year += 1900
		} else {
			year += 2000
		}
	}
	if !lit(' ') {
		return t, false
	}
	h, ok := num(2)
	if !ok || !lit(':') {
		return t, false
	}
	mi, ok := num(2)
	if !ok {
		return t, false
	}
	sec := 0
	if len(s) > 0 && s[0] == ':' {
		s = s[1:]
		if sec, ok = num(2); !ok {
			return t, false
		}
	}
	if !lit(' ') {
		return t, false
	}
	off := 0
	switch {
	case s == "GMT" || s == "UTC":
	case len(s) == 5 && (s[0] == '+' || s[0] == '-'):
		sign := 1
		if s[0] == '-' {
			sign = -1
		}
		s = s[1:]
		zh, ok1 := num(2)
		zm, ok2 := num(2)
		if !ok1 || !ok2 || zm > 59 {
			return t, false
		}
		off = sign * (zh*3600 + zm*60)
	default:
		return t, false
	}
	if day < 1 || day > daysIn(mon, year) || h > 23 || mi > 59 || sec > 59 {
		return t, false
	}
	return time.Date(year, mon, day, h, mi, sec, 0, time.UTC).Add(-time.Duration(off) * time.Second), true
}
