package engines

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// kingFake is a small NZBKing: result pages of 25 posts (newest first), the sign-in with
// its CSRF token and session cookie, and the NZBs, only for a signed-in session.
type kingFake struct {
	posts        []kingPost
	phrase       bool // the phrase search ("…") finds the posts; else only the word search
	signinStatus int  // the JSON status of /signin/ (0 = ok)
	signinCode   int  // an HTTP status instead (429, …)
	searches     atomic.Int32
	signins      atomic.Int32
	downloads    atomic.Int32
	lostSession  bool // the NZB download answers with the sign-in page
}

func (f *kingFake) server(t *testing.T) *httptest.Server {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/search/":
			f.searches.Add(1)
			q := r.URL.Query().Get("q")
			o, _ := strconv.Atoi(r.URL.Query().Get("o"))
			var hits []kingPost
			if strings.HasPrefix(q, `"`) == f.phrase {
				hits = f.posts
			}
			var b strings.Builder
			b.WriteString(`<div class='search-results'><div class='search-result'><div class='search-subject-hdr'>Subject</div></div>`)
			for i := o; i < min(o+25, len(hits)); i++ {
				p := hits[i]
				var gs strings.Builder
				for _, g := range p.Groups {
					fmt.Fprintf(&gs, "\n\n%s\n\n", strings.Replace(g, "alt.binaries.", "a.b.", 1))
				}
				fmt.Fprintf(&b, `
    <div class='search-result'>
      <div class='search-select'><input type="checkbox" name="nzb" value="%s"></div>
      <div class='search-subject'>

%s

        <br>
        <a href="/nzb:%s/" class="button" download data-nzb="%s">NZB&#11015;</a>
        parts:
        <span class="warning">%d/%d</span>
        <div id="%s"></div>
      </div>
      <div class='search-poster'><a href="/poster/x">poster</a></div>
      <div class='search-groups'>%s</div>
      <div class='search-age'>
%dd
      </div>
    </div>`, p.ID, html.EscapeString(p.Subject), p.ID, p.ID, p.Have, p.Total, p.ID, gs.String(), int(p.Age.Hours()/24))
			}
			b.WriteString(`</div>`)
			if o+25 < len(hits) {
				// as the site writes it: the query unescaped, &amp; between the keys
				fmt.Fprintf(&b, `<div class="pagination"><a class="next-page-link" href="/search/?q=%s&amp;dl=1752319742&amp;o=%d">next 25 posts</a></div>`,
					html.EscapeString(q), o+25)
			}
			w.Write([]byte(b.String()))
		case r.URL.Path == "/signin.html":
			http.SetCookie(w, &http.Cookie{Name: "csrf", Value: "tok1", Path: "/"})
			w.Write([]byte(`<form method="post" action="/signin/" class="modal-form">
<input type="hidden" name="csrfmiddlewaretoken" value="form1">
<input class="login" id="user" name="user" type="text"></form>`))
		case r.URL.Path == "/signin/" && r.Method == http.MethodPost:
			f.signins.Add(1)
			if f.signinCode != 0 {
				w.WriteHeader(f.signinCode)
				return
			}
			c, err := r.Cookie("csrf")
			if err != nil || c.Value != "tok1" || r.FormValue("csrfmiddlewaretoken") != "form1" || r.Header.Get("Referer") == "" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			status := f.signinStatus
			if status == 0 && (r.FormValue("user") != "kinguser" || r.FormValue("current-password") != "KingPass9") {
				status = 2
			}
			if status == 0 {
				http.SetCookie(w, &http.Cookie{Name: "session", Value: "s1", Path: "/"})
			}
			fmt.Fprintf(w, `{"ok": %t, "status": %d, "reason": "x"}`, status == 0, status)
		case strings.HasPrefix(r.URL.Path, "/nzb:"):
			f.downloads.Add(1)
			if c, err := r.Cookie("session"); err != nil || c.Value != "s1" || f.lostSession {
				w.Write([]byte(`<html><a href="/signin.html">Sign in</a></html>`))
				return
			}
			id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/nzb:"), "/")
			w.Header().Set("Content-Type", "application/x-nzb")
			fmt.Fprintf(w, `<?xml version="1.0" encoding="iso-8859-1" ?>
<nzb xmlns="http://www.newzbin.com/DTD/2003/nzb">
<file poster="p" date="1470496470" subject="%s [1/1] - &quot;a.rar&quot; yEnc (1/1)"><groups><group>alt.binaries.test</group></groups>
<segments><segment bytes="100" number="1">%s@king</segment></segments></file></nzb>`, id, id)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func kingEngine(s *httptest.Server) *NZBKing {
	k := NewNZBKing("kinguser", "KingPass9")
	k.base = s.URL
	k.Now = func() time.Time { return time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC) }
	return k
}

const kingDay = 24 * time.Hour

// fid makes the 24 hex digits NZBKing uses as ids.
func fid(n int) string { return fmt.Sprintf("%024x", n) }

func TestNZBKingNotFound(t *testing.T) {
	f := &kingFake{phrase: true, posts: []kingPost{{ID: fid(1), Subject: "Other.Post.2016 [1/3]", Have: 10, Total: 10}}}
	k := kingEngine(f.server(t))
	if _, err := k.Search(context.Background(), Query{Header: "Garden.Photos.2016"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("%v", err)
	}
	// phrase, then words; no sign-in for nothing
	if f.searches.Load() != 2 || f.signins.Load() != 0 {
		t.Fatalf("searches %d, sign-ins %d", f.searches.Load(), f.signins.Load())
	}
}

func TestNZBKingOne(t *testing.T) {
	for _, phrase := range []bool{true, false} {
		f := &kingFake{phrase: phrase, posts: []kingPost{
			{ID: fid(7), Subject: `Garden.Photos.2016 [1/3] - "garden.part1.rar" yEnc`, Have: 150, Total: 150,
				Groups: []string{"alt.binaries.test"}, Age: 142 * kingDay}}}
		k := kingEngine(f.server(t))
		var details []string
		n, err := k.Search(context.Background(), Query{Header: "garden.photos.2016", Detail: func(s string) { details = append(details, s) }})
		if err != nil || n.Files.Len() != 1 || !strings.HasPrefix(n.Files[0].Subject, fid(7)) {
			t.Fatalf("phrase %t: %v %+v", phrase, err, n)
		}
		if f.signins.Load() != 1 || len(details) != 1 || !strings.Contains(details[0], "alt.binaries.test") {
			t.Fatalf("sign-ins %d, %q", f.signins.Load(), details)
		}
		// a second search in the same run signs in no more
		k.Search(context.Background(), Query{Header: "garden.photos.2016"})
		if f.signins.Load() != 1 {
			t.Fatalf("signed in again: %d", f.signins.Load())
		}
	}
}

// Several posts under the header: the group of the link, then complete, then the date.
func TestNZBKingSeveral(t *testing.T) {
	sub := func(n int) string { return fmt.Sprintf(`Garden.Photos.2016 [%d/3] - "g.rar" yEnc`, n) }
	posts := []kingPost{
		{ID: fid(1), Subject: sub(1), Have: 100, Total: 100, Groups: []string{"alt.binaries.other"}, Age: 10 * kingDay},
		{ID: fid(2), Subject: sub(1), Have: 90, Total: 100, Groups: []string{"alt.binaries.test"}, Age: 20 * kingDay},
		{ID: fid(3), Subject: sub(2), Have: 100, Total: 100, Groups: []string{"alt.binaries.test"}, Age: 30 * kingDay},
		{ID: fid(4), Subject: sub(1), Have: 100, Total: 100, Groups: []string{"alt.binaries.test"}, Age: 300 * kingDay},
	}
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name string
		q    Query
		want string
	}{
		{"no date: the newest complete one in the link's group", Query{Groups: []string{"alt.binaries.test"}}, fid(3)},
		{"a date near the old one", Query{Groups: []string{"alt.binaries.test"}, Date: now.Add(-299 * kingDay)}, fid(4)},
		{"a date near the incomplete one: complete still first", Query{Groups: []string{"alt.binaries.test"}, Date: now.Add(-20 * kingDay)}, fid(3)},
		{"no group of the link: all posts count", Query{Groups: []string{"alt.binaries.none"}}, fid(1)},
	} {
		f := &kingFake{phrase: true, posts: posts}
		k := kingEngine(f.server(t))
		c.q.Header = "Garden.Photos.2016"
		n, err := k.Search(context.Background(), c.q)
		if err != nil || !strings.HasPrefix(n.Files[0].Subject, c.want) {
			t.Fatalf("%s: %v %v", c.name, err, n)
		}
	}
}

// Many posts: the pages are read until the date is passed, at most MaxPages; without a date
// the first page with the header is enough.
func TestNZBKingManyPages(t *testing.T) {
	var posts []kingPost
	for i := 0; i < 400; i++ { // two a day, newest first
		posts = append(posts, kingPost{ID: fid(1000 + i), Subject: "Garden.Photos.2016 [1/3]", Have: 10, Total: 10,
			Groups: []string{"alt.binaries.test"}, Age: time.Duration(i/2) * kingDay})
	}
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	f := &kingFake{phrase: true, posts: posts}
	k := kingEngine(f.server(t))
	n, err := k.Search(context.Background(), Query{Header: "Garden.Photos.2016"})
	if err != nil || !strings.HasPrefix(n.Files[0].Subject, fid(1000)) || f.searches.Load() != 1 {
		t.Fatalf("no date: %v, %d pages", err, f.searches.Load())
	}
	// 40 days back: posts 80, 81 (page 4), which reaches 49 days: more than a week past
	f = &kingFake{phrase: true, posts: posts}
	k = kingEngine(f.server(t))
	n, err = k.Search(context.Background(), Query{Header: "Garden.Photos.2016", Date: now.Add(-40 * kingDay), Exact: true})
	if err != nil || f.searches.Load() != 4 {
		t.Fatalf("dated: %v, %d pages", err, f.searches.Load())
	}
	if id := n.Files[0].Subject[:24]; id != fid(1080) && id != fid(1081) && id != fid(1078) && id != fid(1079) && id != fid(1082) && id != fid(1083) {
		t.Fatalf("dated: took %s", id)
	}
	// older than all pages allowed: the nearest of what was read
	f = &kingFake{phrase: true, posts: posts}
	k = kingEngine(f.server(t))
	k.MaxPages = 3
	n, err = k.Search(context.Background(), Query{Header: "Garden.Photos.2016", Date: now.Add(-190 * kingDay)})
	if err != nil || f.searches.Load() != 3 || n.Files[0].Subject[:24] != fid(1074) {
		t.Fatalf("limit: %v, %d pages, %s", err, f.searches.Load(), n.Files[0].Subject[:24])
	}
}

func TestNZBKingSignInErrors(t *testing.T) {
	post := []kingPost{{ID: fid(5), Subject: "Garden.Photos.2016 [1/1]", Have: 1, Total: 1}}
	q := Query{Header: "Garden.Photos.2016"}
	// wrong password
	f := &kingFake{phrase: true, posts: post}
	k := kingEngine(f.server(t))
	k.Pass = "wrong"
	if _, err := k.Search(context.Background(), q); !errors.Is(err, ErrKingLogin) || f.downloads.Load() != 0 {
		t.Fatalf("%v, %d downloads", err, f.downloads.Load())
	}
	// no login configured
	k = kingEngine(f.server(t))
	k.User = ""
	if _, err := k.Search(context.Background(), q); err == nil || !strings.Contains(err.Error(), "[nzbking]") {
		t.Fatalf("%v", err)
	}
	// too many attempts, service down
	for code, want := range map[int]string{429: "try again in a minute", 503: "503"} {
		f = &kingFake{phrase: true, posts: post, signinCode: code}
		if _, err := kingEngine(f.server(t)).Search(context.Background(), q); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%d: %v", code, err)
		}
	}
	f = &kingFake{phrase: true, posts: post, signinStatus: 3}
	if _, err := kingEngine(f.server(t)).Search(context.Background(), q); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("%v", err)
	}
	// signed in, but the download wants a sign-in again
	f = &kingFake{phrase: true, posts: post, lostSession: true}
	if _, err := kingEngine(f.server(t)).Search(context.Background(), q); err == nil || !strings.Contains(err.Error(), "no NZB") {
		t.Fatalf("%v", err)
	}
}

func TestKingPageAges(t *testing.T) {
	body := `<div class='search-result'><div class='search-subject'>A &amp; B<br>
<a data-nzb="0123456789abcdef01234567">NZB</a> parts: <span class="allgood">5/5</span></div>
<div class='search-groups'>a.b.test alt.binaries.more</div><div class='search-age'>
3h</div></div>
<div class="pagination"><a class="next-page-link" href="/search/?q=a b&amp;dl=9&amp;o=25">next</a></div>`
	posts, next := kingPage([]byte(body))
	if len(posts) != 1 || posts[0].Subject != "A & B" || posts[0].Age != 3*time.Hour || posts[0].Have != 5 ||
		strings.Join(posts[0].Groups, ",") != "alt.binaries.test,alt.binaries.more" || next.Get("o") != "25" || next.Get("dl") != "9" {
		t.Fatalf("%+v %v", posts, next)
	}
}
