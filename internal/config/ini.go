package config

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// ini is a parsed INI file: section (lower case) -> key (lower case) -> value.
type ini map[string]map[string]string

// parseINI reads "[section]" and "key = value" lines; '#' and ';' start comments, values
// may be quoted ("..." keeps '#' and ';' inside; no escapes).
func parseINI(r io.Reader) (ini, error) {
	out, _, err := parseINIOrder(r)
	return out, err
}

// parseINIOrder is parseINI that also returns the sections in the order of the file.
func parseINIOrder(r io.Reader) (ini, []string, error) {
	out, order, _, err := parseINIKeys(r)
	return out, order, err
}

// parseINIKeys is parseINIOrder that also returns the keys of each section in the order
// of the file, as written (not lower case; a key given twice counts where it first
// appears).
func parseINIKeys(r io.Reader) (ini, []string, map[string][]string, error) {
	out := ini{}
	keys := map[string][]string{}
	var order []string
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
				return nil, nil, nil, fmt.Errorf("line %d: unclosed section", n)
			}
			sec = strings.ToLower(strings.TrimSpace(l[1:end]))
			if out[sec] == nil {
				out[sec] = map[string]string{}
				order = append(order, sec)
			}
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			return nil, nil, nil, fmt.Errorf("line %d: expected key = value", n)
		}
		v = strings.TrimSpace(v)
		if strings.HasPrefix(v, `"`) {
			// up to the last quote: values are written raw (Windows paths keep their
			// backslashes, a quote inside a value stays)
			end := strings.LastIndexByte(v, '"')
			if end == 0 {
				return nil, nil, nil, fmt.Errorf("line %d: unclosed quote", n)
			}
			v = v[1:end]
		} else if i := strings.IndexAny(v, "#;"); i >= 0 {
			v = strings.TrimSpace(v[:i])
		}
		if out[sec] == nil {
			out[sec] = map[string]string{}
		}
		written := strings.TrimSpace(k)
		k = strings.ToLower(written)
		if _, seen := out[sec][k]; !seen {
			keys[sec] = append(keys[sec], written)
		}
		out[sec][k] = v
	}
	return out, order, keys, sc.Err()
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

// server reads the keys of a direct search server section.
func (r *reader) server(sec string, d *DirectSearch) {
	r.str(sec, "host", &d.Host)
	r.int(sec, "port", &d.Port)
	r.bool(sec, "ssl", &d.SSL)
	r.str(sec, "username", &d.Username)
	r.str(sec, "password", &d.Password)
	r.int(sec, "connections", &d.Connections)
	r.int(sec, "hours", &d.Hours)
	r.int(sec, "forward_hours", &d.ForwardHours)
	r.bool(sec, "date_cache", &d.DateCache)
	r.bool(sec, "header_index", &d.HeaderIndex)
	r.bool(sec, "parallel_groups", &d.ParallelGroups)
	r.bool(sec, "index", &d.Index)
	r.int(sec, "index_budget_mb", &d.IndexBudgetMB)
	r.str(sec, "index_from", &d.IndexFrom)
	r.str(sec, "index_until", &d.IndexUntil)
	r.int(sec, "index_chunk", &d.IndexChunk)
	r.bool(sec, "index_compress", &d.IndexCompress)
	r.int(sec, "index_renew_minutes", &d.IndexRenewMinutes)
	d.IndexRenewMinutes = max(0, d.IndexRenewMinutes)
	r.str(sec, "dates_as", &d.DatesAs)
	if _, err := time.Parse("2006-01", d.IndexFrom); err != nil {
		d.IndexFrom = "" // not a month: no preference
	}
	if _, err := time.Parse("2006-01", d.IndexUntil); err != nil {
		d.IndexUntil = ""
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
