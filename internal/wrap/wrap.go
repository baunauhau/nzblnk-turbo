// Package wrap breaks a line of text for a terminal at spaces, so the terminal does not
// break it inside a word.
package wrap

import "strings"

// Lines breaks s into lines of at most width columns: at the last space that fits, or
// inside a word longer than a line (a path). The lines after the first are indented by
// the first one's leading spaces plus two. Escape sequences (colours) take no columns.
// A width under 20 leaves s as it is.
func Lines(s string, width int) []string {
	if width < 20 || visible(s) <= width {
		return []string{s}
	}
	lead := len(s) - len(strings.TrimLeft(s, " "))
	indent := strings.Repeat(" ", min(lead+2, width/2))
	var out []string
	line, rest := "", s
	for rest != "" {
		room := width
		if len(out) > 0 {
			room -= len(indent)
			rest = strings.TrimLeft(rest, " ")
			if rest == "" {
				break
			}
		}
		line, rest = cut(rest, room)
		if len(out) > 0 {
			line = indent + line
		}
		out = append(out, line)
	}
	return out
}

// cut splits s after at most room columns: at the last space within them, else at room.
func cut(s string, room int) (string, string) {
	n, esc, lastSpace, end := 0, false, -1, len(s)
	for i, r := range s {
		switch {
		case esc:
			esc = r != 'm'
			continue
		case r == '\x1b':
			esc = true
			continue
		}
		if n == room {
			end = i
			break
		}
		if r == ' ' && i > 0 {
			lastSpace = i
		}
		n++
	}
	if end == len(s) {
		return s, ""
	}
	if s[end] == ' ' {
		return strings.TrimRight(s[:end], " "), s[end:]
	}
	if lastSpace > 0 && strings.TrimLeft(s[:lastSpace], " ") != "" {
		return strings.TrimRight(s[:lastSpace], " "), s[lastSpace:]
	}
	return s[:end], s[end:]
}

func visible(s string) int {
	n, esc := 0, false
	for _, r := range s {
		switch {
		case esc:
			esc = r != 'm'
		case r == '\x1b':
			esc = true
		default:
			n++
		}
	}
	return n
}
