package tiles

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math/bits"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
)

// Store keeps shards in files: <dir>/<group>/<YYYY-MM>/<id>.tile.
type Store struct{ dir string }

// NewStore returns the store in dir.
func NewStore(dir string) *Store { return &Store{dir: dir} }

const ext = ".tile"

var safeGroup = regexp.MustCompile(`^[a-z0-9][a-z0-9._+-]*$`)

func (s *Store) tileDir(group, month string) (string, error) {
	if !safeGroup.MatchString(group) {
		return "", errors.New("tiles: bad group name")
	}
	if _, err := MonthStart(month); err != nil {
		return "", errors.New("tiles: bad month")
	}
	return filepath.Join(s.dir, group, month), nil
}

// Put stores a shard and returns its id.
func (s *Store) Put(sh Shard) (string, error) {
	if sh.Created == "" {
		sh.Created = time.Now().UTC().Format(time.RFC3339)
	}
	data, err := Encode(sh)
	if err != nil {
		return "", err
	}
	dir, err := s.tileDir(sh.Group, sh.Month)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	id := ID(data)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return "", err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return "", err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	return id, os.Rename(tmp.Name(), filepath.Join(dir, id[:24]+ext))
}

// shardFile is a shard on disk, header read, records not loaded.
type shardFile struct {
	path   string
	header Header
	body   int64 // offset of the first record
	n      int   // records
	size   int64
}

func readHeader(path string) (shardFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return shardFile{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return shardFile{}, err
	}
	r := bufio.NewReader(f)
	m, err := r.ReadString('\n')
	if err != nil || m != magic {
		return shardFile{}, errors.New("tiles: not a tile: " + path)
	}
	line, err := r.ReadBytes('\n')
	if err != nil {
		return shardFile{}, errors.New("tiles: no header: " + path)
	}
	sf := shardFile{path: path, body: int64(len(magic) + len(line)), size: fi.Size()}
	if err := json.Unmarshal(bytes.TrimSpace(line), &sf.header); err != nil {
		return shardFile{}, err
	}
	sf.n = int((fi.Size() - sf.body) / recordLen)
	return sf, nil
}

// shards lists the shards of every tile (group "" = all groups).
func (s *Store) shards(group string) ([]shardFile, error) {
	pattern := filepath.Join(s.dir, "*", "*", "*"+ext)
	if group != "" {
		pattern = filepath.Join(s.dir, group, "*", "*"+ext)
	}
	paths, err := filepath.Glob(pattern)
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)
	var out []shardFile
	for _, p := range paths {
		sf, err := readHeader(p)
		if err != nil {
			continue // a broken file costs its names, not the lookup
		}
		out = append(out, sf)
	}
	return out, nil
}

// Compact puts the 64-bit shards of a tile together that are alike: the same source and
// about the same slack (a crawl writes one per day, every search one).
func (s *Store) Compact(group, month string) error {
	sfs, err := s.shards(group)
	if err != nil {
		return err
	}
	type key struct {
		source string
		class  int
	}
	class := func(h float64) int {
		switch {
		case h <= 1:
			return 0
		case h <= 24:
			return 1
		}
		return 2
	}
	alike := map[key][]shardFile{}
	for _, sf := range sfs {
		if sf.header.Month == month && sf.header.HashBits == MaxHashBits && !emptyMark(sf) {
			k := key{sf.header.Source, class(sf.header.SlackHours)}
			alike[k] = append(alike[k], sf)
		}
	}
	for k, parts := range alike {
		if len(parts) < 2 {
			continue
		}
		all := Shard{Header: Header{Group: group, Month: month, HashBits: MaxHashBits, Source: k.source}}
		ok := true
		for _, sf := range parts {
			data, err := os.ReadFile(sf.path)
			if err != nil {
				ok = false
				break
			}
			sh, err := Decode(data)
			if err != nil {
				ok = false
				break
			}
			all.Days |= sh.Days
			all.Articles += sh.Articles
			all.SlackHours = max(all.SlackHours, sh.SlackHours)
			all.Records = append(all.Records, sh.Records...)
		}
		if !ok {
			continue
		}
		id, err := s.Put(all)
		if err != nil {
			return err
		}
		for _, sf := range parts {
			if filepath.Base(sf.path) != id[:24]+ext {
				os.Remove(sf.path)
			}
		}
	}
	return nil
}

// RemoveOld deletes shards of an earlier format (they cannot be read any more).
func (s *Store) RemoveOld() (int, error) {
	paths, err := filepath.Glob(filepath.Join(s.dir, "*", "*", "*"+ext))
	if err != nil {
		return 0, err
	}
	n := 0
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		head := make([]byte, len(magic))
		_, err = io.ReadFull(f, head)
		f.Close()
		if err == nil && strings.HasPrefix(string(head), magicAny) && string(head) != magic {
			if os.Remove(p) == nil {
				n++
			}
		}
	}
	return n, nil
}

// RemoveSource deletes the shards of a source (e.g. an earlier import) in all tiles.
func (s *Store) RemoveSource(source string) (int, error) {
	sfs, err := s.shards("")
	if err != nil {
		return 0, err
	}
	n := 0
	for _, sf := range sfs {
		if sf.header.Source == source {
			if err := os.Remove(sf.path); err != nil {
				return n, err
			}
			n++
		}
	}
	return n, nil
}

// TileInfo sums up the shards of one tile.
type TileInfo struct {
	Group, Month string
	Shards       int
	Records      int
	Bytes        int64
	Days         uint64 // days read by any shard
	PeerDays     uint64 // of them, days taken from another computer (PeerSource)
	EmptyDays    uint64 // of them, days read where the server had nothing (empty marks only)
	NameDays     uint64 // days with names from shards of unknown extent (searches, imports)
	Imported     bool   // has shards of unknown extent
	SlackHours   float64
	// Crawled: articles read by crawls and the names they kept (for the names per article)
	Crawled, CrawledNames int64
}

// nameDaysCache: the days with names of a shard file, by path, size and time (Tiles runs
// for every view; shards of searches are small, but there are many).
var nameDaysCache sync.Map

type nameDaysKey struct {
	path      string
	size, mod int64
}

// nameDays: bit d-1 = a name of the shard on day d of its month (UTC).
func nameDays(sf shardFile) uint64 {
	fi, err := os.Stat(sf.path)
	if err != nil {
		return 0
	}
	k := nameDaysKey{sf.path, fi.Size(), fi.ModTime().UnixNano()}
	if v, ok := nameDaysCache.Load(k); ok {
		return v.(uint64)
	}
	data, err := os.ReadFile(sf.path)
	if err != nil {
		return 0
	}
	sh, err := Decode(data)
	if err != nil {
		return 0
	}
	var days uint64
	for _, r := range sh.Records {
		if d := int(r.Minute) / (24 * 60); d < 31 {
			days |= 1 << d
		}
	}
	nameDaysCache.Store(k, days)
	return days
}

// Tiles sums up every tile, by group and month.
func (s *Store) Tiles() ([]TileInfo, error) {
	sfs, err := s.shards("")
	if err != nil {
		return nil, err
	}
	m := map[[2]string]*TileInfo{}
	empty, full := map[[2]string]uint64{}, map[[2]string]uint64{}
	var keys [][2]string
	for _, sf := range sfs {
		k := [2]string{sf.header.Group, sf.header.Month}
		t := m[k]
		if t == nil {
			t = &TileInfo{Group: k[0], Month: k[1]}
			m[k] = t
			keys = append(keys, k)
		}
		t.Shards++
		t.Records += sf.n
		t.Bytes += sf.size
		t.Days |= sf.header.Days
		if sf.header.Source == PeerSource {
			t.PeerDays |= sf.header.Days
		}
		if emptyMark(sf) {
			empty[k] |= sf.header.Days
		} else {
			full[k] |= sf.header.Days
		}
		t.Imported = t.Imported || sf.header.Days == 0
		if sf.header.Days == 0 {
			t.NameDays |= nameDays(sf)
		}
		t.SlackHours = max(t.SlackHours, sf.header.SlackHours)
		if sf.header.Source == CrawlSource && sf.header.Articles > 0 {
			t.Crawled += sf.header.Articles
			t.CrawledNames += int64(sf.n)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i][0] != keys[j][0] {
			return keys[i][0] < keys[j][0]
		}
		return keys[i][1] < keys[j][1]
	})
	out := make([]TileInfo, len(keys))
	for i, k := range keys {
		out[i] = *m[k]
		out[i].EmptyDays = empty[k] &^ full[k]
	}
	return out, nil
}

// emptyMark: a shard that marks days read where the server had no article (no names,
// no articles). Compact leaves them apart, so the days stay told apart. Only a read knows
// that: days copied from another index carry no article count, and a batch of them can
// have no name kept although the days had articles (a small group of obfuscated posts).
func emptyMark(sf shardFile) bool {
	return sf.header.Days != 0 && sf.header.Articles == 0 && sf.n == 0 && sf.header.Source != PeerSource
}

// Hit is where and when a name of a header was seen.
type Hit struct {
	Group      string
	Time       time.Time
	SlackHours float64 // the time may be off by this much
	HashBits   int     // a hit on fewer bits is more often wrong
}

// Lookup returns where the names of a header were seen, in all groups (or only in the
// given ones), oldest first.
func (s *Store) Lookup(header string, groups ...string) ([]Hit, error) {
	hashes := index.NameHashes(header)
	if len(hashes) == 0 {
		return nil, nil
	}
	var sfs []shardFile
	if len(groups) == 0 {
		all, err := s.shards("")
		if err != nil {
			return nil, err
		}
		sfs = all
	}
	for _, g := range groups {
		some, err := s.shards(strings.ToLower(g))
		if err != nil {
			return nil, err
		}
		sfs = append(sfs, some...)
	}
	seen := map[Hit]bool{}
	var out []Hit
	for _, sf := range sfs {
		start, err := MonthStart(sf.header.Month)
		if err != nil {
			continue
		}
		for _, h := range hashes {
			minutes, err := sf.find(h)
			if err != nil {
				break
			}
			for _, m := range minutes {
				hit := Hit{Group: sf.header.Group, Time: start.Add(time.Duration(m) * time.Minute),
					SlackHours: sf.header.SlackHours, HashBits: sf.header.HashBits}
				if !seen[hit] {
					seen[hit] = true
					out = append(out, hit)
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time.Before(out[j].Time) })
	return out, nil
}

// find searches the shard file for a hash without loading it.
func (sf shardFile) find(h uint64) ([]uint16, error) {
	f, err := os.Open(sf.path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h = Mask(h, sf.header.HashBits)
	var rec [recordLen]byte
	at := func(i int) (uint64, uint16, error) {
		if _, err := f.ReadAt(rec[:], sf.body+int64(i)*recordLen); err != nil && !errors.Is(err, io.EOF) {
			return 0, 0, err
		}
		return binary.BigEndian.Uint64(rec[:8]), binary.BigEndian.Uint16(rec[8:]), nil
	}
	var ferr error
	i := sort.Search(sf.n, func(i int) bool {
		k, _, err := at(i)
		if err != nil {
			ferr = err
			return true
		}
		return k >= h
	})
	if ferr != nil {
		return nil, ferr
	}
	var out []uint16
	for ; i < sf.n; i++ {
		k, m, err := at(i)
		if err != nil {
			return out, err
		}
		if k != h {
			break
		}
		out = append(out, m)
	}
	return out, nil
}

// Hashes returns the name hashes of the group's shards in the months.
func (s *Store) Hashes(group string, months ...string) (map[uint64]bool, error) {
	sfs, err := s.shards(strings.ToLower(group))
	if err != nil {
		return nil, err
	}
	out := map[uint64]bool{}
	for _, sf := range sfs {
		if !slices.Contains(months, sf.header.Month) {
			continue
		}
		data, err := os.ReadFile(sf.path)
		if err != nil {
			return nil, err
		}
		sh, err := Decode(data)
		if err != nil {
			continue
		}
		for _, r := range sh.Records {
			out[r.Hash] = true
		}
	}
	return out, nil
}

// DropDays removes what reads of the days (bit d-1 = day d) of the month put in the index:
// their records and their marks (before the days are read again). A shard of those days
// only goes whole; one that keeps other days loses their records, and its articles shrink
// by the share of the days removed.
func (s *Store) DropDays(group, month string, days uint64) error {
	return s.dropDays(group, month, days, CrawlSource)
}

// Forget removes what reads and the network put in for the days of the month (bit d-1 =
// day d), as DropDays: the days are as if never read. The names from searches stay (they
// mark no days).
func (s *Store) Forget(group, month string, days uint64) error {
	return s.dropDays(group, month, days, CrawlSource, PeerSource)
}

func (s *Store) dropDays(group, month string, days uint64, sources ...string) error {
	sfs, err := s.shards(strings.ToLower(group))
	if err != nil {
		return err
	}
	for _, sf := range sfs {
		if sf.header.Month != month || !slices.Contains(sources, sf.header.Source) || sf.header.Days&days == 0 {
			continue
		}
		data, err := os.ReadFile(sf.path)
		if err != nil {
			return err
		}
		sh, err := Decode(data)
		if err != nil {
			return err
		}
		left := sh.Days &^ days
		var keep []Record
		for _, r := range sh.Records {
			if d := int(r.Minute) / 1440; d >= 64 || days&(1<<d) == 0 {
				keep = append(keep, r)
			}
		}
		if left != 0 {
			sh.Articles = sh.Articles * int64(bits.OnesCount64(left)) / int64(bits.OnesCount64(sh.Days))
			sh.Days, sh.Records, sh.Created = left, keep, ""
			id, err := s.Put(sh)
			if err != nil {
				return err
			}
			if filepath.Base(sf.path) == id[:24]+ext {
				continue
			}
		}
		if err := os.Remove(sf.path); err != nil {
			return err
		}
	}
	return nil
}
