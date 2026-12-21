package targets

import (
	"context"
	"strings"
	"unicode"
)

// Target receives the finished NZB.
type Target interface {
	Name() string
	// Send delivers the NZB and returns where it went (a path, a queue id).
	Send(ctx context.Context, nzb []byte, m Meta) (string, error)
}

// Meta describes the NZB.
type Meta struct {
	Title    string
	Password string
	Category string
}

var reserved = map[string]bool{"con": true, "prn": true, "aux": true, "nul": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true, "com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true, "lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true}

// FileName makes s safe as a file name on Windows, macOS and Linux (at most max bytes).
func FileName(s string, max int) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			b.WriteRune(' ')
		case r < 32 || r == 127 || strings.ContainsRune(`<>:"/\|?*`, r):
			b.WriteRune('_')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), " .")
	for len(out) > max { // cut at a rune boundary
		r := []rune(out)
		out = strings.TrimRight(string(r[:len(r)-1]), " .")
	}
	if out == "" {
		return "_"
	}
	if base, _, _ := strings.Cut(out, "."); reserved[strings.ToLower(base)] {
		out = "_" + out
	}
	return out
}
