package index

// Same numbering: two host names of one provider (e.g. one in Europe and one in America)
// can share one spool and so the same article numbers: the date points of one are valid
// for the other, those of another provider never. Such pairs are kept in
// <dir>/same-numbering.txt ("a b why" per line, the folder names of the two servers), found
// from their points (Compare), from the article ranges both give for a group (the index
// checks that when it reads from both), or set in the configuration (dates_as).

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/search"
)

// SameFile is the file of the pairs in the date folder.
const SameFile = "same-numbering.txt"

// Folder is the folder name of a server's date points.
func Folder(server string) string { return unsafeName.ReplaceAllString(strings.ToLower(server), "_") }

var sameMu sync.Mutex

// Same returns, per folder, the other folders with the same numbering (pairs taken both
// ways and through each other).
func Same(dir string) map[string][]string {
	direct := map[string][]string{}
	f, err := os.Open(filepath.Join(dir, SameFile))
	if err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			fs := strings.Fields(sc.Text())
			if len(fs) >= 2 && !strings.HasPrefix(fs[0], "#") && fs[0] != fs[1] {
				a, b := Folder(fs[0]), Folder(fs[1])
				direct[a] = append(direct[a], b)
				direct[b] = append(direct[b], a)
			}
		}
		f.Close()
	}
	out := map[string][]string{}
	for start := range direct {
		seen := map[string]bool{start: true}
		todo := []string{start}
		for len(todo) > 0 {
			x := todo[0]
			todo = todo[1:]
			for _, y := range direct[x] {
				if !seen[y] {
					seen[y] = true
					out[start] = append(out[start], y)
					todo = append(todo, y)
				}
			}
		}
		sort.Strings(out[start])
	}
	return out
}

// AddSame records that a and b count alike (why: how it was found); false if known.
func AddSame(dir, a, b, why string) (bool, error) {
	a, b = Folder(a), Folder(b)
	if a == b {
		return false, nil
	}
	sameMu.Lock()
	defer sameMu.Unlock()
	for _, x := range Same(dir)[a] {
		if x == b {
			return false, nil
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, err
	}
	f, err := os.OpenFile(filepath.Join(dir, SameFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return false, err
	}
	defer f.Close()
	_, err = fmt.Fprintf(f, "%s %s %s\n", a, b, strings.ReplaceAll(why, "\n", " "))
	return err == nil, err
}

// Verdict of Compare.
type Verdict int

const (
	Undecided Verdict = iota
	SameNumbering
	Different
)

func (v Verdict) String() string {
	return [...]string{"undecided", "same numbering", "different"}[v]
}

// The limits of Compare: per group the median distance in time between a point of one and
// the date of the other at the same article number (measured 2026-12-28: one provider's
// two hosts 18 minutes, from the noise of the 3-hour points; another provider 6 hours to
// 98 days); a group counts with at least compareMin such pairs, a verdict needs compareAll
// pairs in all and compareGroups groups alike. (One group is not enough: two providers can
// number an old small group alike, taken over from a common feed, and the others not;
// seen 2027-01-01, one group alike, the others without overlapping points.)
const (
	sameMinutes      = 60
	differentMinutes = 240
	compareMin       = 20
	compareAll       = 100
	compareGroups    = 2
)

// Compare tells from the date points of two folders whether they count alike; n is the
// number of points compared.
func Compare(dir, a, b string) (v Verdict, n int) {
	ca, cb := NewDateCache(dir, a), NewDateCache(dir, b)
	files, _ := filepath.Glob(filepath.Join(dir, Folder(a), "*.txt"))
	same, diff := 0, 0
	for _, f := range files {
		g := strings.TrimSuffix(filepath.Base(f), ".txt")
		pa, pb := ca.Points(g), cb.Points(g)
		if len(pa) < 2 || len(pb) == 0 {
			continue
		}
		m, k := offsetMinutes(pa, pb)
		if k < compareMin {
			continue
		}
		n += k
		switch {
		case m <= sameMinutes:
			same++
		case m >= differentMinutes:
			diff++
		}
	}
	switch {
	case diff > 0:
		return Different, n
	case same >= compareGroups && n >= compareAll:
		return SameNumbering, n
	}
	return Undecided, n
}

// offsetMinutes: the median distance in minutes between the dates of b's points and a's
// date at the same article number (interpolated between points at most 6 hours apart).
func offsetMinutes(a, b []search.DatePoint) (median float64, n int) {
	sort.Slice(a, func(i, j int) bool { return a[i].Article < a[j].Article })
	var ds []float64
	for _, p := range b {
		i := sort.Search(len(a), func(i int) bool { return a[i].Article >= p.Article })
		if i == 0 || i >= len(a) {
			continue
		}
		lo, hi := a[i-1], a[i]
		span := hi.Date.Sub(lo.Date)
		if hi.Article == lo.Article || span < 0 || span.Hours() > 6 {
			continue
		}
		at := lo.Date.Add(time.Duration(float64(span) * float64(p.Article-lo.Article) / float64(hi.Article-lo.Article)))
		d := p.Date.Sub(at).Minutes()
		if d < 0 {
			d = -d
		}
		ds = append(ds, d)
	}
	if len(ds) == 0 {
		return 0, 0
	}
	sort.Float64s(ds)
	return ds[len(ds)/2], len(ds)
}

// DetectSame compares every two folders not known to count alike and records those that
// do; it returns them.
func DetectSame(dir string) [][2]string {
	svs, _ := os.ReadDir(dir)
	var names []string
	for _, sv := range svs {
		if sv.IsDir() && !strings.HasPrefix(sv.Name(), ".") {
			names = append(names, sv.Name())
		}
	}
	known := Same(dir)
	var found [][2]string
	for i := range names {
		for j := i + 1; j < len(names); j++ {
			a, b := names[i], names[j]
			if contains(known[a], b) {
				continue
			}
			if v, n := Compare(dir, a, b); v == SameNumbering {
				if ok, _ := AddSame(dir, a, b, fmt.Sprintf("points (%d compared)", n)); ok {
					found = append(found, [2]string{a, b})
				}
			}
		}
	}
	return found
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}
