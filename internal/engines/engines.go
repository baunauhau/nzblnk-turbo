package engines

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Tensai75/nzbparser"

	"github.com/baunauhau/nzblnk-turbo/internal/search"
)

// Engine finds the NZB for a header.
type Engine interface {
	Name() string
	Search(ctx context.Context, q Query) (*nzbparser.Nzb, error)
}

// Query is what a link asks for.
type Query struct {
	Header string
	Groups []string
	// Date of the post: a whole day (Exact false) or an exact time; zero = unknown
	Date  time.Time
	Exact bool
	// Widen multiplies the time window of engines that search one (0 or 1 = as configured)
	Widen int
	// PostFrom, PostTo: an earlier source found part of the post, its files dated in this
	// span (zero = none): a direct search reads only around it (PostMargin), unless widened
	PostFrom, PostTo time.Time
	// Seen: PostFrom, PostTo come from the local index (where the header was seen), not
	// from files found: if the post is not there (a re-post under the same name), the
	// direct search reads the link's own window as well
	Seen bool
	// Progress, if set, gets short status messages
	Progress func(string)
	// Warn, if set, gets warnings for the user (shown apart from the progress)
	Warn func(string)
	// Note, if set, gets what a cache saved (shown highlighted; else as progress)
	Note func(string)
	// DateFound: Date came from the local index or from files found, not from the link
	DateFound bool
	// Detail, if set, gets details for the debug log
	Detail func(string)
	// Watch, if set, sees a direct search as it runs (for a live display)
	Watch Watcher
	// Span, if set, is told by a direct search where it found the post in each group: the
	// articles from its first to its last hit (others between included), and the group's
	// articles per second there (0 = unknown)
	Span func(group string, articles int, rate float64)
}

// Watcher sees a direct search: the date lookups and scans, and the connections in use.
type Watcher interface {
	search.Watcher
	Connections(used func() (inUse, limit int))
}

// Windowed is an engine that searches a time window around the date of the post: it wants
// a date and can search a wider window (Query.Widen).
type Windowed interface {
	Engine
	TimeWindow() bool
}

// NotKept is ErrNotFound when the time window reached back to the oldest articles the
// server keeps in a group: an older post is not there, and a whole group read (Whole) is
// read again by no wider window.
type NotKept struct {
	Groups []string
	Oldest []time.Time // per group: about the date of its oldest articles (zero: unknown)
	Whole  bool        // every group was read whole
}

func (e *NotKept) Error() string { return ErrNotFound.Error() + ": " + e.Text() }
func (e *NotKept) Unwrap() error { return ErrNotFound }

// Text: "a.b.x is kept only from 01.07.2009 on" for each group.
func (e *NotKept) Text() string {
	var parts []string
	for i, g := range e.Groups {
		if d := e.Oldest[i]; !d.IsZero() {
			parts = append(parts, fmt.Sprintf("%s only from about %s on", g, d.Format("02.01.2006")))
		} else {
			parts = append(parts, g+" only from the start of the window on")
		}
	}
	return "the server keeps " + strings.Join(parts, ", ")
}

// ErrNotFound: the engine has no NZB for the header.
var ErrNotFound = errors.New("not found")

// PostMargin: how far a direct search reads before and after the files an earlier source
// found (PostFrom, PostTo). Files missing there were mostly posted in the same hours.
const PostMargin = 6 * time.Hour

// SeenBefore: before the minute the local index saw the header at (no slack). That minute
// is the post's earliest article of its day, so the post lies after it (PostMargin, as
// for files found); before it only posters' clocks and a file under another name.
const SeenBefore = time.Hour

// seenExact: the post's time is a minute from the local index (no slack)
// note: what a cache saved, highlighted if the UI can
func (q Query) note(m string) {
	switch {
	case q.Note != nil:
		q.Note(m)
	case q.Progress != nil:
		q.Progress(m)
	}
}

// seenExact: the local index knows the minute, or nearly (a search's estimate, at most an
// hour off either way): the window is SeenBefore before it, centred on it
func (q Query) seenExact() bool {
	return q.Seen && !q.PostFrom.IsZero() && q.PostTo.Sub(q.PostFrom) <= 2*time.Hour
}

// DayStart, DayAlso and DayAfter: a link with a day only (no time) is searched outward from
// DayStart and DayAlso on that day at once, at the same pace in time, and only DayAfter
// hours after its end (times the widening, at most fwd). Of 59 such links (2026-12) none was
// posted after the day (the forum post follows the upload), most in the afternoon and
// evening, 11 between 6 and 8:20 in the morning: small posts there took up to 200 s from
// 16:00 alone. Live on 20 benchmark links (2026-12-27): 16:00 alone 585 s in all, noon and
// 6:00 563 s (its probes split between the two: up to ten times later to the first hit in
// the evening), 16:00 and 6:00 416 s. Simulated, a slower pace from 6:00 (weights 0.7 to
// 0.25) and a third start at 21:00 the day before were all slower than the same pace.
const (
	DayStart = 16 * time.Hour
	DayAlso  = 6 * time.Hour
	DayAfter = 4 * time.Hour
)

// Window is the time span the direct search covers for a query: hours before and fwd hours
// after the date (a whole day: hours before it, DayAfter after it), center the most likely
// time. Without a date: the last noDate hours before now.
func Window(q Query, hours, fwd, noDate int, now time.Time) (from, to, center time.Time) {
	h := func(n int) time.Duration { return time.Duration(n) * time.Hour }
	if !q.PostFrom.IsZero() && q.Widen <= 1 {
		if q.seenExact() {
			return q.PostFrom.Add(-SeenBefore), q.PostTo.Add(PostMargin), q.PostFrom.Add(q.PostTo.Sub(q.PostFrom) / 2)
		}
		return q.PostFrom.Add(-PostMargin), q.PostTo.Add(PostMargin), q.PostFrom
	}
	if q.Date.IsZero() {
		return now.Add(-h(noDate)), now, now
	}
	from, to, center = q.Date.Add(-h(hours)), q.Date.Add(h(fwd)), q.Date
	if !q.Exact {
		after := min(h(fwd), DayAfter*time.Duration(max(q.Widen, 1)))
		to, center = q.Date.Add(24*time.Hour+after), q.Date.Add(DayStart)
	}
	return from, to, center
}
