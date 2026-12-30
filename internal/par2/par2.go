// Package par2 reads what a direct search needs from a post's PAR2 index file: the names
// and sizes of the files it covers. A post whose subjects give no file count ([n/N]) is
// complete once those files are: the search can end there instead of reading on around
// the post.
package par2

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"strconv"
)

// File is a file a PAR2 set describes.
type File struct {
	Name string
	Size int64
}

var (
	magic        = []byte("PAR2\x00PKT")
	typeMain     = []byte("PAR 2.0\x00Main\x00\x00\x00\x00")
	typeFileDesc = []byte("PAR 2.0\x00FileDesc")
)

// ErrNoSet: the data holds no main packet, or fewer file descriptions than it names.
var ErrNoSet = errors.New("par2: no complete file list")

// Files returns the files of the PAR2 set in data (packets in any order; others are
// skipped). It is an error when the main packet is missing or names more files than are
// described: the list would not be whole.
func Files(data []byte) ([]File, error) {
	var files []File
	want := -1
	seen := map[string]bool{}
	for len(data) >= 64 {
		i := bytes.Index(data, magic)
		if i < 0 {
			break
		}
		data = data[i:]
		if len(data) < 64 {
			break
		}
		n := binary.LittleEndian.Uint64(data[8:16])
		if n < 64 || n%4 != 0 || n > uint64(len(data)) {
			data = data[8:] // not a packet, or cut off: look further
			continue
		}
		typ, body := data[48:64], data[64:n]
		switch {
		case bytes.Equal(typ, typeMain) && len(body) >= 12:
			ids := (len(body) - 12) / 16 // recovery set and non-recovery set
			want = ids
		case bytes.Equal(typ, typeFileDesc) && len(body) >= 56:
			id := string(body[:16])
			if !seen[id] {
				seen[id] = true
				name := string(bytes.TrimRight(body[56:], "\x00"))
				files = append(files, File{Name: name, Size: int64(binary.LittleEndian.Uint64(body[48:56]))})
			}
		}
		data = data[n:]
	}
	if want < 0 || len(files) < want {
		return files, ErrNoSet
	}
	return files, nil
}

// ErrNotYEnc: the lines hold no yEnc part.
var ErrNotYEnc = errors.New("par2: no yEnc data")

// YEnc decodes the yEnc part in an article's body lines: its data and where it begins in
// the file (0 for a single part). The CRC of the part is checked when given.
func YEnc(lines [][]byte) (data []byte, begin int64, err error) {
	in := false
	for _, l := range lines {
		switch {
		case bytes.HasPrefix(l, []byte("=ybegin ")):
			in = true
		case in && bytes.HasPrefix(l, []byte("=ypart ")):
			if v, ok := field(l, "begin"); ok {
				begin = v - 1
			}
		case in && bytes.HasPrefix(l, []byte("=yend")):
			if v, ok := hexField(l, "pcrc32"); ok && crc32.ChecksumIEEE(data) != v {
				return nil, 0, errors.New("par2: yEnc part does not match its CRC")
			} else if !ok {
				if v, ok := hexField(l, "crc32"); ok && begin == 0 && crc32.ChecksumIEEE(data) != v {
					return nil, 0, errors.New("par2: yEnc data does not match its CRC")
				}
			}
			return data, begin, nil
		case in:
			esc := false
			for _, b := range l {
				switch {
				case esc:
					data = append(data, b-64-42)
					esc = false
				case b == '=':
					esc = true
				default:
					data = append(data, b-42)
				}
			}
		}
	}
	if !in {
		return nil, 0, ErrNotYEnc
	}
	return data, begin, errors.New("par2: yEnc part without its end")
}

// field reads " name=123" from a yEnc header line.
func field(l []byte, name string) (int64, bool) {
	s, ok := rawField(l, name)
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseInt(s, 10, 64)
	return v, err == nil
}

func hexField(l []byte, name string) (uint32, bool) {
	s, ok := rawField(l, name)
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseUint(s, 16, 32)
	return uint32(v), err == nil
}

func rawField(l []byte, name string) (string, bool) {
	for _, f := range bytes.Fields(l) {
		if k, v, ok := bytes.Cut(f, []byte("=")); ok && string(k) == name {
			return string(v), true
		}
	}
	return "", false
}
