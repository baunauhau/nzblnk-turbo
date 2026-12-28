package tiles

import (
	"bytes"
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
)

// TestPageCore: the page of nzblnk-turbo knows nothing of a network; an Extra's part goes
// in before its script.
func TestPageCore(t *testing.T) {
	if m := regexp.MustCompile(`(?i)network|peer[^a-z]|p2p|'fetch'|netdates`).Find(viewHTML); m != nil {
		t.Fatalf("the page names %q", m)
	}
	if bytes.Count(viewHTML, []byte("<!--extras-->")) != 1 || !bytes.Equal(pageWith(viewHTML, nil), viewHTML) {
		t.Fatal("no place for the parts of extras")
	}
	cr := NewCrawler(NewStore(t.TempDir()), nntp.Config{}, "test", 4, nil)
	cr.Extras = []Extra{pageExtra{}}
	p := string(pageWith(viewHTML, cr))
	if i, j := strings.Index(p, "<script>window.XHOOKS={}</script>"), strings.Index(p, "const X = Object.assign("); i < 0 || j < i {
		t.Fatal("the part of the extra is not before the page's script")
	}
}

type pageExtra struct{}

func (pageExtra) Name() string                                       { return "test" }
func (pageExtra) Kinds() []string                                    { return []string{"test"} }
func (pageExtra) Plan(JobSpec) ([]Job, error)                        { return nil, nil }
func (pageExtra) Run(context.Context, Job, Progress) (string, error) { return "", nil }
func (pageExtra) Writes(string) bool                                 { return false }
func (pageExtra) View(*View)                                         {}
func (pageExtra) Page() string                                       { return "<script>window.XHOOKS={}</script>" }
