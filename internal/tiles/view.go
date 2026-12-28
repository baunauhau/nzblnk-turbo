package tiles

import (
	"context"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math/bits"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/search"
)

//go:embed view.html
var viewHTML []byte

// FirstMonth: the view starts here (the oldest articles servers keep are from 2008).
const FirstMonth = "2009-01"

// ViewGroup is one group in the view: per month from FirstMonth to the current month.
type ViewGroup struct {
	Name      string    `json:"name"`
	Articles  []float64 `json:"articles"`   // estimated articles per month (0 = unknown or none)
	Rough     []bool    `json:"rough"`      // the estimate interpolates over more than a month
	Days      []uint64  `json:"days"`       // days read: bit d-1 = day d (UTC)
	Peer      []uint64  `json:"peer"`       // of them, days taken from another computer
	Empty     []uint64  `json:"empty"`      // of them, days where the server had nothing
	Dated     []uint64  `json:"dated"`      // days with a date point in every slot of the cache (of the server with the most), same bits
	DatedSome []uint64  `json:"dated_some"` // days with a date point in some slots
	// Slots: per month, hex of a byte per day (bit s = a date point in slot s of the day,
	// UTC, index.SlotHours each); "" = none in the month
	Slots []string `json:"slots"`
	// DatesFrom: the server whose date points Articles, Dated and Slots come from
	DatesFrom string   `json:"dates_from,omitempty"`
	Imported  []bool   `json:"imported"`  // names from the local header index (extent unknown)
	NameDays  []uint64 `json:"name_days"` // days with such names (same bits as Days)
	Records   []int    `json:"records"`
	Bytes     []int64  `json:"bytes"`
	// Need: estimated bytes of all its tiles when complete; NamesPerArticle the rate used
	Need            int64   `json:"need"`
	NamesPerArticle float64 `json:"names_per_article"`
	// Net: per month, the days the other computers of the network have (same bits as
	// Days); NetPeers: how many of them have some (both empty without a network)
	Net      []uint64 `json:"net,omitempty"`
	NetPeers []int    `json:"net_peers,omitempty"`
	// NetQueued: per month, the days other computers of the network have queued to read
	NetQueued []uint64 `json:"net_queued,omitempty"`
	// NetDates: the date points the network has of the group, per server
	NetDates []NetDates `json:"net_dates,omitempty"`
}

// View is what the page shows.
type View struct {
	First       string       `json:"first"`
	Months      int          `json:"months"`
	Groups      []ViewGroup  `json:"groups"`
	Connections int          `json:"connections"` // for the estimates
	Rate        int          `json:"rate"`        // overview lines per second and connection (measured on old ranges, 20k at a time)
	Network     bool         `json:"network"`     // a network is set up ([network])
	Peers       []PeerView   `json:"peers,omitempty"`
	Crawl       bool         `json:"crawl"` // a news server is set up for reading
	MaxConns    int          `json:"max_conns"`
	Servers     []ServerView `json:"servers,omitempty"` // the servers jobs run on, the first first
}

// ServerView is a server the index reads from.
type ServerView struct {
	Host   string `json:"host"`
	Conns  int    `json:"conns"`
	Read   int64  `json:"read"`   // bytes in this run of the index
	Budget int64  `json:"budget"` // 0 = no limit
}

// defaultNamesPerArticle: names kept per article where nothing was read yet (measured in
// samples: 0.0001 to 0.017, about 0.003 over the forum groups).
const defaultNamesPerArticle = 0.003

// monthIndex is the number of month m counted from first.
func monthIndex(first, m time.Time) int {
	return (m.Year()-first.Year())*12 + int(m.Month()) - int(first.Month())
}

// BuildView sums up the store and the date points of the cache for the page.
// live adds date points not in the cache yet (a running map). Date points are per server
// (article numbers differ between providers): a group shows those of prefer (the server the
// index works with), and only without any there those of the server with the most.
func BuildView(st *Store, cacheDir string, connections int, now time.Time, live map[string][]search.DatePoint, prefer ...string) (View, error) {
	first, _ := MonthStart(FirstMonth)
	cur, _ := MonthStart(MonthOf(now))
	n := monthIndex(first, cur) + 1
	// (an empty list, not null: a new index has no group yet, and the page lists them)
	v := View{First: FirstMonth, Months: n, Connections: connections, Rate: 1700, Groups: []ViewGroup{}}
	groups := map[string]*ViewGroup{}
	get := func(name string) *ViewGroup {
		g := groups[name]
		if g == nil {
			g = &ViewGroup{Name: name, Articles: make([]float64, n), Rough: make([]bool, n), Days: make([]uint64, n), Dated: make([]uint64, n), DatedSome: make([]uint64, n), Slots: make([]string, n),
				Imported: make([]bool, n), NameDays: make([]uint64, n), Records: make([]int, n), Bytes: make([]int64, n), Peer: make([]uint64, n), Empty: make([]uint64, n)}
			groups[name] = g
		}
		return g
	}
	// volumes: the date points of the preferred server, else of the one with the most
	best, from := map[string]datePoints{}, map[string]string{}
	// rank: the preferred server first, then those with the same numbering, then the rest
	rank := map[string]int{}
	if len(prefer) > 0 && prefer[0] != "" {
		pref := index.Folder(prefer[0])
		rank[pref] = 2
		for _, t := range index.Same(filepath.Join(cacheDir, "dates"))[pref] {
			rank[t] = 1
		}
	}
	picked := map[string]int{} // group -> rank of the server picked
	servers, _ := os.ReadDir(filepath.Join(cacheDir, "dates"))
	for _, sv := range servers {
		files, _ := filepath.Glob(filepath.Join(cacheDir, "dates", sv.Name(), "*.txt"))
		dc := index.NewDateCache(filepath.Join(cacheDir, "dates"), sv.Name())
		for _, f := range files {
			name := strings.ToLower(strings.TrimSuffix(filepath.Base(f), ".txt"))
			pts := datePoints(dc.Points(name))
			r, prev := rank[sv.Name()], picked[name]
			if len(pts) == 0 || (from[name] != "" && (r < prev || r == prev && len(pts) <= len(best[name]))) {
				continue
			}
			sort.Slice(pts, func(i, j int) bool { return pts[i].Date.Before(pts[j].Date) })
			best[name], from[name], picked[name] = pts, sv.Name(), r
		}
	}
	for name, extra := range live {
		pts := append(append(datePoints(nil), best[name]...), extra...)
		sort.Slice(pts, func(i, j int) bool { return pts[i].Date.Before(pts[j].Date) })
		best[name] = pts
	}
	for name, pts := range best {
		g := get(name)
		g.DatesFrom = from[name]
		slots := map[int64]uint8{} // day -> its slots with a point
		for _, pt := range pts {
			u := pt.Date.Unix()
			if u >= 0 {
				slots[u/86400] |= 1 << (u % 86400 / (index.SlotHours * 3600))
			}
		}
		perMonth := map[int][]byte{}
		for d, mask := range slots {
			if u := time.Unix(d*86400, 0).UTC(); !u.Before(first) {
				if i := monthIndex(first, u); i < n {
					g.DatedSome[i] |= 1 << (u.Day() - 1)
					if bits.OnesCount8(mask) >= 24/index.SlotHours {
						g.Dated[i] |= 1 << (u.Day() - 1)
					}
					if perMonth[i] == nil {
						perMonth[i] = make([]byte, 31)
					}
					perMonth[i][u.Day()-1] = mask
				}
			}
		}
		for i, b := range perMonth {
			g.Slots[i] = hex.EncodeToString(b)
		}
		for i := 0; i < n; i++ {
			a, sa, ok1 := pts.atTime(first.AddDate(0, i, 0))
			b, sb, ok2 := pts.atTime(first.AddDate(0, i+1, 0))
			if !ok1 {
				continue // before the oldest point: nothing known (usually nothing kept)
			}
			if !ok2 {
				b, sb = pts[len(pts)-1].Article, 0
			}
			if b > a {
				g.Articles[i] = float64(b - a)
				g.Rough[i] = sa > 15*24*time.Hour || sb > 15*24*time.Hour
			}
		}
	}
	tiles, err := st.Tiles()
	if err != nil {
		return v, err
	}
	crawled, crawledNames := map[string]int64{}, map[string]int64{}
	for _, t := range tiles {
		crawled[t.Group] += t.Crawled
		crawledNames[t.Group] += t.CrawledNames
		m, err := MonthStart(t.Month)
		if err != nil {
			continue
		}
		i := monthIndex(first, m)
		if i < 0 || i >= n {
			continue
		}
		g := get(t.Group)
		g.Days[i] = t.Days
		g.Peer[i] = t.PeerDays
		g.Empty[i] = t.EmptyDays
		g.Imported[i] = t.Imported
		g.NameDays[i] = t.NameDays
		g.Records[i] += t.Records
		g.Bytes[i] += t.Bytes
	}
	for name, g := range groups {
		g.NamesPerArticle = defaultNamesPerArticle
		if a := crawled[name]; a >= 100_000 {
			g.NamesPerArticle = float64(crawledNames[name]) / float64(a)
		}
		var arts float64
		for _, a := range g.Articles {
			arts += a
		}
		g.Need = int64(arts * g.NamesPerArticle * recordLen)
		v.Groups = append(v.Groups, *g)
	}
	sort.Slice(v.Groups, func(i, j int) bool { return v.Groups[i].Name < v.Groups[j].Name })
	return v, nil
}

// AddNetwork puts what the network has into the view: a group only the others have gets
// a row of its own.
func (v *View) AddNetwork(have map[TileKey]NetDays) { v.AddNetworkAll(have, nil, nil) }

// AddNetworkAll is AddNetwork with the date points the network has too (here: the points
// per server and group in the date cache here, from index.Servers).
func (v *View) AddNetworkAll(have map[TileKey]NetDays, dates map[string][]NetDates, here map[string]map[string]int) {
	first, _ := MonthStart(v.First)
	idx := map[string]int{}
	for i := range v.Groups {
		idx[v.Groups[i].Name] = i
	}
	row := func(name string) *ViewGroup {
		gi, ok := idx[name]
		if !ok {
			n := v.Months
			v.Groups = append(v.Groups, ViewGroup{Name: name, Articles: make([]float64, n), Rough: make([]bool, n), Days: make([]uint64, n),
				Dated: make([]uint64, n), DatedSome: make([]uint64, n), Slots: make([]string, n), Imported: make([]bool, n),
				NameDays: make([]uint64, n), Records: make([]int, n), Bytes: make([]int64, n), Peer: make([]uint64, n), Empty: make([]uint64, n), NamesPerArticle: defaultNamesPerArticle})
			gi = len(v.Groups) - 1
			idx[name] = gi
		}
		return &v.Groups[gi]
	}
	for g, ds := range dates {
		if !safeGroup.MatchString(g) {
			continue
		}
		r := row(g)
		for _, d := range ds {
			d.Here = here[d.Server][g]
			r.NetDates = append(r.NetDates, d)
		}
	}
	for k, nd := range have {
		m, err := MonthStart(k.Month)
		if err != nil {
			continue
		}
		i := monthIndex(first, m)
		if i < 0 || i >= v.Months || !safeGroup.MatchString(k.Group) {
			continue
		}
		g := row(k.Group)
		if g.Net == nil {
			g.Net, g.NetPeers = make([]uint64, v.Months), make([]int, v.Months)
		}
		g.Net[i] |= nd.Days & AllDays(k.Month)
		g.NetPeers[i] = max(g.NetPeers[i], nd.Peers)
	}
	for i := range v.Groups {
		if v.Groups[i].Net == nil {
			v.Groups[i].Net, v.Groups[i].NetPeers = make([]uint64, v.Months), make([]int, v.Months)
		}
	}
	sort.Slice(v.Groups, func(i, j int) bool { return v.Groups[i].Name < v.Groups[j].Name })
}

// AddNetQueued marks the days the others have queued, in the groups shown here (a group
// only queued elsewhere is not added).
func (v *View) AddNetQueued(q map[TileKey]uint64) {
	first, err := MonthStart(v.First)
	if err != nil {
		return
	}
	at := map[string]int{}
	for i, g := range v.Groups {
		at[g.Name] = i
	}
	for k, d := range q {
		gi, ok := at[k.Group]
		m, err := MonthStart(k.Month)
		if !ok || err != nil {
			continue
		}
		i := monthIndex(first, m)
		if i < 0 || i >= v.Months {
			continue
		}
		g := &v.Groups[gi]
		if g.NetQueued == nil {
			g.NetQueued = make([]uint64, v.Months)
		}
		g.NetQueued[i] |= d & AllDays(k.Month)
	}
}

// atTime is the article number at time t, interpolated; slack as in at.
func (p datePoints) atTime(t time.Time) (article int, slack time.Duration, ok bool) {
	i := sort.Search(len(p), func(i int) bool { return !p[i].Date.Before(t) })
	if i < len(p) && p[i].Date.Equal(t) {
		return p[i].Article, 0, true
	}
	if i == 0 || i == len(p) {
		return 0, 0, false
	}
	a, b := p[i-1], p[i]
	span := b.Date.Sub(a.Date)
	frac := float64(t.Sub(a.Date)) / float64(span)
	return a.Article + int(frac*float64(b.Article-a.Article)), span / 2, true
}

// LookupResult is a post a header points to, as the page shows it.
type LookupResult struct {
	Time       string   `json:"time"`
	Groups     []string `json:"groups"`
	SlackHours float64  `json:"slack_hours"`
	Weak       bool     `json:"weak"`
	Link       string   `json:"link"`
}

// localOnly refuses requests that do not come to 127.0.0.1 or localhost by name (a web page
// elsewhere pointing a name of its own at this port), and changes that do not carry the
// page's own header (a form on another web page cannot set it).
func localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if host != "127.0.0.1" && host != "localhost" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Header.Get("X-Nzblnk-Index") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// Extras: what the page offers beyond the index, given by the program (nil = not offered).
type Extras struct {
	// Settings: what the configuration says, for the Settings tab: no logins, no passwords
	Settings func() any
	// Open shows the configuration file ("config") or the log folder ("logs")
	Open func(what string) error
	// Latest asks for the newest release: its tag, its page, and whether it is newer
	Latest func(ctx context.Context) (tag, url string, newer bool, err error)
}

// Handler serves the page and its data; cr (nil = no news server) runs the jobs, quit (if
// set) ends the program (the page's stop button).
func Handler(st *Store, cacheDir string, cr *Crawler, quit func()) http.Handler {
	return HandlerWith(st, cacheDir, cr, quit, Extras{})
}

// HandlerWith is Handler with the extras of the Settings tab.
func HandlerWith(st *Store, cacheDir string, cr *Crawler, quit func(), x Extras) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/settings", func(w http.ResponseWriter, r *http.Request) {
		if x.Settings == nil {
			http.Error(w, "no settings here", http.StatusNotFound)
			return
		}
		writeJSON(w, x.Settings())
	})
	mux.HandleFunc("POST /api/open/{what}", func(w http.ResponseWriter, r *http.Request) {
		what := r.PathValue("what")
		if x.Open == nil || what != "config" && what != "logs" {
			http.Error(w, "nothing to open", http.StatusNotFound)
			return
		}
		if err := x.Open(what); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	// a POST, so no other web page can make this program ask GitHub (an image tag sends GET)
	mux.HandleFunc("POST /api/update", func(w http.ResponseWriter, r *http.Request) {
		if x.Latest == nil {
			http.Error(w, "no update check here", http.StatusNotFound)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		tag, url, newer, err := x.Latest(ctx)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		writeJSON(w, map[string]any{"tag": tag, "url": url, "newer": newer})
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(viewHTML)
	})
	mux.HandleFunc("GET /api/view", func(w http.ResponseWriter, r *http.Request) {
		conns, maxConns := 10, 0
		var live map[string][]search.DatePoint
		if cr != nil {
			conns, maxConns, live = cr.Connections(), cr.MaxConns, cr.MapPoints()
		}
		prefer := r.URL.Query().Get("server") // (the page's "dates on" choice)
		if prefer == "" && cr != nil {
			prefer = cr.Host
		}
		v, err := BuildView(st, cacheDir, conns, time.Now(), live, prefer)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		v.Crawl, v.MaxConns = cr != nil, maxConns
		if cr != nil && cr.Net != nil {
			v.Network, v.Peers = true, cr.Net.Peers()
			v.AddNetworkAll(cr.Net.Have(), cr.Net.DatesHave(), index.Servers(filepath.Join(cacheDir, "dates")))
			for i := range v.Groups {
				for k := range v.Groups[i].NetDates {
					v.Groups[i].NetDates[k].Mine = cr.MyServer(v.Groups[i].NetDates[k].Server)
				}
			}
			if nq, ok := cr.Net.(NetQueue); ok {
				v.AddNetQueued(nq.Queued())
			}
		}
		if cr != nil {
			for _, b := range cr.Servers() {
				v.Servers = append(v.Servers, ServerView{Host: b.Host, Conns: b.MaxConns, Read: b.Read(), Budget: b.Budget})
			}
		}
		writeJSON(w, v)
	})
	mux.HandleFunc("GET /api/lookup", func(w http.ResponseWriter, r *http.Request) {
		header := strings.TrimSpace(r.URL.Query().Get("h"))
		hits, err := st.Lookup(header)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		out := []LookupResult{}
		for _, c := range Candidates(hits) {
			out = append(out, LookupResult{Time: c.Time.UTC().Format("2006-01-02 15:04"), Groups: c.Groups,
				SlackHours: c.SlackHours, Weak: c.Weak, Link: c.Link(header)})
		}
		writeJSON(w, out)
	})
	mux.HandleFunc("GET /api/jobs", func(w http.ResponseWriter, r *http.Request) {
		jobs := []Job{}
		if cr != nil {
			jobs = cr.Jobs()
		}
		writeJSON(w, jobs)
	})
	mux.HandleFunc("POST /api/jobs", func(w http.ResponseWriter, r *http.Request) {
		if cr == nil {
			http.Error(w, "no news server set up ([directsearch] in the configuration)", http.StatusConflict)
			return
		}
		var spec JobSpec
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&spec); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		jobs, err := cr.Add(spec)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, jobs)
	})
	mux.HandleFunc("POST /api/jobs/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.Atoi(r.PathValue("id"))
		if err != nil || cr == nil {
			http.Error(w, "no such job", http.StatusNotFound)
			return
		}
		cr.Cancel(id)
		writeJSON(w, cr.Jobs())
	})
	for _, act := range []string{"pause", "resume", "force"} {
		mux.HandleFunc("POST /api/jobs/{id}/"+act, func(w http.ResponseWriter, r *http.Request) {
			id, err := strconv.Atoi(r.PathValue("id"))
			if err != nil || cr == nil {
				http.Error(w, "no such job", http.StatusNotFound)
				return
			}
			switch act {
			case "pause":
				cr.Pause(id)
			case "force":
				cr.Force(id)
			default:
				cr.Resume(id)
			}
			writeJSON(w, cr.Jobs())
		})
	}
	// the whole queue: hold and release, order, clearing; the throughput counters
	for _, act := range []string{"hold", "release", "clear", "cancel-waiting"} {
		mux.HandleFunc("POST /api/queue/"+act, func(w http.ResponseWriter, r *http.Request) {
			if cr == nil {
				http.Error(w, "no news server set up", http.StatusConflict)
				return
			}
			switch act {
			case "hold":
				cr.Hold()
			case "release":
				cr.Release()
			case "clear":
				cr.ClearFinished()
			default:
				cr.CancelWaiting()
			}
			writeJSON(w, cr.Jobs())
		})
	}
	mux.HandleFunc("POST /api/jobs/{id}/up", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.Atoi(r.PathValue("id"))
		if err != nil || cr == nil {
			http.Error(w, "no such job", http.StatusNotFound)
			return
		}
		cr.MoveUp(id)
		writeJSON(w, cr.Jobs())
	})
	// forget a day or a month: its names and marks from reads and the network go (as if
	// never read), e.g. a day read by mistake
	mux.HandleFunc("POST /api/forget", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Group, Span string }
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil || !safeGroup.MatchString(req.Group) {
			http.Error(w, "a group and a day (YYYY-MM-DD) or month (YYYY-MM)", http.StatusBadRequest)
			return
		}
		month, days, ok := forgetSpan(req.Span)
		if !ok {
			http.Error(w, "not a day (YYYY-MM-DD) or month (YYYY-MM): "+req.Span, http.StatusBadRequest)
			return
		}
		if cr != nil && cr.Writing(req.Group, month) {
			http.Error(w, "a job is reading this month right now: pause or cancel it first", http.StatusConflict)
			return
		}
		if err := st.Forget(req.Group, month, days); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"forgot": req.Span})
	})
	mux.HandleFunc("GET /api/stats", func(w http.ResponseWriter, r *http.Request) {
		if cr == nil {
			writeJSON(w, Stats{At: time.Now().UnixMilli()})
			return
		}
		writeJSON(w, cr.Stats())
	})
	mux.HandleFunc("GET /api/groups", func(w http.ResponseWriter, r *http.Request) {
		if cr == nil {
			writeJSON(w, GroupList{})
			return
		}
		writeJSON(w, cr.LargestGroups(r.Context(), cacheDir, 50))
	})
	mux.HandleFunc("GET /api/ping", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, PingAnswer) })
	mux.HandleFunc("POST /api/quit", func(w http.ResponseWriter, r *http.Request) {
		if quit == nil {
			http.Error(w, "not here", http.StatusNotFound)
			return
		}
		writeJSON(w, true)
		go func() { time.Sleep(200 * time.Millisecond); quit() }()
	})
	mux.HandleFunc("POST /api/connections", func(w http.ResponseWriter, r *http.Request) {
		var v struct{ N int }
		if cr == nil || json.NewDecoder(io.LimitReader(r.Body, 256)).Decode(&v) != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		writeJSON(w, cr.SetConnections(v.N))
	})
	return localOnly(mux)
}

// PingAnswer is what /api/ping says: a program on the port is this index.
const PingAnswer = "nzblnk-turbo index"

// Running returns the address of an index already running for this cache ("" if none): its
// address is in the file urlFile while it runs.
func Running(urlFile string) string {
	b, err := os.ReadFile(urlFile)
	if err != nil {
		return ""
	}
	url := strings.TrimSpace(string(b))
	if !strings.HasPrefix(url, "http://127.0.0.1:") {
		return ""
	}
	c := http.Client{Timeout: 2 * time.Second}
	r, err := c.Get(url + "api/ping")
	if err != nil {
		return ""
	}
	defer r.Body.Close()
	var s string
	if r.StatusCode != http.StatusOK || json.NewDecoder(r.Body).Decode(&s) != nil || s != PingAnswer {
		return ""
	}
	return url
}

// Serve runs the page on 127.0.0.1 (port 0 = any free one) until ctx ends; ready gets the
// address once it listens.
func Serve(ctx context.Context, port int, h http.Handler, ready func(url string)) error {
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	if ready != nil {
		// the page is answered while ready opens the browser (which may take long)
		go ready("http://" + ln.Addr().String() + "/")
	}
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// forgetSpan: the month and its day bits of "YYYY-MM-DD" or "YYYY-MM" (all days).
func forgetSpan(span string) (string, uint64, bool) {
	if t, err := time.Parse("2006-01-02", span); err == nil {
		return span[:7], 1 << (t.Day() - 1), true
	}
	if _, err := time.Parse("2006-01", span); err == nil {
		return span, 1<<31 - 1, true
	}
	return "", 0, false
}
