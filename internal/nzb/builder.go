package nzb

import (
	"crypto/md5"
	"encoding/hex"
	"html"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/Tensai75/nzbparser"

	"github.com/baunauhau/nzblnk-turbo/internal/match"
)

// Builder collects the overview lines of a post into NZB files: one per post (header,
// poster and file count), files by name and number. It is safe for concurrent use.
// Ported from nzb-monkey-go (messageScanner.go lineScanner), so the NZBs are the same.
type Builder struct {
	group   string
	matcher *match.Matcher
	mu      sync.Mutex
	subject match.SubjectCache // a post's lines differ in their segment number only
	posts   map[string]map[string]nzbparser.NzbFile
	order   []string // post keys in the order first seen
}

// NewBuilder collects lines of group whose subject contains header.
func NewBuilder(group, header string) *Builder {
	return &Builder{group: group, matcher: match.NewMatcher(header), posts: map[string]map[string]nzbparser.NzbFile{}}
}

func md5hex(s string) string {
	h := md5.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

// Add parses an overview line and keeps it if its subject matches. It reports whether
// the line was kept.
func (b *Builder) Add(line string) bool {
	o, err := ParseOverview(line)
	if err != nil {
		return false
	}
	subject := html.UnescapeString(strings.ToValidUTF8(o.Subject, ""))
	if !b.matcher.Match([]byte(subject)) {
		return false
	}
	s := b.subject.Parse(subject)
	date := o.Date.Unix()
	if date < 0 {
		date = 0
	}
	poster := strings.ToValidUTF8(o.From, "")
	group := html.EscapeString(b.group)
	postKey := md5hex(s.Header + poster + strconv.Itoa(s.TotalFiles))
	fileKey := md5hex(postKey + s.Filename + strconv.Itoa(s.File) + strconv.Itoa(s.TotalSegments))

	b.mu.Lock()
	defer b.mu.Unlock()
	files := b.posts[postKey]
	if files == nil {
		files = map[string]nzbparser.NzbFile{}
		b.posts[postKey] = files
		b.order = append(b.order, postKey)
	}
	file, ok := files[fileKey]
	if !ok {
		file = nzbparser.NzbFile{
			Groups: []string{group}, Subject: s.Subject, Poster: poster,
			Number: s.File, Filename: s.Filename, Basefilename: s.Basefilename,
		}
	}
	if file.Groups[len(file.Groups)-1] != group {
		file.Groups = append(file.Groups, group)
	}
	if s.Segment == 1 {
		file.Subject = s.Subject
	}
	if int(date) > file.Date {
		file.Date = int(date)
	}
	file.Segments = append(file.Segments, nzbparser.NzbSegment{
		Number: s.Segment,
		Id:     html.EscapeString(strings.Trim(o.MessageID, "<>")),
		Bytes:  o.Bytes,
	})
	files[fileKey] = file
	return true
}

// NZBs returns one NZB per post found, files and segments sorted and duplicates removed.
func (b *Builder) NZBs() []*nzbparser.Nzb {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []*nzbparser.Nzb
	for _, key := range b.order {
		n := &nzbparser.Nzb{}
		for _, f := range b.posts[key] {
			n.Files = append(n.Files, f)
		}
		Finish(n)
		out = append(out, n)
	}
	return out
}

// Finish removes duplicate segments, counts files and segments, and sorts them.
func Finish(n *nzbparser.Nzb) {
	nzbparser.MakeUnique(n)
	nzbparser.ScanNzbFile(n)
	// subjects without a file counter: the post has the files it has (the library takes
	// digits around "of" inside a name, "abc12of34.rar", for a counter)
	none := n.Files.Len() > 0
	for _, f := range n.Files {
		none = none && match.ParseSubject(f.Subject).NoFileCount
	}
	if none {
		n.TotalFiles = n.Files.Len()
	}
	sort.Sort(n.Files)
	for i := range n.Files {
		sort.Sort(n.Files[i].Segments)
	}
}

// Complete reports whether an NZB has all files and segments its subjects announce.
func Complete(n *nzbparser.Nzb) bool {
	return n.Files.Len() >= n.TotalFiles && n.Segments >= n.TotalSegments
}
