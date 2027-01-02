package nzb

import (
	"strings"

	"github.com/Tensai75/nzbparser"
)

// Repairable reports whether a post is all but complete: every file there, fewer than
// limit percent of the segments missing (limit <= 0: never), and the post's PAR2 volumes
// at least twice as many segments as are missing, and one more. A PAR2 block can be larger
// than a segment, and the gaps of a volume count as well, so the margin. The small index
// file (one segment) holds no recovery data and does not count. missing and recovery: the
// segments missing and those of the PAR2 volumes.
func Repairable(n *nzbparser.Nzb, limit float64) (ok bool, missing, recovery int) {
	if n == nil || limit <= 0 || n.TotalSegments <= 0 || n.TotalFiles <= 0 || n.Files.Len() < n.TotalFiles {
		return false, 0, 0
	}
	missing = n.TotalSegments - n.Segments
	if missing <= 0 || float64(missing)/float64(n.TotalSegments)*100 >= limit {
		return false, missing, 0
	}
	for _, f := range n.Files {
		name := f.Filename
		if name == "" {
			name = f.Subject
		}
		if strings.Contains(strings.ToLower(name), ".par2") && len(f.Segments) > 1 {
			recovery += len(f.Segments)
		}
	}
	return recovery >= 2*missing+1, missing, recovery
}
