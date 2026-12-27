// Package logging writes the debug log: one file per run, with every registered secret
// replaced by *** as a last line of defence.
package logging

import (
	"context"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Masker replaces secrets in text. Plain and URL-encoded forms are replaced.
type Masker struct {
	mu   sync.RWMutex
	repl *strings.Replacer
	list []string
}

// Add registers secrets (values shorter than 3 characters are ignored: they would mask
// ordinary text).
func (m *Masker) Add(secrets ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range secrets {
		if len(s) < 3 {
			continue
		}
		q := strconv.Quote(s) // as %q writes it (quotes, backslashes, control characters)
		for _, v := range []string{s, url.QueryEscape(s), url.PathEscape(s), q[1 : len(q)-1], html.EscapeString(s)} {
			if !contains(m.list, v) {
				m.list = append(m.list, v)
			}
		}
	}
	sort.Slice(m.list, func(i, j int) bool { return len(m.list[i]) > len(m.list[j]) }) // longest first
	var pairs []string
	for _, v := range m.list {
		pairs = append(pairs, v, "***")
	}
	m.repl = strings.NewReplacer(pairs...)
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// Mask returns s with every secret replaced.
func (m *Masker) Mask(s string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.repl == nil {
		return s
	}
	return m.repl.Replace(s)
}

// maskWriter masks every write (whole log lines from slog's handlers).
type maskWriter struct {
	w io.Writer
	m *Masker
}

func (w maskWriter) Write(p []byte) (int, error) {
	if _, err := io.WriteString(w.w, w.m.Mask(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}

// New returns a logger writing masked text lines to w. Secrets are replaced in the
// message and the attribute values before formatting (quoting would change them), and
// again in the finished line.
func New(w io.Writer, m *Masker) *slog.Logger {
	return slog.New(maskHandler{slog.NewTextHandler(maskWriter{w, m}, &slog.HandlerOptions{Level: slog.LevelDebug}), m})
}

type maskHandler struct {
	h slog.Handler
	m *Masker
}

func (h maskHandler) Enabled(ctx context.Context, l slog.Level) bool { return h.h.Enabled(ctx, l) }

func (h maskHandler) Handle(ctx context.Context, r slog.Record) error {
	out := slog.NewRecord(r.Time, r.Level, h.m.Mask(r.Message), r.PC)
	r.Attrs(func(a slog.Attr) bool {
		out.AddAttrs(h.attr(a))
		return true
	})
	return h.h.Handle(ctx, out)
}

func (h maskHandler) attr(a slog.Attr) slog.Attr {
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindString:
		return slog.String(a.Key, h.m.Mask(v.String()))
	case slog.KindGroup:
		var as []any
		for _, g := range v.Group() {
			as = append(as, h.attr(g))
		}
		return slog.Group(a.Key, as...)
	case slog.KindAny:
		return slog.String(a.Key, h.m.Mask(fmt.Sprint(v.Any())))
	}
	return slog.Attr{Key: a.Key, Value: v}
}

func (h maskHandler) WithAttrs(as []slog.Attr) slog.Handler {
	out := make([]slog.Attr, len(as))
	for i, a := range as {
		out[i] = h.attr(a)
	}
	return maskHandler{h.h.WithAttrs(out), h.m}
}

func (h maskHandler) WithGroup(name string) slog.Handler {
	return maskHandler{h.h.WithGroup(name), h.m}
}

// Discard is a logger that writes nothing.
func Discard() *slog.Logger { return slog.New(discard{}) }

type discard struct{}

func (discard) Enabled(context.Context, slog.Level) bool  { return false }
func (discard) Handle(context.Context, slog.Record) error { return nil }
func (d discard) WithAttrs([]slog.Attr) slog.Handler      { return d }
func (d discard) WithGroup(string) slog.Handler           { return d }

// Keep is how many run logs stay in the folder.
const Keep = 10

// File opens a new log file for this run in dir (0600) and removes all but the newest
// Keep logs. close must be called at the end.
func File(dir string, m *Masker) (log *slog.Logger, path string, close func() error, err error) {
	return file(dir, "run", Keep, m)
}

// IndexFile is File for the index (index-*.log): kept apart from the logs of the runs,
// which a long-running index would otherwise see removed while it writes.
func IndexFile(dir string, m *Masker) (log *slog.Logger, path string, close func() error, err error) {
	return file(dir, "index", 5, m)
}

func file(dir, prefix string, keep int, m *Masker) (log *slog.Logger, path string, close func() error, err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, "", nil, err
	}
	base := fmt.Sprintf("%s-%s-%d", prefix, time.Now().Format("20060102-150405"), os.Getpid())
	var f *os.File
	for i := 1; ; i++ { // a second run in the same second of one process: -2, -3, ...
		path = filepath.Join(dir, base+".log")
		if i > 1 {
			path = filepath.Join(dir, fmt.Sprintf("%s-%d.log", base, i))
		}
		f, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !os.IsExist(err) || i >= 100 {
			return nil, "", nil, err
		}
	}
	prune(dir, prefix, keep)
	return New(f, m), path, f.Close, nil
}

func prune(dir, prefix string, keep int) {
	logs, _ := filepath.Glob(filepath.Join(dir, prefix+"-*.log"))
	sort.Strings(logs) // the names sort by time
	for len(logs) > keep {
		os.Remove(logs[0])
		logs = logs[1:]
	}
}
