package tiles

import (
	"html"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Tensai75/nzbparser"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/search"
)

// SearchSource marks shards the direct search wrote: the names of the ranges it read.
const SearchSource = "search"

// subjectHashes are the names of a subject as the index keeps them.
func subjectHashes(subject string) []uint64 {
	if h, ok := index.PlainHashes(subject); ok { // (valid UTF-8, nothing to unescape)
		return h
	}
	if !utf8.ValidString(subject) { // (a faster test than ToValidUTF8's)
		subject = strings.ToValidUTF8(subject, "")
	}
	return index.SubjectHashes(html.UnescapeString(subject))
}

// nameCache keeps the names of the files a reader saw last: the parts of one file differ
// only after the quoted name (index.QuotedPrefix) or in the counter at the end
// (index.CutLastCounter), and they come mostly one after another. Fully obfuscated
// subjects (each a file of its own) are hashed in one pass and not kept. The slices it returns are shared: not to be changed.
type nameCache struct {
	m map[string][]uint64
}

const nameCacheSize = 2048 // files; then it starts again

func (c *nameCache) hashes(subject string) []uint64 {
	if h, ok := index.PlainHashes(subject); ok {
		return h // (no need to keep it: a plain subject is a file's only part)
	}
	// with a quoted name the part up to it is the key (the size some posters put after the
	// counter differs from the counter's end), unless an entity there may move the quotes
	key, ok := index.QuotedPrefix(subject)
	if ok && strings.IndexByte(key, '&') >= 0 {
		ok = false
	}
	if !ok {
		key, ok = index.CutLastCounter(subject)
	}
	if !ok {
		return subjectHashes(subject)
	}
	if h, ok := c.m[key]; ok {
		return h
	}
	h := subjectHashes(subject)
	if c.m == nil || len(c.m) >= nameCacheSize {
		c.m = make(map[string][]uint64, nameCacheSize)
	}
	c.m[strings.Clone(key)] = h // (the subject may point into a reused buffer)
	return h
}

// SearchIndex keeps the names the direct search reads as tiles, in place of the old
// header index (search.HeaderIndex). A scan reads subjects without dates: its names are
// dated by the server's date points (the hours between them are the shard's slack). Its
// shards mark no days: what a scan read is a window, not whole days.
type SearchIndex struct {
	Store *Store
	Dates search.DateCache // the server's date points (nil: nothing is written)
}

// Lookup returns no articles: the tiles know times, not article numbers; a search looks
// them up by time before it starts (Store.Seen).
func (x *SearchIndex) Lookup(group, header string) []int { return nil }

// Covered returns the spans of from..to on days the index has read whole in the group,
// merged (UTC), or nil if the index knows the header in the group at all: a search need
// not read those spans first.
func (x *SearchIndex) Covered(group, header string, from, to time.Time) [][2]time.Time {
	if hits, err := x.Store.Lookup(header, group); err != nil || len(hits) > 0 {
		return nil
	}
	var out [][2]time.Time
	var masks = map[string]uint64{}
	for d := from.UTC().Truncate(24 * time.Hour); d.Before(to); d = d.AddDate(0, 0, 1) {
		m := d.Format("2006-01")
		mask, ok := masks[m]
		if !ok {
			mask = DaysRead(x.Store, group, m)
			masks[m] = mask
		}
		if mask&(1<<(d.Day()-1)) == 0 {
			continue
		}
		a, b := maxTime(d, from), minTime(d.AddDate(0, 0, 1), to)
		if n := len(out); n > 0 && out[n-1][1].Equal(a) {
			out[n-1][1] = b
			continue
		}
		out = append(out, [2]time.Time{a, b})
	}
	return out
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// Collect records the names of a scan (those seen at least twice, or seen in the first
// part of a file, index.FirstSegment; by their first article) and writes them when the scan is over.
func (x *SearchIndex) Collect(group string) (add func(num int, subject []byte), flush func() error) {
	var mu sync.Mutex
	once := map[uint64]int{} // names seen once so far: their article
	kept := map[uint64]int{} // names seen twice: their first article
	add = func(num int, subject []byte) {
		hs := subjectHashes(string(subject))
		single := index.FirstSegment(string(subject))
		mu.Lock()
		defer mu.Unlock()
		for _, h := range hs {
			if a, ok := kept[h]; ok {
				kept[h] = min(a, num)
				continue
			}
			if a, ok := once[h]; ok {
				kept[h] = min(a, num)
				delete(once, h)
				continue
			}
			if single {
				kept[h] = num
				continue
			}
			once[h] = num
		}
		if len(once) >= 2_000_000 {
			once = map[uint64]int{} // single names of obfuscated posts: dropped
		}
	}
	flush = func() error {
		mu.Lock()
		defer mu.Unlock()
		if x.Store == nil || x.Dates == nil || len(kept) == 0 {
			return nil
		}
		group := strings.ToLower(group)
		pts := datePoints(x.Dates.Points(group))
		sort.Slice(pts, func(i, j int) bool { return pts[i].Article < pts[j].Article })
		type key struct {
			month string
			exact bool
		}
		shards := map[key]*Shard{}
		for h, a := range kept {
			t, slack, ok := pts.at(a)
			if !ok || slack > maxSlack {
				continue
			}
			t = t.UTC()
			month := MonthOf(t)
			start, _ := MonthStart(month)
			k := key{month, slack <= exactSlack}
			sh := shards[k]
			if sh == nil {
				sh = &Shard{Header: Header{Group: group, Month: month, HashBits: MaxHashBits, Source: SearchSource}}
				shards[k] = sh
			}
			sh.SlackHours = max(sh.SlackHours, slack.Hours())
			sh.Records = append(sh.Records, Record{Hash: h, Minute: uint16(t.Sub(start) / time.Minute)})
		}
		kept = map[uint64]int{}
		var firstErr error
		months := map[string]bool{}
		for _, sh := range shards {
			if _, err := x.Store.Put(*sh); err != nil && firstErr == nil {
				firstErr = err
			}
			months[sh.Month] = true
		}
		for m := range months {
			x.Store.Compact(group, m)
		}
		return firstErr
	}
	return add, flush
}

// Found keeps a post the search found under header (see Store.Found).
func (x *SearchIndex) Found(header string, n *nzbparser.Nzb) {
	if x.Store != nil {
		x.Store.Found(header, n)
	}
}

// Found keeps a post found under header, from any source: its name at the time of its
// first file, in each of its groups (exact, unlike the names of a scan). Files dated over
// more than three days are not one upload: nothing is kept then.
func (s *Store) Found(header string, n *nzbparser.Nzb) {
	if n == nil {
		return
	}
	var first, last int
	groups := map[string]bool{}
	for _, f := range n.Files {
		if f.Date > 0 && (first == 0 || f.Date < first) {
			first = f.Date
		}
		last = max(last, f.Date)
		for _, g := range f.Groups {
			groups[strings.ToLower(g)] = true
		}
	}
	if first == 0 || time.Duration(last-first)*time.Second > postSpan {
		return
	}
	t := time.Unix(int64(first), 0).UTC()
	month := MonthOf(t)
	start, _ := MonthStart(month)
	var recs []Record
	for _, h := range index.NameHashes(header) {
		recs = append(recs, Record{Hash: h, Minute: uint16(t.Sub(start) / time.Minute)})
	}
	for g := range groups {
		if !safeGroup.MatchString(g) {
			continue
		}
		if _, err := s.Put(Shard{Header: Header{Group: g, Month: month, HashBits: MaxHashBits, Source: SearchSource},
			Records: recs}); err == nil {
			s.Compact(g, month)
		}
	}
}

// Seen returns the posts the tiles know under header in the groups (all groups if none),
// newest first.
func (s *Store) Seen(header string, groups []string) []Candidate {
	hits, err := s.Lookup(header, groups...)
	if err != nil {
		return nil
	}
	return Candidates(hits)
}
