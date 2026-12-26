package nzb

import (
	"fmt"
	"strings"

	"github.com/Tensai75/nzbparser"
)

// MergeInfo says what Merge took from the other NZB.
type MergeInfo struct {
	AddedFiles     int // files only the other NZB had
	FilledSegments int // segments of a shared file only the other NZB had
	ReplacedFiles  int // files of another upload, taken whole because more complete
	// Refused: why nothing was taken ("" = compatible)
	Refused string
}

// Changed reports whether Merge took anything.
func (m MergeInfo) Changed() bool {
	return m.AddedFiles+m.FilledSegments+m.ReplacedFiles > 0
}

// fileKey: a file of a post by its name (the subject without a name: the subject).
func fileKey(f nzbparser.NzbFile) string {
	if f.Filename != "" {
		return strings.ToLower(f.Filename)
	}
	return f.Subject
}

// Merge puts together two NZBs of one post: files only other has are added, gaps in a
// shared file are filled from other when both are the same upload (at least one message-id
// in common: the same articles), and a file of another upload of the same file (no common
// message-id, same number of parts) is taken whole if it has more parts. Segments of two
// uploads are never mixed: they need not cover the same bytes. Nothing is taken when the
// NZBs are not of one post: another number of files announced, a shared file with another
// number of parts, another file under the same file number, or no file in common. base
// wins every conflict; neither NZB is changed.
func Merge(base, other *nzbparser.Nzb) (*nzbparser.Nzb, MergeInfo) {
	var info MergeInfo
	out := copyNZB(base)
	byKey := map[string]int{}
	byNumber := map[int]string{}
	for i, f := range out.Files {
		byKey[fileKey(f)] = i
		if f.Number > 0 {
			byNumber[f.Number] = fileKey(f)
		}
	}
	// one post? check before taking anything
	shared := 0
	for _, f := range other.Files {
		k := fileKey(f)
		if i, ok := byKey[k]; ok {
			shared++
			if a, b := out.Files[i].TotalSegments, f.TotalSegments; a > 0 && b > 0 && a != b {
				info.Refused = fmt.Sprintf("another upload: %q has %d parts here, %d there", f.Filename, a, b)
				return copyNZB(base), info
			}
			continue
		}
		if n, ok := byNumber[f.Number]; ok && f.Number > 0 && n != k {
			info.Refused = fmt.Sprintf("another upload: file %d is %q here, %q there", f.Number, n, k)
			return copyNZB(base), info
		}
	}
	if base.TotalFiles > 1 && other.TotalFiles > 1 && base.TotalFiles != other.TotalFiles {
		info.Refused = fmt.Sprintf("another post: %d files here, %d there", base.TotalFiles, other.TotalFiles)
		return copyNZB(base), info
	}
	if shared == 0 && (base.TotalFiles <= 1 || base.TotalFiles != other.TotalFiles) {
		info.Refused = fmt.Sprintf("no file in common and %d files announced here, %d there", base.TotalFiles, other.TotalFiles)
		return copyNZB(base), info
	}
	for _, f := range other.Files {
		i, ok := byKey[fileKey(f)]
		if !ok {
			out.Files = append(out.Files, copyFile(f))
			byKey[fileKey(f)] = len(out.Files) - 1
			info.AddedFiles++
			continue
		}
		have := &out.Files[i]
		ids := map[string]bool{}
		numbers := map[int]bool{}
		for _, s := range have.Segments {
			ids[s.Id] = true
			numbers[s.Number] = true
		}
		same := false
		for _, s := range f.Segments {
			if ids[s.Id] {
				same = true
				break
			}
		}
		if !same {
			if len(f.Segments) > len(have.Segments) {
				*have = copyFile(f)
				info.ReplacedFiles++
			}
			continue
		}
		for _, s := range f.Segments {
			if !numbers[s.Number] && !ids[s.Id] {
				have.Segments = append(have.Segments, s)
				numbers[s.Number], ids[s.Id] = true, true
				info.FilledSegments++
			}
		}
		for _, g := range f.Groups {
			if !contains(have.Groups, g) {
				have.Groups = append(have.Groups, g)
			}
		}
	}
	Finish(out)
	return out, info
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func copyFile(f nzbparser.NzbFile) nzbparser.NzbFile {
	f.Groups = append([]string(nil), f.Groups...)
	f.Segments = append(nzbparser.NzbSegments(nil), f.Segments...)
	return f
}

func copyNZB(n *nzbparser.Nzb) *nzbparser.Nzb {
	c := *n
	c.Files = make(nzbparser.NzbFiles, len(n.Files))
	for i, f := range n.Files {
		c.Files[i] = copyFile(f)
	}
	if n.Meta != nil {
		c.Meta = make(map[string]string, len(n.Meta))
		for k, v := range n.Meta {
			c.Meta[k] = v
		}
	}
	return &c
}
