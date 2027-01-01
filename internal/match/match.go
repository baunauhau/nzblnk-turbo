package match

import (
	"bytes"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Normalize makes header and subject comparable: ASCII lower case, non-ASCII bytes
// dropped, runs of whitespace collapsed to one space, trimmed. Posting tools often drop
// umlauts and typographic characters: "Hörbuch-Sammlung – 2023" is posted as
// "Hrbuch-Sammlung  2023"; both become "hrbuch-sammlung 2023". dst is reused.
func Normalize(src, dst []byte) []byte {
	dst = dst[:0]
	space := false
	for _, c := range src {
		if c >= 0x80 {
			continue
		}
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			space = true
			continue
		}
		if space && len(dst) > 0 {
			dst = append(dst, ' ')
		}
		space = false
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		dst = append(dst, c)
	}
	return dst
}

// Matcher tells whether a subject contains the header (after normalisation). It is safe
// for concurrent use.
type Matcher struct {
	needle []byte
	bufs   sync.Pool
}

// NewMatcher prepares a matcher for header.
func NewMatcher(header string) *Matcher {
	m := &Matcher{needle: Normalize([]byte(header), nil)}
	m.bufs.New = func() any { b := make([]byte, 0, 256); return &b }
	return m
}

// Match reports whether subject contains the header.
func (m *Matcher) Match(subject []byte) bool {
	if len(m.needle) == 0 {
		return false
	}
	bp := m.bufs.Get().(*[]byte)
	*bp = Normalize(subject, *bp)
	ok := bytes.Contains(*bp, m.needle)
	m.bufs.Put(bp)
	return ok
}

// Completeness tracks whether hits already form a complete post, judged by the counters
// in their subjects ([file/files] and (segment/segments)). Not safe for concurrent use.
type Completeness struct {
	posts  map[string]*postFiles
	parsed subjectCache
}

type postFiles struct {
	totalFiles int
	files      map[string]*fileSegs
}

type fileSegs struct {
	total int
	segs  map[int]struct{}
}

// NewCompleteness returns an empty tracker.
func NewCompleteness() *Completeness { return &Completeness{posts: map[string]*postFiles{}} }

// Add records one hit. A post without the file counter ([n/N]) is kept as well, with
// totalFiles 0: Complete cannot judge it, Uncounted can.
func (c *Completeness) Add(subject string) {
	s := c.parsed.parse(subject)
	if s.TotalSegments == 0 {
		return
	}
	total := s.TotalFiles
	if s.NoFileCount {
		total = 0
	}
	key := s.Header + "\x00" + strconv.Itoa(total)
	p := c.posts[key]
	if p == nil {
		p = &postFiles{totalFiles: total, files: map[string]*fileSegs{}}
		c.posts[key] = p
	}
	fk := s.Filename + "\x00" + strconv.Itoa(s.File)
	f := p.files[fk]
	if f == nil {
		f = &fileSegs{total: s.TotalSegments, segs: map[int]struct{}{}}
		p.files[fk] = f
	}
	f.segs[s.Segment] = struct{}{}
}

// counted: whether a post with a file counter was seen (those come first in Progress and
// Files; a post without one is shown only if there is no other)
func (c *Completeness) counted() bool {
	for _, p := range c.posts {
		if p.totalFiles > 0 {
			return true
		}
	}
	return false
}

// Uncounted reports the files of a post without a file counter, and whether all of
// them are complete (false when there is none).
func (c *Completeness) Uncounted() (files int, complete bool) {
	for _, p := range c.posts {
		if p.totalFiles > 0 || len(p.files) == 0 {
			continue
		}
		ok := true
		for _, f := range p.files {
			ok = ok && len(f.segs) >= f.total
		}
		if ok && len(p.files) > files {
			files, complete = len(p.files), true
		}
	}
	return files, complete
}

// Listed reports whether a post without a file counter has all the files named (by a
// PAR2 index file: names compared without case) complete (all), and whether any of them
// was seen at all (known: else the names do not match the subjects, such as obfuscated
// ones, and the list says nothing).
func (c *Completeness) Listed(names []string) (known, all bool) {
	if len(names) == 0 {
		return false, false
	}
	for _, p := range c.posts {
		if p.totalFiles > 0 {
			continue
		}
		done := map[string]bool{}
		for k, f := range p.files {
			name, _, _ := strings.Cut(k, "\x00")
			done[strings.ToLower(name)] = done[strings.ToLower(name)] || len(f.segs) >= f.total
		}
		ok := true
		for _, n := range names {
			d, seen := done[strings.ToLower(n)]
			known = known || seen
			ok = ok && d
		}
		if ok {
			return true, true
		}
	}
	return known, false
}

// ListedByCount reports whether a post without a file counter has exactly n files that
// are not PAR2 files, all of them complete: the count a PAR2 index file gives, for a post
// whose subjects name its files otherwise (obfuscated).
func (c *Completeness) ListedByCount(n int) bool {
	if n <= 0 {
		return false
	}
	for _, p := range c.posts {
		if p.totalFiles > 0 {
			continue
		}
		data, ok := 0, true
		for k, f := range p.files {
			name, _, _ := strings.Cut(k, "\x00")
			if strings.HasSuffix(strings.ToLower(name), ".par2") {
				continue
			}
			data++
			ok = ok && len(f.segs) >= f.total
		}
		if ok && data == n {
			return true
		}
	}
	return false
}

// ListedSeen counts the files named (by a PAR2 index file) that a post without a file
// counter has, and how many of those are complete (the post with the most).
func (c *Completeness) ListedSeen(names []string) (seen, complete int) {
	for _, p := range c.posts {
		if p.totalFiles > 0 {
			continue
		}
		done := map[string]bool{}
		for k, f := range p.files {
			name, _, _ := strings.Cut(k, "\x00")
			done[strings.ToLower(name)] = done[strings.ToLower(name)] || len(f.segs) >= f.total
		}
		s, d := 0, 0
		for _, n := range names {
			if ok, have := done[strings.ToLower(n)]; have {
				s++
				if ok {
					d++
				}
			}
		}
		if s > seen {
			seen, complete = s, d
		}
	}
	return seen, complete
}

// Progress returns the complete files and the total files of the most complete post (for
// a post without a file counter: the files seen).
func (c *Completeness) Progress() (files, total int) {
	counted := c.counted()
	for _, p := range c.posts {
		if counted && p.totalFiles == 0 {
			continue
		}
		if p.totalFiles == 0 {
			n := 0
			for _, f := range p.files {
				if len(f.segs) >= f.total {
					n++
				}
			}
			if total == 0 && n >= files {
				files, total = n, len(p.files)
			}
			continue
		}
		n := 0
		for _, f := range p.files {
			if len(f.segs) >= f.total {
				n++
			}
		}
		if total == 0 || n*total > files*p.totalFiles || (n*total == files*p.totalFiles && p.totalFiles > total) {
			files, total = n, p.totalFiles
		}
	}
	return files, total
}

// Complete reports whether one post has all its files with all their segments.
func (c *Completeness) Complete() bool {
	for _, p := range c.posts {
		if p.totalFiles == 0 || len(p.files) < p.totalFiles {
			continue
		}
		ok := true
		for _, f := range p.files {
			if len(f.segs) < f.total {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// FileProgress is one file of a post: its number in the post ([n/N], 0 = none) and the
// segments found of it.
type FileProgress struct {
	Number, Segments, Total int
}

// Files returns the files seen of the post Progress reports, by number, and how many
// files the post has.
func (c *Completeness) Files() ([]FileProgress, int) {
	var best *postFiles
	bestN := 0
	counted := c.counted()
	for _, p := range c.posts {
		if counted && p.totalFiles == 0 {
			continue
		}
		if p.totalFiles == 0 { // (none has a counter) the one with the most files
			if best == nil || len(p.files) > len(best.files) {
				best = p
			}
			continue
		}
		n := 0
		for _, f := range p.files {
			if len(f.segs) >= f.total {
				n++
			}
		}
		if best == nil || n*best.totalFiles > bestN*p.totalFiles || (n*best.totalFiles == bestN*p.totalFiles && p.totalFiles > best.totalFiles) {
			best, bestN = p, n
		}
	}
	if best == nil {
		return nil, 0
	}
	out := make([]FileProgress, 0, len(best.files))
	if best.totalFiles == 0 { // no numbers: by name
		keys := make([]string, 0, len(best.files))
		for k := range best.files {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for i, k := range keys {
			f := best.files[k]
			out = append(out, FileProgress{Number: i + 1, Segments: len(f.segs), Total: f.total})
		}
		return out, len(out)
	}
	for k, f := range best.files {
		num, _ := strconv.Atoi(k[strings.LastIndexByte(k, 0)+1:])
		out = append(out, FileProgress{Number: num, Segments: len(f.segs), Total: f.total})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out, best.totalFiles
}
