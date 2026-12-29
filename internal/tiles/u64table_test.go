package tiles

import (
	"math/rand"
	"testing"
)

// TestU64table: random puts, updates and deletes agree with Go's map at every step,
// on small key sets (long runs, wrap-around at the table's end, key 0) and growing.
func TestU64table(t *testing.T) {
	for _, keys := range []uint64{8, 300, 20000} {
		rnd := rand.New(rand.NewSource(int64(keys)))
		tb, ref := newU64table[int64](0), map[uint64]int64{}
		for step := range 200_000 {
			k := rnd.Uint64() % keys
			if keys == 300 {
				k <<= 54 // keys whose home slots cluster
			}
			switch rnd.Intn(4) {
			case 0, 1:
				v, added := tb.put(k)
				_, had := ref[k]
				if added == had {
					t.Fatalf("keys %d step %d: put %d added %v, held %v", keys, step, k, added, had)
				}
				*v += int64(step)
				ref[k] += int64(step)
			case 2:
				if rnd.Intn(5000) == 0 {
					tb.reset()
					clear(ref)
					break
				}
				tb.del(k)
				delete(ref, k)
			case 3:
				v := tb.find(k)
				w, ok := ref[k]
				if (v != nil) != ok || ok && *v != w {
					t.Fatalf("keys %d step %d: find %d", keys, step, k)
				}
			}
			if tb.len() != len(ref) {
				t.Fatalf("keys %d step %d: len %d, want %d", keys, step, tb.len(), len(ref))
			}
		}
		n := 0
		tb.each(func(k uint64, v int64) {
			if w, ok := ref[k]; !ok || w != v {
				t.Fatalf("keys %d: each %d=%d, want %d %v", keys, k, v, w, ok)
			}
			n++
		})
		if n != len(ref) {
			t.Fatalf("keys %d: each gave %d, want %d", keys, n, len(ref))
		}
	}
}

func BenchmarkNameTables(b *testing.B) {
	rnd := rand.New(rand.NewSource(1))
	ks := make([]uint64, 4_000_000)
	for i := range ks {
		ks[i] = rnd.Uint64() % 3_000_000 * 0x9E3779B97F4A7C15 // names mostly seen more than once
	}
	b.Run("map", func(b *testing.B) {
		for range b.N {
			m := map[uint64]int64{}
			for _, k := range ks {
				m[k]++
			}
		}
	})
	b.Run("u64table", func(b *testing.B) {
		for range b.N {
			m := newU64table[int64](0)
			for _, k := range ks {
				v, _ := m.put(k)
				*v++
			}
		}
	})
}

// TestNamesAsBefore: the names counted with u64table give the same kept names, dates and
// single marks as the earlier counting with Go maps (written out here), on random lines.
func TestNamesAsBefore(t *testing.T) {
	rnd := rand.New(rand.NewSource(7))
	type seenOld struct {
		n     int32
		first int64
	}
	seen, kept, one := map[uint64]seenOld{}, map[uint64]int64{}, map[uint64]bool{}
	x := newNames(&progress{})
	x.window = 500
	for range 100_000 {
		hs := []uint64{rnd.Uint64() % 2000, rnd.Uint64() % 2000}
		date := int64(0)
		if rnd.Intn(5) > 0 {
			date = 1_500_000_000 + rnd.Int63n(100_000)
		}
		single := rnd.Intn(20) == 0
		x.addLocked(hs, date, single)
		for _, h := range hs { // the earlier code
			if t, ok := kept[h]; ok {
				delete(one, h)
				if date != 0 && date < t {
					kept[h] = date
				}
				continue
			}
			s := seen[h]
			s.n++
			if s.first == 0 || date < s.first {
				s.first = date
			}
			if s.n >= 2 || single {
				if s.n < 2 {
					one[h] = true
				}
				kept[h] = s.first
				delete(seen, h)
				continue
			}
			seen[h] = s
		}
		if len(seen) >= x.window {
			seen = map[uint64]seenOld{}
		}
	}
	if x.kept.len() != len(kept) || x.seen.len() != len(seen) {
		t.Fatalf("kept %d, want %d; seen %d, want %d", x.kept.len(), len(kept), x.seen.len(), len(seen))
	}
	x.kept.each(func(h uint64, k int64) {
		if want, ok := kept[h]; !ok || k>>1 != want || (k&1 != 0) != one[h] {
			t.Fatalf("name %d: date %d once %v, want %d %v (%v)", h, k>>1, k&1 != 0, want, one[h], ok)
		}
	})
}
