package search

import (
	"math/rand"
	"sort"
	"testing"
	"time"
)

// TestBracketSorted: the bracket from the sorted index is the one of the plain scan (the
// first known article by number dated at or after t), also with dates out of order.
func TestBracketSorted(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	plain := func(d *dateSearch, t time.Time) (int, int) {
		keys := make([]int, 0, len(d.known))
		for n := range d.known {
			keys = append(keys, n)
		}
		sort.Ints(keys)
		lo, hi := d.first, d.last
		for _, n := range keys {
			if !d.known[n].Before(t) {
				return lo, n
			}
			lo = n
		}
		return lo, hi
	}
	for round := 0; round < 300; round++ {
		d := &dateSearch{first: 1, last: 1_000_000, known: map[int]time.Time{}, noDate: map[int]bool{}}
		for i := 0; i < rng.Intn(60); i++ {
			n := 1 + rng.Intn(999_999)
			d.known[n] = base.Add(time.Duration(n) * time.Second)
			if rng.Intn(8) == 0 { // a repost or a wrong clock
				d.known[n] = base.Add(time.Duration(rng.Intn(1_000_000)) * time.Second)
			}
			d.stale = true
			if rng.Intn(5) == 0 { // a later change must be seen
				for k := 0; k < 20; k++ {
					tt := base.Add(time.Duration(rng.Intn(1_100_000)) * time.Second)
					lo, hi := d.bracket(tt)
					if plo, phi := plain(d, tt); lo != plo || hi != phi {
						t.Fatalf("round %d: %v: sorted %d-%d, plain %d-%d", round, tt, lo, hi, plo, phi)
					}
				}
			}
		}
		for k := 0; k < 50; k++ {
			tt := base.Add(time.Duration(rng.Intn(1_100_000)) * time.Second)
			lo, hi := d.bracket(tt)
			if plo, phi := plain(d, tt); lo != plo || hi != phi {
				t.Fatalf("round %d: %v: sorted %d-%d, plain %d-%d", round, tt, lo, hi, plo, phi)
			}
		}
	}
}
