// Package tiles is the pseudo-index: for the names of posts only where (group) and when
// (minute) they were seen, so the direct search can build the NZB there. It keeps no
// message-ids and no names, only hashes of the names: it answers "when was X in G?" for a
// known X and cannot be browsed.
//
// A tile is a group and a month. It is made of shards: immutable files that each hold the
// names one read of part of that month found. Shards of one tile are combined when looked
// up, so shards from different readers (and later from other users) add up.
//
// Which part of a month a shard read is told by lanes: the month is cut into cells of
// CellSeconds, and lane k holds the cells whose number is k modulo Lanes. Reading one lane
// is a 1/Lanes sample that hits every post longer than Lanes cells, uploaded in one piece;
// all Lanes lanes are the whole month. Shards imported from the local header index have no
// lanes: what they read is not known.
package tiles

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"
)

// MaxHashBits: names are kept as the top 48 bits of their 64-bit hash. With N names in all
// tiles a lookup finds a wrong name about N/2^48 times: 0.001 for 300 M names (the forum
// groups before 2026), 0.2 for 50 G names (every group). A wrong hit costs one short
// direct search that finds nothing, and the direct search checks every subject anyway.
const MaxHashBits = 48

// Lanes: a month is read in this many interleaved lanes (one lane = a 1/50 sample).
const Lanes = 50

// AllLanes has every lane set.
const AllLanes = uint64(1)<<Lanes - 1

// Record is one name seen in a month: the top bits of its hash (Shard.HashBits are valid)
// and the minute of the month it was seen at.
type Record struct {
	Hash   uint64
	Minute uint16
}

// Header describes a shard.
type Header struct {
	Group string `json:"group"`
	Month string `json:"month"` // YYYY-MM
	// HashBits: how many top bits of the hashes are valid (32 from the header index, else 48)
	HashBits int `json:"hash_bits"`
	// Lanes: bit k set = lane k was read completely; 0 = not known (imported)
	Lanes       uint64 `json:"lanes"`
	CellSeconds int    `json:"cell_seconds,omitempty"`
	// Articles: about how many articles the read covered
	Articles int64 `json:"articles,omitempty"`
	// Source: "import" (local header index) or "crawl"
	Source string `json:"source"`
	// SlackHours: the minutes may be off by up to this much (dated by interpolation)
	SlackHours float64 `json:"slack_hours,omitempty"`
	Created    string  `json:"created"`
}

// Shard is a header and its records, sorted by hash.
type Shard struct {
	Header
	Records []Record
}

const (
	magic     = "NZBLNK-TILE 1\n"
	recordLen = 8 // 6 bytes hash (top 48 bits), 2 bytes minute
	monthFmt  = "2006-01"
)

// MonthStart parses YYYY-MM.
func MonthStart(m string) (time.Time, error) { return time.Parse(monthFmt, m) }

// MonthOf returns the month of t (UTC) as YYYY-MM.
func MonthOf(t time.Time) string { return t.UTC().Format(monthFmt) }

// Mask keeps the valid bits of a hash.
func Mask(h uint64, bits int) uint64 {
	if bits <= 0 || bits >= 64 {
		return h
	}
	return h &^ (uint64(1)<<(64-bits) - 1)
}

// Encode writes a shard: the magic line, the header as one JSON line, then the records.
// Records are sorted and duplicates (same hash and minute) dropped first.
func Encode(s Shard) ([]byte, error) {
	if s.HashBits <= 0 || s.HashBits > MaxHashBits {
		return nil, fmt.Errorf("tiles: hash bits %d", s.HashBits)
	}
	if _, err := MonthStart(s.Month); err != nil {
		return nil, fmt.Errorf("tiles: month %q", s.Month)
	}
	recs := append([]Record(nil), s.Records...)
	for i := range recs {
		recs[i].Hash = Mask(recs[i].Hash, s.HashBits)
	}
	sort.Slice(recs, func(i, j int) bool {
		if recs[i].Hash != recs[j].Hash {
			return recs[i].Hash < recs[j].Hash
		}
		return recs[i].Minute < recs[j].Minute
	})
	var b bytes.Buffer
	b.WriteString(magic)
	h, err := json.Marshal(s.Header)
	if err != nil {
		return nil, err
	}
	b.Write(h)
	b.WriteByte('\n')
	var rec [recordLen]byte
	for i, r := range recs {
		if i > 0 && r == recs[i-1] {
			continue
		}
		var h8 [8]byte
		binary.BigEndian.PutUint64(h8[:], r.Hash)
		copy(rec[:6], h8[:6])
		binary.BigEndian.PutUint16(rec[6:], r.Minute)
		b.Write(rec[:])
	}
	return b.Bytes(), nil
}

// Decode reads a shard written by Encode.
func Decode(data []byte) (Shard, error) {
	var s Shard
	if !bytes.HasPrefix(data, []byte(magic)) {
		return s, errors.New("tiles: not a tile")
	}
	data = data[len(magic):]
	nl := bytes.IndexByte(data, '\n')
	if nl < 0 {
		return s, errors.New("tiles: no header")
	}
	if err := json.Unmarshal(data[:nl], &s.Header); err != nil {
		return s, fmt.Errorf("tiles: header: %w", err)
	}
	body := data[nl+1:]
	if len(body)%recordLen != 0 {
		return s, errors.New("tiles: truncated")
	}
	s.Records = make([]Record, 0, len(body)/recordLen)
	for i := 0; i < len(body); i += recordLen {
		var h8 [8]byte
		copy(h8[:6], body[i:i+6])
		s.Records = append(s.Records, Record{Hash: binary.BigEndian.Uint64(h8[:]), Minute: binary.BigEndian.Uint16(body[i+6:])})
	}
	return s, nil
}

// ID is the content address of an encoded shard.
func ID(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Find returns the minutes stored for hash h (compared on the shard's valid bits).
func (s Shard) Find(h uint64) []uint16 {
	h = Mask(h, s.HashBits)
	i := sort.Search(len(s.Records), func(i int) bool { return s.Records[i].Hash >= h })
	var out []uint16
	for ; i < len(s.Records) && s.Records[i].Hash == h; i++ {
		out = append(out, s.Records[i].Minute)
	}
	return out
}

// LaneCount is the number of lanes read.
func LaneCount(l uint64) int {
	n := 0
	for ; l != 0; l &= l - 1 {
		n++
	}
	return n
}
