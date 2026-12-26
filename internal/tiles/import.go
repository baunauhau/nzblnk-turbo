package tiles

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/search"
)

// ImportSource marks shards made from the local header index.
const ImportSource = "import"

// maxSlack: names whose time is less sure than this are not imported.
const maxSlack = 31 * 24 * time.Hour

// exactSlack: names dated at least this well go into their own shard.
const exactSlack = 24 * time.Hour

// ImportReport says what an import found.
type ImportReport struct {
	Servers, Groups int
	Names           int // imported
	Undated         int // not imported: no date points near them
	Shards          int
}

// datePoints are a group's date points, by article.
type datePoints []search.DatePoint

// at dates an article by the points around it; slack is half the time between them.
func (p datePoints) at(article int) (t time.Time, slack time.Duration, ok bool) {
	i := sort.Search(len(p), func(i int) bool { return p[i].Article >= article })
	if i < len(p) && p[i].Article == article {
		return p[i].Date, 0, true
	}
	if i == 0 || i == len(p) {
		return time.Time{}, 0, false
	}
	a, b := p[i-1], p[i]
	span := b.Date.Sub(a.Date)
	if span < 0 {
		return time.Time{}, 0, false
	}
	frac := float64(article-a.Article) / float64(b.Article-a.Article)
	return a.Date.Add(time.Duration(frac * float64(span))), span / 2, true
}

// ImportCache turns the header index and date points of nzblnk-turbo's cache (cacheDir with
// headers/ and dates/) into shards. An earlier import is replaced.
func ImportCache(cacheDir string, st *Store) (ImportReport, error) {
	var rep ImportReport
	servers, err := os.ReadDir(filepath.Join(cacheDir, "headers"))
	if err != nil {
		if os.IsNotExist(err) {
			return rep, nil
		}
		return rep, err
	}
	type key struct {
		group, month string
		exact        bool
	}
	tiles := map[key]*Shard{}
	groups := map[string]bool{}
	for _, sv := range servers {
		if !sv.IsDir() {
			continue
		}
		rep.Servers++
		dc := index.NewDateCache(filepath.Join(cacheDir, "dates"), sv.Name())
		err := index.Entries(filepath.Join(cacheDir, "headers", sv.Name()), func(group string, es []index.Entry) {
			group = strings.ToLower(group)
			pts := datePoints(dc.Points(group))
			sort.Slice(pts, func(i, j int) bool { return pts[i].Article < pts[j].Article })
			for _, e := range es {
				t, slack, ok := pts.at(e.Article)
				if !ok || slack > maxSlack {
					rep.Undated++
					continue
				}
				t = t.UTC()
				month := MonthOf(t)
				start, _ := MonthStart(month)
				k := key{group, month, slack <= exactSlack}
				sh := tiles[k]
				if sh == nil {
					sh = &Shard{Header: Header{Group: group, Month: month, HashBits: index.HashBits, Source: ImportSource}}
					tiles[k] = sh
				}
				sh.SlackHours = max(sh.SlackHours, slack.Hours())
				sh.Records = append(sh.Records, Record{Hash: e.Hash, Minute: uint16(t.Sub(start) / time.Minute)})
				rep.Names++
				groups[group] = true
			}
		})
		if err != nil {
			return rep, err
		}
	}
	st.RemoveOld()
	if _, err := st.RemoveSource(ImportSource); err != nil {
		return rep, err
	}
	for _, sh := range tiles {
		if _, err := st.Put(*sh); err != nil {
			return rep, err
		}
		rep.Shards++
	}
	rep.Groups = len(groups)
	return rep, nil
}
