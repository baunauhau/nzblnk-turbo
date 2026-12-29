package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/baunauhau/nzblnk-turbo/internal/link"
)

// reLinkInText: an nzblnk link inside any text (a list, a copied forum post, BBCode or
// HTML): it ends at white space, a quote or a bracket.
var reLinkInText = regexp.MustCompile(`(?i)nzblnk:[^\s"'<>\[\]]+`)

// LinksIn returns the nzblnk links of a text in their order, each once (&amp; of copied
// HTML read as &).
func LinksIn(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range reLinkInText.FindAllString(text, -1) {
		m = strings.TrimRight(strings.ReplaceAll(m, "&amp;", "&"), ".,;:!?)")
		if !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	return out
}

// isLinkFile: an argument that names a link file rather than a link (a .txt file; any
// other with --file).
func isLinkFile(arg string) bool {
	return !strings.HasPrefix(strings.ToLower(arg), "nzblnk:") && strings.EqualFold(filepath.Ext(arg), ".txt")
}

// withoutFile: the arguments without the link file (as --file x, --file=x or the
// argument itself), for the run of each link.
func withoutFile(args []string, path string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--file" || a == "-file":
			i++
		case strings.HasPrefix(a, "--file=") || strings.HasPrefix(a, "-file="):
		case a == path:
		default:
			out = append(out, a)
		}
	}
	return out
}

// runFile searches the links of a file one after the other, each as its own run with the
// other arguments, and sums up at the end. A link that fails does not stop the others.
func runFile(ctx context.Context, env Env, args []string, path string) int {
	u := env.UI
	b, err := os.ReadFile(path)
	if err != nil {
		u.Error("Link file: %v", err)
		return env.done(1, 10)
	}
	links := LinksIn(string(b))
	if len(links) == 0 {
		u.Error("Link file %s: no nzblnk link in it", path)
		return env.done(1, 10)
	}
	rest := withoutFile(args, path)
	one := env
	one.Wait = false // the window waits once, at the end
	type result struct {
		name string
		code int
	}
	var res []result
	for i, l := range links {
		if ctx.Err() != nil {
			break
		}
		name := l
		if p, err := link.Parse(l); err == nil {
			name = p.Title
			if name == "" || p.PrivateTitle() {
				name = p.Header
			}
		}
		u.Info("Link %d of %d: %s", i+1, len(links), name)
		res = append(res, result{name, Main(ctx, one, append(append([]string{}, rest...), l))})
	}
	failed := 0
	u.Info("Link file %s: %s", path, plural(len(links), "link", "links"))
	for i, r := range res {
		if r.code == 0 {
			u.Success("  %d. %s", i+1, r.name)
		} else {
			failed++
			u.Warn("  %d. %s: not found or failed (see above)", i+1, r.name)
		}
	}
	if n := len(links) - len(res); n > 0 {
		failed += n
		u.Warn("  %d not searched (cancelled)", n)
	}
	if failed > 0 {
		u.Info("%d of %d links found", len(links)-failed, len(links))
		return env.done(1, 30)
	}
	return env.done(0, 10)
}

// linkFileArg: the link file of the command line ("" = none): --file, or one .txt argument.
func linkFileArg(file string, rest []string) (string, error) {
	if file != "" {
		if len(rest) > 0 {
			return "", fmt.Errorf("--file and a link at once: give one of them")
		}
		return file, nil
	}
	if len(rest) == 1 && isLinkFile(rest[0]) {
		return rest[0], nil
	}
	return "", nil
}

func plural(n int, one, more string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, more)
}
