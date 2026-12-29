package search

import (
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/match"
)

// Watcher sees a search as it runs, for a live display. Calls come from several
// goroutines, some under locks of the search: they must return quickly.
type Watcher interface {
	// The date lookup of a group: targets are the dates looked for, cached the points
	// the date cache knew before (they count only once checked).
	DatesStart(group string, first, last int, targets []time.Time, cached []DatePoint)
	DateProbe(group string, n int)                    // a probe of article n was sent
	DateAnswer(group string, n int, date time.Time)   // and answered (zero: no date)
	DatesDone(group string, res []Bracket, err error) // the lookup ended
	ScanStart(group string, first, last, center int, skip [2]int)
	ScanSample(group string, first, last, hit int) // a battleship sample was read (hit: 0 = none)
	ScanRead(group string, first, last int)        // a chunk was read completely
	ScanHit(group string, n int)                   // an article of the post
	ScanPost(group string, files []match.FileProgress, total int)
	ScanNote(group, note string) // a later step
	ScanDone(group string, err error)
	// Loading the post: the overview lines of its articles (message-ids, sizes), read while
	// the scan goes on (files complete) and after it. A range asked for, and one read.
	LoadQueued(group string, first, last int)
	LoadRead(group string, first, last int)
}
