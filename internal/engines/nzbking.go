package engines

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"math"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Tensai75/nzbparser"

	"github.com/baunauhau/nzblnk-turbo/internal/match"
)

// NZBKing searches nzbking.com. The search is open to all, the NZBs need a (free) account:
// it signs in only when there is a post to download.
type NZBKing struct {
	web
	User, Pass string
	// MaxPages: result pages read at most (25 posts each); 0 = kingPages
	MaxPages int
	// Now, for tests
	Now func() time.Time

	mu       sync.Mutex
	signedIn bool
}

const kingPages = 8

// NewNZBKing is the engine with the login of [nzbking].
func NewNZBKing(user, pass string) *NZBKing {
	jar, _ := cookiejar.New(nil)
	return &NZBKing{web: web{name: "NZBKing", base: "https://nzbking.com", client: &http.Client{Jar: jar},
		login: "username and password in [nzbking]"}, User: user, Pass: pass}
}

// kingPost is one row of the search answer: one post (a collection of files).
type kingPost struct {
	ID, Subject string
	Groups      []string
	Have, Total int           // parts (articles) there / of the post
	Age         time.Duration // whole days
}

var (
	reKingRow     = regexp.MustCompile(`<div class='search-result'>`)
	reKingID      = regexp.MustCompile(`data-nzb="([0-9a-f]{8,40})"|<div id="([0-9a-f]{8,40})"></div>`)
	reKingSubject = regexp.MustCompile(`(?s)<div class='search-subject'>(.*?)<br>`)
	reKingParts   = regexp.MustCompile(`parts:\s*<span[^>]*>(\d+)/(\d+)</span>`)
	reKingGroups  = regexp.MustCompile(`(?s)<div class='search-groups'>(.*?)</div>`)
	reKingAge     = regexp.MustCompile(`<div class='search-age'>\s*(\d+)\s*([a-z])`)
	reKingNext    = regexp.MustCompile(`class="next-page-link" href="([^"]+)"`)
	reKingCSRF    = regexp.MustCompile(`name="csrfmiddlewaretoken" value="([^"]+)"`)
	reTags        = regexp.MustCompile(`<[^>]*>`)
)

// kingPage reads the posts of a result page and the offset of the next page ("" = none).
func kingPage(body []byte) (posts []kingPost, next url.Values) {
	s := string(body)
	locs := reKingRow.FindAllStringIndex(s, -1)
	for i, l := range locs {
		end := len(s)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		row := s[l[1]:end]
		var p kingPost
		if m := reKingID.FindStringSubmatch(row); m != nil {
			p.ID = m[1] + m[2]
		}
		if m := reKingSubject.FindStringSubmatch(row); m != nil {
			p.Subject = strings.Join(strings.Fields(html.UnescapeString(reTags.ReplaceAllString(m[1], ""))), " ")
		}
		if p.ID == "" || p.Subject == "" {
			continue // the header row, or something else
		}
		if m := reKingParts.FindStringSubmatch(row); m != nil {
			p.Have, _ = strconv.Atoi(m[1])
			p.Total, _ = strconv.Atoi(m[2])
		}
		if m := reKingGroups.FindStringSubmatch(row); m != nil {
			for _, g := range strings.Fields(html.UnescapeString(reTags.ReplaceAllString(m[1], " "))) {
				if strings.HasPrefix(g, "a.b.") {
					g = "alt.binaries." + g[4:]
				}
				p.Groups = append(p.Groups, g)
			}
		}
		if m := reKingAge.FindStringSubmatch(row); m != nil {
			n, _ := strconv.Atoi(m[1])
			unit := map[string]time.Duration{"m": time.Minute, "h": time.Hour, "d": 24 * time.Hour, "w": 7 * 24 * time.Hour,
				"y": 365 * 24 * time.Hour}[m[2]]
			p.Age = time.Duration(n) * unit
		}
		posts = append(posts, p)
	}
	if m := reKingNext.FindStringSubmatch(s); m != nil {
		if u, err := url.Parse(strings.ReplaceAll(html.UnescapeString(m[1]), " ", "+")); err == nil && u.Query().Get("o") != "" {
			next = url.Values{}
			for _, k := range []string{"dl", "o"} {
				if v := u.Query().Get(k); v != "" {
					next.Set(k, v)
				}
			}
		}
	}
	return posts, next
}

// find reads result pages for query and keeps the posts whose subject has the header. It
// stops at the last page, after MaxPages, or when the posts have become older than the
// link's date by more than a week (the answer is newest first); without a date the first
// page with a post of the header is enough (the newest one is taken).
func (k *NZBKing) find(ctx context.Context, query string, m *match.Matcher, q Query, now time.Time) (found []kingPost, pages int, err error) {
	v := url.Values{"q": {query}}
	limit := k.MaxPages
	if limit <= 0 {
		limit = kingPages
	}
	for pages < limit {
		body, err := k.get(ctx, k.base+"/search/?"+v.Encode())
		if err != nil {
			return found, pages, err
		}
		pages++
		posts, next := kingPage(body)
		var oldest time.Duration
		for _, p := range posts {
			if m.Match([]byte(p.Subject)) {
				found = append(found, p)
			}
			oldest = max(oldest, p.Age)
		}
		if next == nil || len(posts) == 0 {
			break
		}
		if q.Date.IsZero() && len(found) > 0 {
			break
		}
		if !q.Date.IsZero() && now.Add(-oldest).Before(q.Date.Add(-7*24*time.Hour)) {
			break
		}
		next.Set("q", query)
		v = next
	}
	return found, pages, nil
}

// pickKing chooses the post: in a group of the link if any is; complete before the others
// (then the most parts there); then the one nearest the link's date, without a date the
// newest.
func pickKing(posts []kingPost, q Query, now time.Time) kingPost {
	inGroups := func(p kingPost) bool {
		for _, g := range p.Groups {
			for _, want := range q.Groups {
				if strings.EqualFold(g, want) {
					return true
				}
			}
		}
		return false
	}
	var cands []kingPost
	for _, p := range posts {
		if inGroups(p) {
			cands = append(cands, p)
		}
	}
	if len(cands) == 0 {
		cands = posts
	}
	share := func(p kingPost) float64 {
		if p.Total <= 0 {
			return 0
		}
		return math.Min(1, float64(p.Have)/float64(p.Total))
	}
	target := q.Date
	if !target.IsZero() && !q.Exact {
		target = target.Add(12 * time.Hour)
	}
	score := func(p kingPost) float64 {
		if target.IsZero() {
			return p.Age.Seconds() // newest first
		}
		// the age is in whole days: the post is from that day, give or take one
		return math.Max(0, math.Abs(now.Add(-p.Age).Sub(target).Hours())-24)
	}
	sort.SliceStable(cands, func(i, j int) bool {
		si, sj := share(cands[i]), share(cands[j])
		if (si >= 1) != (sj >= 1) {
			return si >= 1
		}
		if si < 1 && si != sj {
			return si > sj
		}
		return score(cands[i]) < score(cands[j])
	})
	return cands[0]
}

// ErrKingLogin: NZBKing refused the login.
var ErrKingLogin = errors.New("NZBKing refused the sign-in: check username and password in [nzbking]")

// signIn signs in once per run (the session is a cookie).
func (k *NZBKing) signIn(ctx context.Context) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.signedIn {
		return nil
	}
	if k.User == "" || k.Pass == "" {
		return fmt.Errorf("NZBKing: a free account is needed for the NZBs: username and password in [nzbking]")
	}
	page, err := k.get(ctx, k.base+"/signin.html")
	if err != nil {
		return fmt.Errorf("NZBKing sign-in: %w", err)
	}
	m := reKingCSRF.FindSubmatch(page)
	if m == nil {
		return fmt.Errorf("NZBKing sign-in: no form on the page (has the site changed?)")
	}
	form := url.Values{"csrfmiddlewaretoken": {string(m[1])}, "currenturl": {""}, "user": {k.User}, "current-password": {k.Pass}}
	h := http.Header{}
	h.Set("Content-Type", "application/x-www-form-urlencoded")
	h.Set("Referer", k.base+"/")
	h.Set("Origin", k.base)
	h.Set("X-Requested-With", "XMLHttpRequest")
	body, err := k.do(ctx, http.MethodPost, k.base+"/signin/", strings.NewReader(form.Encode()), h)
	if err != nil {
		if strings.Contains(err.Error(), "429") {
			return fmt.Errorf("NZBKing sign-in: too many attempts, try again in a minute")
		}
		return fmt.Errorf("NZBKing sign-in: %w", err)
	}
	var r struct {
		Status int `json:"status"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return fmt.Errorf("NZBKing sign-in: unexpected answer: %w", err)
	}
	switch r.Status {
	case 0, 1:
		k.signedIn = true
		return nil
	case 3:
		return fmt.Errorf("NZBKing sign-in: the service is unavailable, try again later")
	default:
		return ErrKingLogin
	}
}

func (k *NZBKing) Search(ctx context.Context, q Query) (*nzbparser.Nzb, error) {
	now := time.Now()
	if k.Now != nil {
		now = k.Now()
	}
	m := match.NewMatcher(q.Header)
	// the header as a phrase first (a word search finds much else), then its words
	posts, pages, err := k.find(ctx, `"`+q.Header+`"`, m, q, now)
	if err == nil && len(posts) == 0 {
		var more int
		posts, more, err = k.find(ctx, q.Header, m, q, now)
		pages += more
	}
	if err != nil {
		return nil, fmt.Errorf("NZBKing search: %w", err)
	}
	if len(posts) == 0 {
		return nil, ErrNotFound
	}
	p := pickKing(posts, q, now)
	if q.Detail != nil {
		q.Detail(fmt.Sprintf("NZBKing: %d posts of the header on %d result pages, taken %s (%d/%d parts, %d days old, %s)",
			len(posts), pages, p.ID, p.Have, p.Total, int(p.Age.Hours()/24), strings.Join(p.Groups, " ")))
	}
	if err := k.signIn(ctx); err != nil {
		return nil, err
	}
	body, err := k.get(ctx, k.base+"/nzb:"+url.PathEscape(p.ID)+"/")
	if err != nil {
		return nil, fmt.Errorf("NZBKing download: %w", err)
	}
	if !strings.Contains(string(body[:min(len(body), 4096)]), "<nzb") {
		return nil, fmt.Errorf("NZBKing: no NZB in the answer (signed in? check [nzbking])")
	}
	n, err := nzbparser.ParseString(string(body))
	if err != nil {
		return nil, fmt.Errorf("NZBKing: not an NZB: %w", err)
	}
	if n.Files.Len() == 0 {
		return nil, fmt.Errorf("NZBKing: the NZB is empty")
	}
	return n, nil
}
