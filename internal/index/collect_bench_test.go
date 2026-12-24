package index

import (
	"fmt"
	"testing"
)

func benchSubjects(n int) [][]byte {
	out := make([][]byte, n)
	for i := range out {
		switch i % 3 {
		case 0:
			out[i] = []byte(fmt.Sprintf(`[%d/75] - "Some.Release.Name.%d.German.1080p.part%02d.rar" yEnc (%d/213)`, i%75, i/500, i%75, i%213))
		case 1:
			out[i] = []byte(fmt.Sprintf(`xq7hd%dk2lmz0p [%d/42] - "abcd%dxyz.vol%03d+08.par2" yEnc (%d/12)`, i/300, i%42, i/300, i%99, i%12))
		default:
			out[i] = []byte(fmt.Sprintf(`Another Post %d - File %d of 30 - yEnc (%d/150)`, i/700, i%30, i%150))
		}
	}
	return out
}

func BenchmarkSubjectKeys(b *testing.B) {
	s := benchSubjects(10_000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		subjectKeys(string(s[i%len(s)]))
	}
}
