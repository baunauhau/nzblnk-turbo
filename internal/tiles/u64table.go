package tiles

// u64table is a hash table from uint64 keys (hashes of names, already spread) to values:
// open addressing with linear probing, key and value side by side, so a lookup mostly
// touches one cache line. The index's name counting spent an eighth of its CPU in Go's
// map with two or three lookups a name; here one gives a pointer to update in place.
// Not safe for concurrent use.
type u64table[V any] struct {
	e     []u64entry[V] // key 0 = empty slot
	n     int           // keys in e
	shift uint          // 64 - log2(len(e))
	zero  bool          // key 0 is held in zv
	zv    V
}

type u64entry[V any] struct {
	k uint64
	v V
}

func newU64table[V any](hint int) *u64table[V] {
	t := &u64table[V]{}
	t.init(hint)
	return t
}

func (t *u64table[V]) init(hint int) {
	size, bits := 16, uint(4)
	for size*3/4 < hint {
		size, bits = size*2, bits+1
	}
	t.e, t.n, t.shift, t.zero = make([]u64entry[V], size), 0, 64-bits, false
	var z V
	t.zv = z
}

// reset removes all keys and keeps the table's size (growing it again from a small one
// rehashes every key many times).
func (t *u64table[V]) reset() {
	clear(t.e)
	var z V
	t.n, t.zero, t.zv = 0, false, z
}

// home: the first slot for k (Fibonacci hashing: the high bits of a product).
func (t *u64table[V]) home(k uint64) int { return int((k * 0x9E3779B97F4A7C15) >> t.shift) }

func (t *u64table[V]) len() int {
	if t.zero {
		return t.n + 1
	}
	return t.n
}

// find returns the value of k, nil if k is not held. The pointer is good until the next put.
func (t *u64table[V]) find(k uint64) *V {
	if k == 0 {
		if t.zero {
			return &t.zv
		}
		return nil
	}
	mask := len(t.e) - 1
	for i := t.home(k); ; i = (i + 1) & mask {
		switch t.e[i].k {
		case k:
			return &t.e[i].v
		case 0:
			return nil
		}
	}
}

// put returns the value of k, adding k with a zero value if it was not held (added).
// The pointer is good until the next put.
func (t *u64table[V]) put(k uint64) (v *V, added bool) {
	if k == 0 {
		added = !t.zero
		t.zero = true
		return &t.zv, added
	}
	if (t.n+1)*4 > len(t.e)*3 {
		t.grow()
	}
	mask := len(t.e) - 1
	for i := t.home(k); ; i = (i + 1) & mask {
		switch t.e[i].k {
		case k:
			return &t.e[i].v, false
		case 0:
			t.e[i].k = k
			t.n++
			return &t.e[i].v, true
		}
	}
}

func (t *u64table[V]) grow() {
	old := t.e
	t.e, t.shift = make([]u64entry[V], len(old)*2), t.shift-1
	mask := len(t.e) - 1
	for _, en := range old {
		if en.k == 0 {
			continue
		}
		i := t.home(en.k)
		for t.e[i].k != 0 {
			i = (i + 1) & mask
		}
		t.e[i] = en
	}
}

// del removes k (if held); the keys after it in its run move back, so no lookup stops early.
func (t *u64table[V]) del(k uint64) {
	var z V
	if k == 0 {
		t.zero, t.zv = false, z
		return
	}
	mask := len(t.e) - 1
	i := t.home(k)
	for t.e[i].k != k {
		if t.e[i].k == 0 {
			return
		}
		i = (i + 1) & mask
	}
	t.n--
	for j := (i + 1) & mask; ; j = (j + 1) & mask {
		if t.e[j].k == 0 {
			t.e[i] = u64entry[V]{}
			return
		}
		// the key at j may move to i if its home is not in the run between them: (i, j]
		h := t.home(t.e[j].k)
		if i <= j && (h <= i || h > j) || i > j && h <= i && h > j {
			t.e[i] = t.e[j]
			i = j
		}
	}
}

// each calls fn for every key and value, in no particular order.
func (t *u64table[V]) each(fn func(k uint64, v V)) {
	if t.zero {
		fn(0, t.zv)
	}
	for _, en := range t.e {
		if en.k != 0 {
			fn(en.k, en.v)
		}
	}
}
