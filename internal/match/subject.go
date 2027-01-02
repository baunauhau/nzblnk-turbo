package match

// The subject parser is ported from github.com/Tensai75/subjectparser (MIT, Tensai75),
// unchanged in what it returns; the regular expressions are compiled once.

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// Subject is a parsed subject line.
type Subject struct {
	Subject       string // full subject
	Header        string // text before the file name (or the base file name)
	Filename      string // file name with extension
	Basefilename  string // file name without extension(s)
	File          int    // X in [X/Y]
	TotalFiles    int    // Y in [X/Y]
	Segment       int    // X in (X/Y)
	TotalSegments int    // Y in (X/Y)
	// NoFileCount: the subject names no file counter; File and TotalFiles are then 1 (a
	// single file, as far as the subject tells)
	NoFileCount bool
}

var (
	reCounters = regexp.MustCompile(`(?i)(?:(?P<remainder>.*?) *(?:(?P<files>(?:"?\[|[<[]? *)(?P<file>\d+) */ *(?P<totalfiles>\d+) *(?:\]"?|[>\]])?)|(?P<segments>"?\((?P<segment>\d+) */ *(?P<totalsegments>\d+)\)"?))|.*$)`)
	// "3 of 12" as whole words: not digits inside a name ("abc5676433of2393256")
	reFileOf = regexp.MustCompile(`(?i)(?:(?P<remainder1>.*?) *(?P<files>(?:\[|[<[]? *(?:file|datei)?) *\b(?P<file>\d+) *(?:of|von) *(?P<totalfiles>\d+)\b *(?:\]|[>\]])?)(?P<remainder2>.*$))`)
	reQuoted = regexp.MustCompile(`(?i)^(?P<header>.*?)?[- ]*"+(?P<filename>(?P<basefilename>.*?)(?:\.(?P<extension>(?:7z\.)?(?:vol\d+\+\d+\.par2?|part\d+\.[^ "\.]*|[^ "\.]*\.\d+|[^ "\.]*)))?)"+`)
	reBare   = regexp.MustCompile(`(?i)^(?P<filename>(?P<basefilename>.*?)\.(?P<extension>(?:vol\d+\+\d+\.par2?|part\d+\.[^ "\.]*|[^ "\.]*\.\d+|[^ "\.]*))(?:[" ]|$))`)
)

// ParseSubject splits a subject into header, file name and counters.
func ParseSubject(s string) Subject {
	subject := Subject{Subject: strings.TrimSpace(s)}
	var remainder string
	matches := namedMatches(reCounters, subject.Subject)
	if matches != nil {
		for i := len(matches) - 1; i >= 0; i-- {
			m := matches[i]
			if subject.File == 0 && subject.Segment == 0 {
				if m["files"] != "" {
					subject.File, _ = strconv.Atoi(m["file"])
					subject.TotalFiles, _ = strconv.Atoi(m["totalfiles"])
				} else if m["segments"] != "" {
					subject.Segment, _ = strconv.Atoi(m["segment"])
					subject.TotalSegments, _ = strconv.Atoi(m["totalsegments"])
				}
			} else if subject.TotalFiles == 0 || subject.TotalSegments == 0 {
				if m["files"] != "" {
					if subject.TotalFiles != 0 {
						subject.Segment = subject.File
						subject.TotalSegments = subject.TotalFiles
					}
					if subject.TotalSegments == 0 {
						subject.Segment, _ = strconv.Atoi(m["file"])
						subject.TotalSegments, _ = strconv.Atoi(m["totalfiles"])
					} else {
						subject.File, _ = strconv.Atoi(m["file"])
						subject.TotalFiles, _ = strconv.Atoi(m["totalfiles"])
					}
				} else if m["segments"] != "" {
					if subject.TotalSegments != 0 {
						subject.File, _ = strconv.Atoi(m["segment"])
						subject.TotalFiles, _ = strconv.Atoi(m["totalsegments"])
					} else {
						subject.Segment, _ = strconv.Atoi(m["segment"])
						subject.TotalSegments, _ = strconv.Atoi(m["totalsegments"])
					}
				}
			}
		}
		for i := 0; i < len(matches); i++ {
			remainder = strings.TrimSpace(remainder + " " + strings.TrimSpace(matches[i]["remainder"]))
		}
	} else {
		remainder = subject.Subject
	}
	if subject.TotalSegments == 0 {
		subject.Segment, subject.TotalSegments = 1, 1
	}
	if subject.TotalFiles == 0 {
		m := namedMatches(reFileOf, remainder)
		if m != nil && m[0]["files"] != "" {
			subject.File, _ = strconv.Atoi(m[0]["file"])
			subject.TotalFiles, _ = strconv.Atoi(m[0]["totalfiles"])
			remainder = strings.TrimSpace(strings.TrimSpace(m[0]["remainder1"]) + " " + strings.TrimSpace(m[0]["remainder2"]))
		} else {
			subject.File, subject.TotalFiles, subject.NoFileCount = 1, 1, true
		}
	}
	if m := namedMatches(reQuoted, remainder); m != nil {
		subject.Header = strings.Trim(m[0]["header"], " -")
		subject.Filename = strings.Trim(m[0]["filename"], " -")
		subject.Basefilename = strings.Trim(m[0]["basefilename"], " -")
	} else if m := namedMatches(reBare, remainder); m != nil {
		subject.Filename = strings.Trim(m[0]["filename"], " -")
		subject.Basefilename = strings.Trim(m[0]["basefilename"], " -")
	} else if subject.TotalFiles == 1 {
		subject.Filename = strings.Trim(remainder, " -")
		subject.Basefilename = strings.Trim(remainder, " -")
	}
	if subject.Header == "" && subject.Basefilename != "" {
		subject.Header = subject.Basefilename
	}
	return subject
}

func namedMatches(re *regexp.Regexp, s string) []map[string]string {
	all := re.FindAllStringSubmatch(s, -1)
	if all == nil {
		return nil
	}
	names := re.SubexpNames()
	out := make([]map[string]string, len(all))
	for i, match := range all {
		out[i] = make(map[string]string, len(names))
		for j, v := range match {
			if names[j] != "" {
				out[i][names[j]] = v
			}
		}
	}
	return out
}

// subjectCache parses the segments of one file once: they differ only in the segment
// number of the last "(n/m)". The subject with "(1/" there is parsed once (and with "(2/"
// to see that the number lands in Segment and nowhere else); every other segment then takes
// that result with its own number. A subject where that does not hold is parsed in full.
type subjectCache struct {
	m map[string]*Subject // nil: parse in full
}

const subjectCacheMax = 50_000

// SubjectCache is ParseSubject for the segments of a post: each file's subject is parsed
// once (see subjectCache). Safe for concurrent use.
type SubjectCache struct {
	mu sync.Mutex
	c  subjectCache
}

// Parse is ParseSubject(s).
func (c *SubjectCache) Parse(s string) Subject {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.c.parse(s)
}

func (c *subjectCache) parse(s string) Subject {
	t := strings.TrimSpace(s)
	a, b, n, ok := lastSegment(t)
	if !ok || n == 0 {
		return ParseSubject(s)
	}
	key := t[:a] + "\x00" + t[b:]
	if c.m == nil {
		c.m = map[string]*Subject{}
	}
	tp, seen := c.m[key]
	if !seen {
		one, two := ParseSubject(t[:a]+"1"+t[b:]), ParseSubject(t[:a]+"2"+t[b:])
		if one.Segment == 1 && two.Segment == 2 {
			two.Segment, two.Subject = 1, one.Subject
			if two == one {
				tp = &one
			}
		}
		if len(c.m) >= subjectCacheMax {
			clear(c.m)
		}
		c.m[key] = tp
	}
	if tp == nil {
		return ParseSubject(s)
	}
	out := *tp
	out.Subject, out.Segment = t, n
	return out
}

// lastSegment: the digits of n in the last "(n/m)" of s (s[a:b]) and their value.
func lastSegment(s string) (a, b, n int, ok bool) {
	for end := len(s); end > 0; {
		k := strings.LastIndexByte(s[:end], '(')
		if k < 0 {
			return 0, 0, 0, false
		}
		end = k
		i := k + 1
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if i == k+1 || i-k-1 > 9 || i >= len(s) || s[i] != '/' {
			continue
		}
		j := i + 1
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		if j == i+1 || j >= len(s) || s[j] != ')' {
			continue
		}
		v, _ := strconv.Atoi(s[k+1 : i])
		return k + 1, i, v, true
	}
	return 0, 0, 0, false
}
