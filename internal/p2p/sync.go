package p2p

import (
	"strings"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/tiles"
)

// FetchReport says what Fetch took over.
type FetchReport struct {
	Tiles, Days, Names int
}

// Fetch takes over from the other side the read days of the groups (all if none) that st
// does not have yet.
func Fetch(c *Peer, st *tiles.Store, groups ...string) (FetchReport, error) {
	var rep FetchReport
	theirs, err := c.Have(groups...)
	if err != nil {
		return rep, err
	}
	mine, err := st.Shared(groups...)
	if err != nil {
		return rep, err
	}
	have := map[[2]string]uint64{}
	for _, h := range mine {
		have[[2]string{h.Group, h.Month}] = h.Days
	}
	for _, h := range theirs {
		want := h.Days &^ have[[2]string{h.Group, h.Month}]
		if want == 0 {
			continue
		}
		days, recs, err := c.Get(h.Group, h.Month, want)
		if err != nil {
			return rep, err
		}
		if days == 0 {
			continue
		}
		n, err := st.PutPeer(h.Group, h.Month, days, recs)
		if err != nil {
			return rep, err
		}
		rep.Tiles++
		rep.Days += tiles.DayCount(days)
		rep.Names += n
	}
	return rep, nil
}

// Search asks the other side where the names of header were seen in the groups, by the
// 16-bit prefixes of their hashes only; the hashes are compared here. No date is needed:
// every month the other side has is searched.
func Search(c *Peer, header string, groups []string) ([]tiles.Hit, error) {
	var gs []string
	for _, g := range groups {
		gs = append(gs, strings.ToLower(g))
	}
	want := map[uint64]bool{}
	prefixes := map[uint16]bool{}
	for _, h := range index.NameHashes(header) {
		want[h] = true
		prefixes[uint16(h>>48)] = true
	}
	seen := map[tiles.Hit]bool{}
	var out []tiles.Hit
	for p := range prefixes {
		hits, err := c.Find(gs, p)
		if err != nil {
			return out, err
		}
		for _, h := range hits {
			ok := false
			for w := range want {
				if tiles.Mask(w, h.HashBits) == h.Hash {
					ok = true
					break
				}
			}
			start, err := tiles.MonthStart(h.Month)
			if !ok || err != nil {
				continue
			}
			hit := tiles.Hit{Group: h.Group, Time: start.Add(time.Duration(h.Minute) * time.Minute),
				SlackHours: h.SlackHours, HashBits: h.HashBits}
			if !seen[hit] {
				seen[hit] = true
				out = append(out, hit)
			}
		}
	}
	return out, nil
}
