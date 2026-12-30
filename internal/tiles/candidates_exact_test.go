package tiles

import (
	"testing"
	"time"
)

// TestCandidatesPreferReadMinute: a search's estimate of a post (slack under an hour,
// earlier) and the minute a crawl read: the post is dated by the crawl's minute.
func TestCandidatesPreferReadMinute(t *testing.T) {
	read := time.Date(2026, 12, 19, 21, 6, 0, 0, time.UTC)
	hits := []Hit{
		{Group: "a.b.test", Time: read.Add(-2 * time.Minute), SlackHours: 0.73, HashBits: MaxHashBits},
		{Group: "a.b.test", Time: read, HashBits: MaxHashBits},
	}
	c := Candidates(hits)
	if len(c) != 1 || !c[0].Time.Equal(read) || c[0].SlackHours != 0 {
		t.Fatalf("%+v", c)
	}
}
