package tiles

import (
	"math/rand"
	"slices"
	"testing"
)

func TestMedian(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 20000; i++ {
		n := 1 + rng.Intn(60)
		xs := make([]int64, n)
		for k := range xs {
			switch i % 3 {
			case 0:
				xs[k] = rng.Int63n(5) // many equal
			case 1:
				xs[k] = int64(k) // in order
			default:
				xs[k] = rng.Int63()
			}
		}
		want := slices.Clone(xs)
		slices.Sort(want)
		if got := median(xs); got != want[n/2] {
			t.Fatalf("%v: %d, sorted %d", want, got, want[n/2])
		}
	}
}
