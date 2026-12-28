package index

// Date cache: article number -> date per server and group, one point per SlotHours hours
// (measured on day links: 8 points a day instead of one shorten the lookup from 2.6 to
// 2.0 s in the median and save a third of its probes), kept between
// searches so the date lookup can start next to the dates in the link instead of galloping
// in from the newest article. The search checks every point it uses again, so stale or
// wrong entries cost time, never a wrong result. Nothing is deleted automatically.
//
// File: <dir>/<server>/<group>.txt, one "article unixtime" per line, sorted by article
// (a plain text format), after a first line
//
//	# datecache v1 server=<folder> group=<group> first=<low> last=<high> updated=<unixtime>
//
// (first and last: the group's article range when it was last used; lines starting with #
// are skipped by readers that do not know them, also by versions before this line). The
// same content as the date cache of the nzb-monkey-go fork of luni, whose header
// "# nzb-monkey-go datecache v1 first= last=" is read too.

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/search"
)

// DateCache is a search.DateCache in files. It is safe for concurrent use, also by several
// programs at once (writes merge what another one wrote in the meantime).
type DateCache struct {
	dir    string
	mu     sync.Mutex
	groups map[string]map[int64]search.DatePoint // group -> slot -> point
	// Err, if set, gets errors writing the cache (the search goes on without it).
	Err func(error)
	// twins: the caches of servers with the same numbering, read where this one has no
	// point (written only by their own)
	twins []*DateCache
	// meta: the article range of a group when it was last used (Range), per group
	meta map[string]rangeMeta
}

// rangeMeta: a group's article range as the header line keeps it (zero = not known).
type rangeMeta struct{ first, last int }

// merge keeps the newer range of two: the one with the higher last article.
func (m rangeMeta) merge(o rangeMeta) rangeMeta {
	if o.last > m.last {
		return o
	}
	return m
}

// renumbered: a group's last article now is more than a tenth below the one its points
// were kept for: the server numbered the group anew, its old points are of no use. (Only
// the last article counts: the first one differs between hosts of one spool that keep
// articles for different times, and moves on as articles expire.)
func renumbered(m rangeMeta, last int) bool {
	return m.last > 0 && last > 0 && last < m.last-m.last/10
}

// Range tells the cache a group's article range now (from GROUP); a group numbered anew
// (renumbered) loses its points. The search calls it before it uses the points.
func (c *DateCache) Range(group string, first, last int) {
	if last <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	days := c.load(group)
	if renumbered(c.meta[group], last) {
		clear(days)
		c.meta[group] = rangeMeta{first, last}
		if err := c.write(group, days); err != nil && c.Err != nil {
			c.Err(err)
		}
		return
	}
	c.meta[group] = c.meta[group].merge(rangeMeta{first, last})
}

// OpenDates returns the cache of a server, reading the points of the servers with the
// same numbering as well (Same); as, if set, is the server whose folder it uses instead
// (dates_as in the configuration: two host names of one spool).
func OpenDates(dir, server, as string) *DateCache {
	if as != "" {
		server = as
	}
	c := NewDateCache(dir, server)
	for _, t := range Same(dir)[Folder(server)] {
		c.twins = append(c.twins, NewDateCache(dir, t))
	}
	return c
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]`)

// NewDateCache returns the cache for a server under dir.
func NewDateCache(dir, server string) *DateCache {
	return &DateCache{
		dir:    filepath.Join(dir, unsafeName.ReplaceAllString(strings.ToLower(server), "_")),
		groups: map[string]map[int64]search.DatePoint{},
		meta:   map[string]rangeMeta{},
	}
}

func (c *DateCache) path(group string) string {
	return filepath.Join(c.dir, unsafeName.ReplaceAllString(group, "_")+".txt")
}

// SlotHours: the cache keeps one point in each slot of this many hours (UTC).
const SlotHours = 3

func slotOf(p search.DatePoint) int64 { return p.Date.Unix() / (SlotHours * 3600) }

func (c *DateCache) read(group string) (map[int64]search.DatePoint, rangeMeta) {
	days := map[int64]search.DatePoint{}
	var meta rangeMeta
	f, err := os.Open(c.path(group))
	if err != nil {
		return days, meta
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if line := sc.Text(); strings.HasPrefix(line, "#") {
			if strings.HasPrefix(line, headerPrefix) || strings.HasPrefix(line, "# nzb-monkey-go datecache v1") {
				meta = parseMeta(line)
			}
			continue
		}
		fields := strings.Fields(sc.Text())
		if len(fields) != 2 {
			continue
		}
		n, err1 := strconv.Atoi(fields[0])
		ts, err2 := strconv.ParseInt(fields[1], 10, 64)
		if err1 != nil || err2 != nil || n <= 0 {
			continue
		}
		p := search.DatePoint{Article: n, Date: time.Unix(ts, 0)}
		days[slotOf(p)] = p
	}
	return days, meta
}

// headerPrefix starts the first line of a date file (the version of the format).
const headerPrefix = "# datecache v1"

// parseMeta reads first= and last= of a header line.
func parseMeta(line string) rangeMeta {
	var m rangeMeta
	for _, f := range strings.Fields(line) {
		k, v, ok := strings.Cut(f, "=")
		if !ok {
			continue
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			continue
		}
		switch k {
		case "first":
			m.first = n
		case "last":
			m.last = n
		}
	}
	return m
}

func (c *DateCache) load(group string) map[int64]search.DatePoint {
	if days, ok := c.groups[group]; ok {
		return days
	}
	days, meta := c.read(group)
	c.groups[group] = days
	c.meta[group] = c.meta[group].merge(meta)
	return days
}

// Points returns the cached points of a group (with those of the twins in slots this one
// has none in).
func (c *DateCache) Points(group string) []search.DatePoint {
	c.mu.Lock()
	days := c.load(group)
	out := make([]search.DatePoint, 0, len(days))
	for _, p := range days {
		out = append(out, p)
	}
	var have map[int64]bool
	if len(c.twins) > 0 {
		have = make(map[int64]bool, len(days))
		for d := range days {
			have[d] = true
		}
	}
	c.mu.Unlock()
	for _, t := range c.twins {
		for _, p := range t.Points(group) {
			if d := slotOf(p); !have[d] {
				have[d] = true
				out = append(out, p)
			}
		}
	}
	return out
}

// Add keeps one point per slot (the newest observation wins: it was just checked on the
// server) and writes the file, merged with what another program may have written since.
func (c *DateCache) Add(group string, points []search.DatePoint) {
	c.mu.Lock()
	defer c.mu.Unlock()
	days := c.load(group)
	fresh, meta := c.read(group)
	for d, p := range fresh {
		if _, ok := days[d]; !ok {
			days[d] = p
		}
	}
	c.meta[group] = c.meta[group].merge(meta)
	for _, p := range points {
		if p.Article > 0 && !p.Date.IsZero() {
			days[slotOf(p)] = p
		}
	}
	if err := c.write(group, days); err != nil && c.Err != nil {
		c.Err(err)
	}
}

// AddMissing keeps the points only in slots that have none yet (points from another
// computer: those checked here stay) and returns how many it took.
func (c *DateCache) AddMissing(group string, points []search.DatePoint) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	days := c.load(group)
	fresh, meta := c.read(group)
	for d, p := range fresh {
		if _, ok := days[d]; !ok {
			days[d] = p
		}
	}
	c.meta[group] = c.meta[group].merge(meta)
	n := 0
	for _, p := range points {
		if p.Article > 0 && !p.Date.IsZero() {
			if _, ok := days[slotOf(p)]; !ok {
				days[slotOf(p)] = p
				n++
			}
		}
	}
	if n > 0 {
		if err := c.write(group, days); err != nil && c.Err != nil {
			c.Err(err)
		}
	}
	return n
}

// Servers lists the servers with points under dir (their folder names) and, per server,
// the groups and how many points each has.
func Servers(dir string) map[string]map[string]int {
	out := map[string]map[string]int{}
	svs, _ := os.ReadDir(dir)
	for _, sv := range svs {
		if !sv.IsDir() || strings.HasPrefix(sv.Name(), ".") {
			continue
		}
		files, _ := filepath.Glob(filepath.Join(dir, sv.Name(), "*.txt"))
		for _, f := range files {
			g := strings.TrimSuffix(filepath.Base(f), ".txt")
			n := 0
			if b, err := os.ReadFile(f); err == nil {
				n = strings.Count(string(b), "\n")
				if bytes.HasPrefix(b, []byte("#")) { // the header line
					n--
				}
			}
			if n > 0 {
				if out[sv.Name()] == nil {
					out[sv.Name()] = map[string]int{}
				}
				out[sv.Name()][g] = n
			}
		}
	}
	return out
}

func (c *DateCache) write(group string, days map[int64]search.DatePoint) error {
	pts := make([]search.DatePoint, 0, len(days))
	for _, p := range days {
		pts = append(pts, p)
	}
	sort.Slice(pts, func(i, j int) bool { return pts[i].Article < pts[j].Article })
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(c.dir, ".tmp-*")
	if err != nil {
		return err
	}
	w := bufio.NewWriter(tmp)
	fmt.Fprintf(w, "%s server=%s group=%s", headerPrefix, filepath.Base(c.dir), group)
	if m := c.meta[group]; m.last > 0 {
		fmt.Fprintf(w, " first=%d last=%d", m.first, m.last)
	}
	fmt.Fprintf(w, " updated=%d\n", time.Now().Unix())
	for _, p := range pts {
		fmt.Fprintf(w, "%d %d\n", p.Article, p.Date.Unix())
	}
	err = w.Flush()
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), c.path(group))
}
