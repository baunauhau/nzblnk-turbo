package nzb

import (
	"errors"
	"strconv"
	"strings"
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
	f := strings.SplitN(strings.TrimSpace(line), "\t", 9)
	if len(f) < 8 {
		return Overview{}, ErrOverview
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
	if i := strings.LastIndex(date, " ("); i > 0 && strings.HasSuffix(date, ")") {
		date = date[:i]
	}
	if t, ok := fastDate(date); ok {
		return t, nil
	}
	return slowDate(date)
}

// slowDate tries every layout (a failed time.Parse builds an error value: for millions of
// overview lines that was most of the program's CPU, hence fastDate first).
func slowDate(date string) (time.Time, error) {
	for _, layout := range dateLayouts {
		if t, err := time.Parse(layout, date); err == nil {
			return t, nil
		}
	}
	return time.Time{}, errors.New("nzb: date cannot be parsed")
}

var months = map[string]time.Month{"Jan": 1, "Feb": 2, "Mar": 3, "Apr": 4, "May": 5, "Jun": 6, "Jul": 7, "Aug": 8, "Sep": 9, "Oct": 10, "Nov": 11, "Dec": 12}
var weekdays = map[string]bool{"Mon": true, "Tue": true, "Wed": true, "Thu": true, "Fri": true, "Sat": true, "Sun": true}

// fastDate reads the usual form "[Mon, ]2 Jan 2006 15:04[:05] -0700" (or GMT, UTC) by
// hand; ok false for anything else (slowDate then decides).
func fastDate(s string) (t time.Time, ok bool) {
	if len(s) > 5 && s[3] == ',' && s[4] == ' ' {
		if !weekdays[s[:3]] {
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
	mon, found := months[s[:3]]
	if !found || s[3] != ' ' {
		return t, false
	}
	s = s[4:]
	year, ok := num(4)
	if !ok || !lit(' ') {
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
	if day < 1 || day > 31 || h > 23 || mi > 59 || sec > 59 {
		return t, false
	}
	t = time.Date(year, mon, day, h, mi, sec, 0, time.UTC).Add(-time.Duration(off) * time.Second)
	if t.Add(time.Duration(off)*time.Second).Day() != day { // 31 Feb and the like
		return time.Time{}, false
	}
	return t, true
}
