package tiles

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"sort"
	"strings"
)

// PeerSource marks names that came from another computer.
const PeerSource = "peer"

// Have says which UTC days of a group's month are read completely.
type Have struct {
	Group string `json:"group"`
	Month string `json:"month"`
	Days  uint64 `json:"days"`
}

// shareable: the shards whose days may go to others: read by the index here, or received.
// Names a search saw stay here: their windows and times tell what was searched.
func shareable(h Header) bool {
	return (h.Source == CrawlSource || h.Source == PeerSource) && h.HashBits == MaxHashBits && h.Days != 0
}

// Shared lists the days this store can give to others (group "" = all groups), per tile.
func (s *Store) Shared(groups ...string) ([]Have, error) {
	sfs, err := s.groupShards(groups)
	if err != nil {
		return nil, err
	}
	days := map[[2]string]uint64{}
	for _, sf := range sfs {
		if shareable(sf.header) {
			k := [2]string{sf.header.Group, sf.header.Month}
			days[k] |= sf.header.Days & AllDays(sf.header.Month)
		}
	}
	out := make([]Have, 0, len(days))
	for k, d := range days {
		out = append(out, Have{Group: k[0], Month: k[1], Days: d})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Group != out[j].Group {
			return out[i].Group < out[j].Group
		}
		return out[i].Month < out[j].Month
	})
	return out, nil
}

func (s *Store) groupShards(groups []string) ([]shardFile, error) {
	if len(groups) == 0 {
		return s.shards("")
	}
	var out []shardFile
	for _, g := range groups {
		g = strings.ToLower(g)
		if !safeGroup.MatchString(g) {
			return nil, errors.New("tiles: bad group name")
		}
		some, err := s.shards(g)
		if err != nil {
			return nil, err
		}
		out = append(out, some...)
	}
	return out, nil
}

// onShareDays: the minute lies on one of the days, give or take an hour (a name counts for
// a day it was first seen on, its time may be a little before or after).
func onShareDays(minute uint16, days uint64) bool {
	for _, m := range []int{int(minute) - 60, int(minute), int(minute) + 60} {
		if m < 0 {
			continue
		}
		if d := m / (24 * 60); d < 64 && days&(1<<d) != 0 {
			return true
		}
	}
	return false
}

// DayRecords returns the names of the given days of a tile this store can give to others,
// sorted by hash, and the days among them it has.
func (s *Store) DayRecords(group, month string, days uint64) (uint64, []Record, error) {
	if _, err := s.tileDir(group, month); err != nil {
		return 0, nil, err
	}
	sfs, err := s.shards(group)
	if err != nil {
		return 0, nil, err
	}
	days &= AllDays(month)
	var have uint64
	seen := map[Record]bool{}
	var out []Record
	for _, sf := range sfs {
		if sf.header.Month != month || !shareable(sf.header) || sf.header.Days&days == 0 {
			continue
		}
		data, err := os.ReadFile(sf.path)
		if err != nil {
			return 0, nil, err
		}
		sh, err := Decode(data)
		if err != nil {
			continue
		}
		mine := sh.Days & days
		have |= mine
		for _, r := range sh.Records {
			if onShareDays(r.Minute, mine) && !seen[r] {
				seen[r] = true
				out = append(out, r)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Hash != out[j].Hash {
			return out[i].Hash < out[j].Hash
		}
		return out[i].Minute < out[j].Minute
	})
	return have, out, nil
}

// PrefixHit is a name whose hash begins with the prefix asked for.
type PrefixHit struct {
	Group      string  `json:"group"`
	Month      string  `json:"month"`
	Hash       uint64  `json:"hash"`
	HashBits   int     `json:"hash_bits"`
	Minute     uint16  `json:"minute"`
	SlackHours float64 `json:"slack_hours,omitempty"`
}

// Prefix returns the names in the groups whose hash begins with the 16 bits prefix: who
// asks with a prefix only does not tell which name it looks for (one in 65,536 names
// matches). The exact times of posts found by a search here are left out: they tell what
// was downloaded.
func (s *Store) Prefix(groups []string, prefix uint16) ([]PrefixHit, error) {
	sfs, err := s.groupShards(groups)
	if err != nil {
		return nil, err
	}
	var out []PrefixHit
	for _, sf := range sfs {
		h := sf.header
		if h.Source == SearchSource && h.SlackHours <= 0 {
			continue
		}
		recs, err := sf.prefix(prefix)
		if err != nil {
			continue
		}
		for _, r := range recs {
			out = append(out, PrefixHit{Group: h.Group, Month: h.Month, Hash: r.Hash, HashBits: h.HashBits,
				Minute: r.Minute, SlackHours: h.SlackHours})
		}
	}
	return out, nil
}

// prefix reads the records whose hash begins with the 16 bits p, without loading the file.
func (sf shardFile) prefix(p uint16) ([]Record, error) {
	f, err := os.Open(sf.path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var rec [recordLen]byte
	at := func(i int) (Record, error) {
		if _, err := f.ReadAt(rec[:], sf.body+int64(i)*recordLen); err != nil && !errors.Is(err, io.EOF) {
			return Record{}, err
		}
		return Record{Hash: binary.BigEndian.Uint64(rec[:8]), Minute: binary.BigEndian.Uint16(rec[8:])}, nil
	}
	var ferr error
	i := sort.Search(sf.n, func(i int) bool {
		r, err := at(i)
		if err != nil {
			ferr = err
			return true
		}
		return uint16(r.Hash>>48) >= p
	})
	if ferr != nil {
		return nil, ferr
	}
	var out []Record
	for ; i < sf.n; i++ {
		r, err := at(i)
		if err != nil {
			return out, err
		}
		if uint16(r.Hash>>48) != p {
			break
		}
		out = append(out, r)
	}
	return out, nil
}

// PutPeer keeps the names of whole days received from another computer. Records outside
// the days (give or take an hour) or the month are dropped. The month's shards are
// compacted at once; AddPeer leaves that to the caller.
func (s *Store) PutPeer(group, month string, days uint64, recs []Record) (int, error) {
	n, err := s.AddPeer(group, month, days, recs)
	if err != nil {
		return 0, err
	}
	return n, s.Compact(group, month)
}

// AddPeer is PutPeer without compacting: the days are a shard of their own until Compact
// runs. For many batches of one month: compacting after each would rewrite the month's
// names again every time.
func (s *Store) AddPeer(group, month string, days uint64, recs []Record) (int, error) {
	if _, err := s.tileDir(group, month); err != nil {
		return 0, err
	}
	days &= AllDays(month)
	if days == 0 {
		return 0, errors.New("tiles: no days")
	}
	limit := uint16(Days(month) * 24 * 60)
	var keep []Record
	for _, r := range recs {
		if r.Minute < limit && onShareDays(r.Minute, days) {
			keep = append(keep, r)
		}
	}
	if _, err := s.Put(Shard{Header: Header{Group: group, Month: month, HashBits: MaxHashBits, Days: days,
		Source: PeerSource}, Records: keep}); err != nil {
		return 0, err
	}
	return len(keep), nil
}
