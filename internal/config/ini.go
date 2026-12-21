package config

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// ini is a parsed INI file: section (lower case) -> key (lower case) -> value.
type ini map[string]map[string]string

// parseINI reads "[section]" and "key = value" lines; '#' and ';' start comments, values
// may be quoted ("..." keeps '#' and ';' inside; no escapes).
func parseINI(r io.Reader) (ini, error) {
	out := ini{}
	sec := ""
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		l := strings.TrimSpace(sc.Text())
		if n == 1 {
			l = strings.TrimPrefix(l, "\ufeff") // BOM from Windows editors
		}
		if l == "" || l[0] == '#' || l[0] == ';' {
			continue
		}
		if l[0] == '[' {
			end := strings.IndexByte(l, ']')
			if end < 0 {
				return nil, fmt.Errorf("line %d: unclosed section", n)
			}
			sec = strings.ToLower(strings.TrimSpace(l[1:end]))
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			return nil, fmt.Errorf("line %d: expected key = value", n)
		}
		v = strings.TrimSpace(v)
		if strings.HasPrefix(v, `"`) {
			// up to the last quote: values are written raw (Windows paths keep their
			// backslashes, a quote inside a value stays)
			end := strings.LastIndexByte(v, '"')
			if end == 0 {
				return nil, fmt.Errorf("line %d: unclosed quote", n)
			}
			v = v[1:end]
		} else if i := strings.IndexAny(v, "#;"); i >= 0 {
			v = strings.TrimSpace(v[:i])
		}
		if out[sec] == nil {
			out[sec] = map[string]string{}
		}
		out[sec][strings.ToLower(strings.TrimSpace(k))] = v
	}
	return out, sc.Err()
}

// reader reads typed values and collects the first error.
type reader struct {
	f   ini
	err error
}

func (r *reader) str(sec, key string, dst *string) {
	if v, ok := r.f[sec][key]; ok {
		*dst = v
	}
}

func (r *reader) int(sec, key string, dst *int) {
	v, ok := r.f[sec][key]
	if !ok || v == "" {
		return
	}
	n, err := strconv.Atoi(v)
	if err != nil && r.err == nil {
		r.err = fmt.Errorf("[%s] %s: not a number: %q", sec, key, v)
	}
	if err == nil {
		*dst = n
	}
}

func (r *reader) bool(sec, key string, dst *bool) {
	v, ok := r.f[sec][key]
	if !ok || v == "" {
		return
	}
	b, err := strconv.ParseBool(strings.ToLower(v))
	if err != nil && r.err == nil {
		r.err = fmt.Errorf("[%s] %s: not true or false: %q", sec, key, v)
	}
	if err == nil {
		*dst = b
	}
}
