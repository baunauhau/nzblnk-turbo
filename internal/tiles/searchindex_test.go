package tiles

import (
	"fmt"
	"testing"
)

// TestNameCacheKeys: the parts of a file share their names whatever follows the quoted name
// (a size after the counter), a plain subject is its own name, and an entity before the
// quotes leaves it to the counter cut, as before.
func TestNameCacheKeys(t *testing.T) {
	var c nameCache
	for _, s := range []string{
		`abc - [01/14] - "file.part01.rar" yEnc (1/50) 123456`,
		`abc - [01/14] - "file.part01.rar" yEnc (2/50) 123456`,
		`abc - [02/14] - "file.part02.rar" yEnc (7/50) 99`,
		`Ab3xQ9zK2mP7vL0`, `abcd yEnc (3/9)`, `a &quot;b&quot; - "c.rar" yEnc (1/2)`, `x&amp;y - "c.rar" (1/2)`,
	} {
		if got, want := c.hashes(s), subjectHashes(s); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%q: %v, without the cache %v", s, got, want)
		}
	}
	if len(c.m) != 5 { // the two files by their quoted names, three by their counter cut
		t.Errorf("kept %d keys: %v", len(c.m), c.m)
	}
}
