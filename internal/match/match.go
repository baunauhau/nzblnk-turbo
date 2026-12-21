package match

import (
	"bytes"
	"strconv"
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
	posts map[string]*postFiles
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

// Add records one hit.
func (c *Completeness) Add(subject string) {
	s := ParseSubject(subject)
	if s.TotalFiles == 0 || s.TotalSegments == 0 {
		return
	}
	key := s.Header + "\x00" + strconv.Itoa(s.TotalFiles)
	p := c.posts[key]
	if p == nil {
		p = &postFiles{totalFiles: s.TotalFiles, files: map[string]*fileSegs{}}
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

// Progress returns the complete files and the total files of the most complete post.
func (c *Completeness) Progress() (files, total int) {
	for _, p := range c.posts {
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
		if len(p.files) < p.totalFiles {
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
