package engines

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"math"
	"mime/multipart"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Tensai75/nzbparser"

	"github.com/baunauhau/nzblnk-turbo/internal/match"
)

// easynewsSearch is the search of nzb-monkey-go: up to 1,000 files, newest first.
const easynewsSearch = "/2.0/search/solr-search/?fly=2&YEAAAAAAAAAAAAH=NO&pby=1000&pno=1&sS=0&st=adv&safeO=0&sb=1" +
	"&s1=dtime&s1d=-&s2=nsubject&s2d=%2B&s3=nrfile&s3d=%2B"

// Easynews searches the Easynews web search (an account is needed) and has it build the
// NZB of the files of one post.
type Easynews struct {
	web
	User, Pass string
	// SubjectOnly searches the subjects only (sbj=) instead of the keywords (gps=)
	SubjectOnly bool
	// Oldest: several posts and no date in the link: the oldest, not the newest
	Oldest bool
}

// NewEasynews is the engine with the login of [easynews].
func NewEasynews(user, pass string, subjectOnly, oldest bool) *Easynews {
	return &Easynews{web: web{name: "Easynews", base: "https://members.easynews.com", client: &http.Client{},
		login: "username and password in [easynews]"}, User: user, Pass: pass, SubjectOnly: subjectOnly, Oldest: oldest}
}

// easynewsFile is one file of the search answer (the keys are the column numbers).
type easynewsFile struct {
	Hash    string          `json:"0"`
	Subject string          `json:"6"`
	Groups  string          `json:"9"`
	Name    string          `json:"10"`
	Ext     string          `json:"11"`
	Set     string          `json:"19"`
	Sig     string          `json:"sig"`
	TS      json.RawMessage `json:"ts"`
}

func (f easynewsFile) time() time.Time {
	n, err := strconv.ParseInt(strings.Trim(string(f.TS), `"`), 10, 64)
	if err != nil || n <= 0 {
		return time.Time{}
	}
	return time.Unix(n, 0)
}

func (e *Easynews) header() http.Header {
	h := http.Header{}
	h.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(e.User+":"+e.Pass)))
	return h
}

func (e *Easynews) Search(ctx context.Context, q Query) (*nzbparser.Nzb, error) {
	key := "gps"
	if e.SubjectOnly {
		key = "sbj"
	}
	body, err := e.do(ctx, http.MethodGet, e.base+easynewsSearch+"&"+key+"="+url.QueryEscape(q.Header), nil, e.header())
	if err != nil {
		return nil, fmt.Errorf("Easynews search: %w", err)
	}
	var r struct {
		Data []easynewsFile `json:"data"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("Easynews: unexpected answer: %w", err)
	}
	files := e.pick(r.Data, q)
	if len(files) == 0 {
		return nil, ErrNotFound
	}
	if q.Detail != nil {
		q.Detail(fmt.Sprintf("Easynews: %d files found, %d of them in the post taken", len(r.Data), len(files)))
	}
	form, ctype, err := easynewsForm(files)
	if err != nil {
		return nil, err
	}
	h := e.header()
	h.Set("Content-Type", ctype)
	body, err = e.do(ctx, http.MethodPost, e.base+"/2.0/api/dl-nzb", form, h)
	if err != nil {
		return nil, fmt.Errorf("Easynews download: %w", err)
	}
	n, err := nzbparser.ParseString(string(body))
	if err != nil {
		return nil, fmt.Errorf("Easynews: not an NZB: %w", err)
	}
	if n.Files.Len() == 0 {
		return nil, fmt.Errorf("Easynews: the NZB is empty")
	}
	dateFiles(n, files)
	return n, nil
}

// dateFiles dates the files of Easynews' NZB by the times of the search answer: by subject,
// else the earliest time of the post. The NZB's own dates are not the posting dates: empty,
// or for an older post the time of the download (all 84 files of a post of October 2021
// dated December 2026, while the search answer had the posting time to the second). A part
// of a post found here then tells a later direct search where to read, as one from
// NZBIndex does.
func dateFiles(n *nzbparser.Nzb, files []easynewsFile) {
	bySubject := map[string]int{}
	earliest := 0
	for _, f := range files {
		t := f.time()
		if t.IsZero() {
			continue
		}
		bySubject[html.UnescapeString(f.Subject)] = int(t.Unix())
		if earliest == 0 || int(t.Unix()) < earliest {
			earliest = int(t.Unix())
		}
	}
	if earliest == 0 {
		return // no times in the answer: keep what the NZB says
	}
	for i := range n.Files {
		if t, ok := bySubject[n.Files[i].Subject]; ok {
			n.Files[i].Date = t
		} else {
			n.Files[i].Date = earliest
		}
	}
}

// pick chooses one post (the files of one set; Easynews lists one row per file): among
// those in a group of the link, if any are; complete ones ([n/N] all there) before the
// others; then the one closest to the date of the link, without a date the newest (or
// the oldest); a part of a post only if no set is complete, the largest part first.
func (e *Easynews) pick(all []easynewsFile, q Query) []easynewsFile {
	sets := map[string][]easynewsFile{}
	var order []string
	for _, f := range all {
		if f.Set == "" || f.Hash == "" || f.Sig == "" {
			continue
		}
		if sets[f.Set] == nil {
			order = append(order, f.Set)
		}
		sets[f.Set] = append(sets[f.Set], f)
	}
	inGroups := func(set string) bool {
		for _, f := range sets[set] {
			for _, g := range strings.Fields(f.Groups) {
				for _, want := range q.Groups {
					if strings.EqualFold(g, want) {
						return true
					}
				}
			}
		}
		return false
	}
	var cands []string
	for _, s := range order {
		if inGroups(s) {
			cands = append(cands, s)
		}
	}
	if len(cands) == 0 {
		cands = order
	}
	if len(cands) == 0 {
		return nil
	}
	when := func(set string) time.Time { // the earliest file of the set
		var t time.Time
		for _, f := range sets[set] {
			if ft := f.time(); !ft.IsZero() && (t.IsZero() || ft.Before(t)) {
				t = ft
			}
		}
		return t
	}
	target := q.Date
	if !target.IsZero() && !q.Exact {
		target = target.Add(12 * time.Hour)
	}
	share := func(set string) float64 { // files there / files of the post, by [n/N]
		seen := map[int]map[int]bool{} // N -> n
		for _, f := range sets[set] {
			s := match.ParseSubject(html.UnescapeString(f.Subject))
			if s.TotalFiles > 0 && s.File > 0 {
				if seen[s.TotalFiles] == nil {
					seen[s.TotalFiles] = map[int]bool{}
				}
				seen[s.TotalFiles][s.File] = true
			}
		}
		best := 0.0
		for total, files := range seen {
			best = math.Max(best, math.Min(1, float64(len(files))/float64(total)))
		}
		return best
	}
	shares := map[string]float64{}
	for _, s := range cands {
		shares[s] = share(s)
	}
	score := func(set string) float64 {
		t := when(set)
		switch {
		case t.IsZero():
			return math.Inf(1)
		case !target.IsZero():
			return math.Abs(t.Sub(target).Seconds())
		case e.Oldest:
			return float64(t.Unix())
		default:
			return -float64(t.Unix())
		}
	}
	sort.SliceStable(cands, func(i, j int) bool {
		ci, cj := shares[cands[i]] >= 1, shares[cands[j]] >= 1
		if ci != cj {
			return ci
		}
		if !ci && shares[cands[i]] != shares[cands[j]] {
			return shares[cands[i]] > shares[cands[j]]
		}
		return score(cands[i]) < score(cands[j])
	})
	return sets[cands[0]]
}

// easynewsForm is the download request of nzb-monkey-go: autoNZB and one field per file,
// "<n>&sig=<sig>" = "<hash>|<name>:<extension>" (both base64 without padding).
func easynewsForm(files []easynewsFile) (*bytes.Buffer, string, error) {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	enc := func(s string) string { return strings.TrimRight(base64.StdEncoding.EncodeToString([]byte(s)), "=") }
	if err := w.WriteField("autoNZB", "1"); err != nil {
		return nil, "", err
	}
	for i, f := range files {
		if err := w.WriteField(fmt.Sprintf("%d&sig=%s", i, f.Sig), f.Hash+"|"+enc(f.Name)+":"+enc(f.Ext)); err != nil {
			return nil, "", err
		}
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	return &b, w.FormDataContentType(), nil
}
