package engines

import (
	"context"
	"errors"
	"time"

	"github.com/Tensai75/nzbparser"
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
	// Progress, if set, gets short status messages
	Progress func(string)
	// Detail, if set, gets details for the debug log
	Detail func(string)
}

// Windowed is an engine that searches a time window around the date of the post: it wants
// a date and can search a wider window (Query.Widen).
type Windowed interface {
	Engine
	TimeWindow() bool
}

// ErrNotFound: the engine has no NZB for the header.
var ErrNotFound = errors.New("not found")

// Window is the time span the direct search covers for a query: hours before and fwd hours
// after the date (a whole day adds 24 h at the end), center the most likely time. Without a
// date: the last noDate hours before now.
func Window(q Query, hours, fwd, noDate int, now time.Time) (from, to, center time.Time) {
	h := func(n int) time.Duration { return time.Duration(n) * time.Hour }
	if q.Date.IsZero() {
		return now.Add(-h(noDate)), now, now
	}
	from, to, center = q.Date.Add(-h(hours)), q.Date.Add(h(fwd)), q.Date
	if !q.Exact {
		to, center = to.Add(24*time.Hour), q.Date.Add(12*time.Hour)
	}
	return from, to, center
}
