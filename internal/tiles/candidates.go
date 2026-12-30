package tiles

import (
	"net/url"
	"sort"
	"strings"
	"time"
)

// postSpan: sightings of a header closer than this are one post (its files and groups).
const postSpan = 72 * time.Hour

// Candidate is one post a header points to: when it was first seen and in which groups.
// Several candidates are several posts under the same header (re-posts): which one is
// meant, only the user can tell.
type Candidate struct {
	Time       time.Time
	Groups     []string
	SlackHours float64
	// Weak: only names kept with 32 bits (imported from the local header index); another
	// name may have the same 32 bits
	Weak bool
}

// Candidates groups hits into posts, newest first. A post known to the minute (read by a
// crawl) is dated by that, before a search's estimate (slack up to an hour), and both
// before wider estimates of the same post.
func Candidates(hits []Hit) []Candidate {
	sorted := append([]Hit(nil), hits...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Time.Before(sorted[j].Time) })
	var posts [][]Hit
	for i, h := range sorted {
		if i == 0 || h.Time.Sub(sorted[i-1].Time) > postSpan {
			posts = append(posts, nil)
		}
		posts[len(posts)-1] = append(posts[len(posts)-1], h)
	}
	var out []Candidate
	for _, hs := range posts {
		c := Candidate{Time: hs[0].Time, Weak: true}
		exact := false
		for _, h := range hs {
			if !containsString(c.Groups, h.Group) {
				c.Groups = append(c.Groups, h.Group)
			}
			c.Weak = c.Weak && h.HashBits < MaxHashBits
			// the most exact one (a minute read beats a search's estimate), of those the earliest
			if h.SlackHours <= 1 && (!exact || h.SlackHours < c.SlackHours) {
				c.Time, c.SlackHours, exact = h.Time, h.SlackHours, true
			}
		}
		if !exact {
			for _, h := range hs {
				c.SlackHours = max(c.SlackHours, h.SlackHours)
			}
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	return out
}

func containsString(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// Link is a short nzblnk link for the candidate: the header as title (to be renamed), its
// groups and the day; no password (the index does not know one).
func (c Candidate) Link(header string) string {
	q := []string{"t=" + url.QueryEscape(header), "h=" + url.QueryEscape(header)}
	for _, g := range c.Groups {
		q = append(q, "g="+url.QueryEscape(g))
	}
	q = append(q, "d="+c.Time.UTC().Format("02.01.2006"))
	return "nzblnk:?" + strings.Join(q, "&")
}
