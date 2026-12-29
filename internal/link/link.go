package link

import (
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Link is a parsed NZBLNK URI (nzblnk:?t=title&h=header&p=password&g=group&d=date).
type Link struct {
	Header   string
	Title    string // the header when the link has none
	Password string // never log it: Link implements slog.LogValuer without it
	Groups   []string
	// Date is when the post was made: midnight local time for DD.MM.YYYY, or the exact time
	// for a Unix timestamp (Exact). Zero when the link has no usable date.
	Date  time.Time
	Exact bool
	// Warnings: problems that do not stop the search (an unreadable date)
	Warnings []string
}

// ErrNoHeader: the link has no h= parameter.
var ErrNoHeader = errors.New("link: missing h= (header)")

var (
	reDay       = regexp.MustCompile(`^([0-3]?\d)\.([01]?\d)\.((?:19|20)\d\d)$`)
	reTimestamp = regexp.MustCompile(`^[1-9]\d{9}$`)
	reDivider   = regexp.MustCompile(`[,; ]+`)
	// reGroup: what a newsgroup name holds. Anything else, above all a line break, would
	// reach the news server inside a command (GROUP …) and could add commands of its own.
	reGroup = regexp.MustCompile(`^[a-z0-9][a-z0-9._+&-]{0,200}$`)
)

// control: characters no header, title or password from a link needs, and which could
// change a terminal's output or a command line: C0 and C1 controls, DEL, line and
// paragraph separators, and the marks that turn the direction of text.
func control(r rune) bool {
	return r < 0x20 || r == 0x7f || r >= 0x80 && r <= 0x9f || r == 0x2028 || r == 0x2029 ||
		r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 || r == 0x200e || r == 0x200f
}

// hasControl: s holds a control character.
func hasControl(s string) bool { return strings.IndexFunc(s, control) >= 0 }

// dropControl removes the control characters from s.
func dropControl(s string) string {
	if !hasControl(s) {
		return s
	}
	return strings.Map(func(r rune) rune {
		if control(r) {
			return -1
		}
		return r
	}, s)
}

// ErrUnsafe: a link with characters that do not belong in it (a line break in a group
// name, a control character in the header): it is not searched.
var ErrUnsafe = errors.New("link: characters that do not belong in a link")

// Parse reads an NZBLNK URI.
func Parse(uri string) (Link, error) {
	var l Link
	u, err := url.Parse(strings.TrimSpace(uri))
	if err != nil {
		return l, fmt.Errorf("link: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "nzblnk") {
		return l, fmt.Errorf("link: not an nzblnk URI (scheme %q)", u.Scheme)
	}
	// a semicolon divides groups in some links; Go's query parser rejects it raw
	q, err := url.ParseQuery(strings.ReplaceAll(u.RawQuery, ";", "%3B"))
	if err != nil {
		return l, fmt.Errorf("link: %w", err)
	}
	l.Header = strings.TrimSpace(q.Get("h"))
	if l.Header == "" {
		return l, ErrNoHeader
	}
	if hasControl(l.Header) {
		return Link{}, fmt.Errorf("%w: a control character in the header %q", ErrUnsafe, l.Header)
	}
	// the specification allows only g= more than once; with differing h= values the link
	// is probably broken: the first one is searched, the user is told
	for _, h := range q["h"][1:] {
		if h = strings.TrimSpace(h); h != "" && h != l.Header {
			l.Warnings = append(l.Warnings, fmt.Sprintf("the link has %d different headers (h=): searching only the first, %q", len(q["h"]), l.Header))
			break
		}
	}
	l.Title = strings.TrimSpace(dropControl(html.UnescapeString(q.Get("t"))))
	if l.Title == "" {
		l.Title = l.Header
	}
	l.Password = strings.TrimSpace(dropControl(q.Get("p")))
	var bad []string
	if l.Groups, bad = groups(q["g"]); len(bad) > 0 {
		return Link{}, fmt.Errorf("%w: %q is no group name", ErrUnsafe, bad[0])
	}
	if d := strings.TrimSpace(q.Get("d")); d != "" {
		if l.Date, l.Exact, err = ParseDate(d); err != nil {
			l.Warnings = append(l.Warnings, fmt.Sprintf("unreadable date %q: searching without a date", d))
		}
	}
	return l, nil
}

// Groups splits group values (one per g=, or several divided by comma, semicolon or space),
// expands the a.b. short form and drops duplicates, and names that no group can have.
func Groups(values []string) []string {
	out, _ := groups(values)
	return out
}

// groups is Groups that also returns the names dropped as no group's.
func groups(values []string) (out, bad []string) {
	seen := map[string]bool{}
	for _, v := range values {
		for _, g := range reDivider.Split(strings.TrimSpace(v), -1) {
			g = strings.ToLower(strings.TrimSpace(g))
			// the short form expanded; also when a link maker wrote a prefix twice
			// ("a.b.alt.binaries.x", "a.b.a.b.x"): no such group exists
			for {
				if strings.HasPrefix(g, "a.b.") {
					g = "alt.binaries." + g[4:]
				}
				if r := strings.TrimPrefix(g, "alt.binaries."); strings.HasPrefix(r, "a.b.") || strings.HasPrefix(r, "alt.binaries.") {
					g = r
					continue
				}
				break
			}
			if g == "" || seen[g] {
				continue
			}
			if !reGroup.MatchString(g) {
				bad = append(bad, g)
				continue
			}
			seen[g] = true
			out = append(out, g)
		}
	}
	return out, bad
}

// ParseDate reads DD.MM.YYYY (midnight local time) or a Unix timestamp (exact).
func ParseDate(s string) (t time.Time, exact bool, err error) {
	if m := reDay.FindStringSubmatch(s); m != nil {
		d, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		y, _ := strconv.Atoi(m[3])
		t = time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.Local)
		if t.Day() != d || int(t.Month()) != mo { // 31.02. and the like
			return time.Time{}, false, fmt.Errorf("link: no such day %q", s)
		}
		return t, false, nil
	}
	if reTimestamp.MatchString(s) {
		n, _ := strconv.ParseInt(s, 10, 64)
		return time.Unix(n, 0), true, nil
	}
	return time.Time{}, false, fmt.Errorf("link: unreadable date %q", s)
}

// PrivateTitle: the title says more than the header (it is not part of it), so a log
// must not contain it. A title within the header (or the header itself) adds nothing.
func (l Link) PrivateTitle() bool {
	return l.Title != "" && !strings.Contains(l.Header, l.Title)
}

// logTitle is the title as a log may show it.
func (l Link) logTitle() string {
	if l.PrivateTitle() {
		return "***"
	}
	return l.Title
}

// LogValue keeps the password and a title of its own out of logs.
func (l Link) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("header", l.Header), slog.String("title", l.logTitle()),
		slog.Bool("password", l.Password != ""), slog.Any("groups", l.Groups),
		slog.Time("date", l.Date), slog.Bool("exact", l.Exact))
}

// String is LogValue for fmt: without the password and a title of its own.
func (l Link) String() string {
	return fmt.Sprintf("header %q, title %q, password %v, groups %v, date %s (exact %v)",
		l.Header, l.logTitle(), l.Password != "", l.Groups, l.Date.Format(time.DateTime), l.Exact)
}
