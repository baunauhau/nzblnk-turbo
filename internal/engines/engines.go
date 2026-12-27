package engines

import (
	"context"
	"errors"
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

// ErrNotFound: the engine has no NZB for the header.
var ErrNotFound = errors.New("not found")

// PostMargin: how far a direct search reads before and after the files an earlier source
// found (PostFrom, PostTo). Files missing there were mostly posted in the same hours.
const PostMargin = 6 * time.Hour

// DayStart, DayAlso and DayAfter: a link with a day only (no time) is searched outward from
// DayStart and DayAlso on that day at once, at the same pace in time, and only DayAfter
// hours after its end (times the widening, at most fwd). Of 59 such links (2026-12) none was
// posted after the day (the forum post follows the upload), 9 the day before, and 11 between
// 6 and 8:20 in the morning: small posts there took up to 200 s from a single start at 16:00.
// Simulated on those links: 383 s in all from 16:00, 315 s from noon, 175 s from noon and
// 6:00 (the slowest but one 22.5 → 13.7 s, the median 1.9 → 2.2 s).
const (
	DayStart = 12 * time.Hour
	DayAlso  = 6 * time.Hour
	DayAfter = 4 * time.Hour
)

// Window is the time span the direct search covers for a query: hours before and fwd hours
// after the date (a whole day: hours before it, DayAfter after it), center the most likely
// time. Without a date: the last noDate hours before now.
func Window(q Query, hours, fwd, noDate int, now time.Time) (from, to, center time.Time) {
	h := func(n int) time.Duration { return time.Duration(n) * time.Hour }
	if !q.PostFrom.IsZero() && q.Widen <= 1 {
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
