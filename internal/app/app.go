package app

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/Tensai75/nzbparser"

	"github.com/baunauhau/nzblnk-turbo/internal/engines"
	"github.com/baunauhau/nzblnk-turbo/internal/link"
	"github.com/baunauhau/nzblnk-turbo/internal/nzb"
	"github.com/baunauhau/nzblnk-turbo/internal/stats"
	"github.com/baunauhau/nzblnk-turbo/internal/targets"
	"github.com/baunauhau/nzblnk-turbo/internal/tiles"
)

// UI is what the run shows and asks.
type UI interface {
	Step(format string, a ...any) // a new phase ("Searching NZBIndex ...")
	Info(format string, a ...any)
	Warn(format string, a ...any)
	Progress(msg string) // live status of a running search
	// AskDate asks for the date of a link without one; ok false when nothing was entered in time
	AskDate(timeout time.Duration) (date time.Time, exact, ok bool)
	// Confirm asks a yes/no question; Enter means yes, no answer within timeout onTimeout
	Confirm(question string, timeout time.Duration, onTimeout bool) bool
	// Choose offers options; preset (-1 = none) without an answer; returns an index or -1
	Choose(question string, options []string, none string, preset int, timeout time.Duration) int
}

// Board draws the sources as they run, and a direct search in detail (optional).
type Board interface {
	Sources(names []string)
	SourceStart(name string)
	// SourceDone: result is shown next to the name ("13/14 files", "nothing found")
	SourceDone(name, result string, found bool)
	Watcher() engines.Watcher
}

// Limits decide when an NZB is good enough.
type Limits struct {
	MaxMissingFiles           int
	MaxMissingSegmentsPercent float64
	// EnoughMissingPercent: a post PAR2 can repair (nzb.Repairable with this limit) ends
	// the search like a complete one (0 = search on)
	EnoughMissingPercent float64
}

// App runs requests.
type App struct {
	Engines []engines.Engine // in order
	Target  targets.Target
	Limits  Limits
	UI      UI
	Log     *slog.Logger
	Version string
	// DateTimeout: how long to wait for a date when the link has none (0 = do not ask)
	DateTimeout time.Duration
	// DryRun: search, but do not send the NZB to the target (--dry-run)
	DryRun bool
	// Board, if set, draws the sources and the direct search live
	Board Board
	// WidenTimeout: a window without a complete post is searched again twice as wide at
	// once, then, if the user says yes within WidenTimeout (no answer = no), 4 times as
	// wide (0 = neither)
	WidenTimeout time.Duration
	// Category for the target ("" = the target's own)
	Category string
	// Merge: put the parts of a post several sources found together (nzb.Merge)
	Merge bool
	// Seen, if set, is the local index (the tiles): where and when headers were seen. A
	// direct search reads first around the time it knows.
	Seen interface {
		Seen(header string, groups []string) []tiles.Candidate
	}
	// Stats, if set, gets a record of every request (see package stats)
	Stats interface{ Add(stats.Record) error }
}

// Result is the outcome of a request.
type Result struct {
	Engine   string
	NZB      *nzbparser.Nzb
	Check    Check
	Location string // where the target put it
}

// Check is the completeness of an NZB.
type Check struct {
	Files, TotalFiles       int
	Segments, TotalSegments int
	MissingSegmentsPercent  float64
	Acceptable, Complete    bool
	// Repairable: not complete, but every file there and PAR2 volumes repair the missing
	// segments (Limits.EnoughMissingPercent); Missing, Recovery: their segments
	Repairable        bool
	Missing, Recovery int
}

// ErrNothingFound: no source had an NZB; ErrIncomplete: only NZBs beyond the limits.
var (
	ErrNothingFound = errors.New("no NZB found")
	ErrIncomplete   = errors.New("only incomplete NZBs found")
)

// Evaluate checks an NZB against the limits.
func (l Limits) Evaluate(n *nzbparser.Nzb) Check {
	c := Check{Files: n.Files.Len(), TotalFiles: max(n.TotalFiles, n.Files.Len()),
		Segments: n.Segments, TotalSegments: max(n.TotalSegments, n.Segments)}
	if c.TotalSegments > 0 {
		c.MissingSegmentsPercent = float64(c.TotalSegments-c.Segments) * 100 / float64(c.TotalSegments)
	}
	c.Complete = c.Files == c.TotalFiles && c.Segments == c.TotalSegments
	c.Acceptable = c.TotalFiles-c.Files <= l.MaxMissingFiles && c.MissingSegmentsPercent <= l.MaxMissingSegmentsPercent
	if !c.Complete && c.Acceptable && l.EnoughMissingPercent > 0 {
		c.Repairable, c.Missing, c.Recovery = nzb.Repairable(n, l.EnoughMissingPercent)
	}
	return c
}

// better: acceptable beats not acceptable, then fewer missing segments, then more files.
func better(a, b Check) bool {
	if a.Acceptable != b.Acceptable {
		return a.Acceptable
	}
	if a.MissingSegmentsPercent != b.MissingSegmentsPercent {
		return a.MissingSegmentsPercent < b.MissingSegmentsPercent
	}
	return a.Files > b.Files
}

// Limits for dating a post by the files a source found: files spread over more than
// postSpanMax were not dated by one upload, and files further than linkDateSlack from the
// date of the link belong to another upload, or their dates are not the posting dates (a
// search engine had the articles of a 2016 post with the dates it indexed them, spread
// over two months of 2026). Their dates are not used then.
const (
	postSpanMax   = 72 * time.Hour
	linkDateSlack = 7 * 24 * time.Hour
)

// notePost: the files of a partly found post tell the later direct searches where to read
// (Query.PostFrom, PostTo), and give a link without a date one.
func (a *App) notePost(q *engines.Query, n *nzbparser.Nzb) {
	var from, to time.Time
	for _, f := range n.Files {
		if f.Date <= 0 {
			continue
		}
		t := time.Unix(int64(f.Date), 0)
		if from.IsZero() || t.Before(from) {
			from = t
		}
		if t.After(to) {
			to = t
		}
	}
	if from.IsZero() {
		return
	}
	day := func(t time.Time) string { return t.Local().Format("02.01.2006") }
	if to.Sub(from) > postSpanMax {
		a.UI.Info("The files found are dated %s to %s, not one upload: their dates are not used", day(from), day(to))
		a.Log.Info("post dates not used: spread", "from", from, "to", to)
		return
	}
	if !q.Date.IsZero() {
		end := q.Date
		if !q.Exact {
			end = end.Add(24 * time.Hour)
		}
		if from.After(end.Add(linkDateSlack)) || to.Before(q.Date.Add(-linkDateSlack)) {
			a.UI.Info("The files found are dated %s, far from the date of the link (%s): searching around the link's date", day(from), day(q.Date))
			a.Log.Info("post dates not used: far from the link", "from", from, "to", to, "link", q.Date)
			return
		}
	}
	q.PostFrom, q.PostTo, q.Seen = from, to, false
	if q.Date.IsZero() {
		q.Date, q.Exact, q.DateFound = from, true, true
	}
	a.Log.Info("post dated by a source", "from", from, "to", to)
}

// note shows what a cache saved: highlighted if the UI can, else as an info line.
func (a *App) note(f string, args ...any) {
	if n, ok := a.UI.(interface{ Note(string, ...any) }); ok {
		n.Note(f, args...)
		return
	}
	a.UI.Info(f, args...)
}

// useSeen looks the header up in the local index: of the posts under it, the one nearest
// the link's date (within a week), else the newest, tells the direct search where to read
// first (Query.Seen).
func (a *App) useSeen(q *engines.Query) {
	if a.Seen == nil {
		return
	}
	cands := a.Seen.Seen(q.Header, q.Groups)
	if len(cands) == 0 {
		return
	}
	pick, ok := cands[0], true // newest
	if !q.Date.IsZero() {
		mid := q.Date
		if !q.Exact {
			mid = mid.Add(12 * time.Hour)
		}
		ok = false
		for _, c := range cands {
			d := c.Time.Sub(mid).Abs()
			if d <= linkDateSlack && (!ok || d < pick.Time.Sub(mid).Abs()) {
				pick, ok = c, true
			}
		}
	}
	day := func(t time.Time) string { return t.Local().Format("02.01.2006 15:04 MST") }
	if !ok {
		a.UI.Info("Local index: %d post(s) under this name, none near the link's date", len(cands))
		a.Log.Info("local index: not near the link", "posts", len(cands), "newest", cands[0].Time)
		return
	}
	slack := time.Duration(pick.SlackHours * float64(time.Hour))
	q.PostFrom, q.PostTo, q.Seen = pick.Time.Add(-slack), pick.Time.Add(slack), true
	if q.Date.IsZero() {
		q.Date, q.Exact, q.DateFound = pick.Time, true, true
	}
	fromIndex := ""
	if len(q.Groups) == 0 { // a link with the header only: the groups the index saw it in
		q.Groups, fromIndex = slices.Clone(pick.Groups), " (the link names no group: searching there)"
	}
	more := ""
	if len(cands) > 1 {
		more = fmt.Sprintf(" (%d posts under this name: the one nearest the link's date)", len(cands))
	}
	sl := ""
	if pick.SlackHours >= 1 {
		sl = fmt.Sprintf(" ±%.0f h", pick.SlackHours)
	}
	a.note("Local index hit: posted %s%s in %s%s%s", day(pick.Time), sl, strings.Join(pick.Groups, ", "), fromIndex, more)
	a.Log.Info("local index", "time", pick.Time, "slack_hours", pick.SlackHours, "groups", pick.Groups, "posts", len(cands), "weak", pick.Weak)
}

// merge puts the NZBs of two sources together, the better one as the base; the result
// replaces best when it is better.
func (a *App) merge(x, y *Result, best **Result) {
	if better(y.Check, x.Check) {
		x, y = y, x
	}
	m, info := nzb.Merge(x.NZB, y.NZB)
	if info.Refused != "" {
		a.Log.Info("not merged", "base", x.Engine, "other", y.Engine, "why", info.Refused)
		return
	}
	if !info.Changed() {
		return
	}
	c := a.Limits.Evaluate(m)
	a.Log.Info("merged", "base", x.Engine, "other", y.Engine, "added_files", info.AddedFiles,
		"filled_segments", info.FilledSegments, "replaced_files", info.ReplacedFiles, "files", c.Files, "segments", c.Segments)
	if !better(c, (*best).Check) {
		return
	}
	a.UI.Info("Put together from %s and %s: %d/%d files, %d/%d segments (%.2f %% missing)", x.Engine, y.Engine,
		c.Files, c.TotalFiles, c.Segments, c.TotalSegments, c.MissingSegmentsPercent)
	*best = &Result{Engine: x.Engine + " + " + y.Engine, NZB: m, Check: c}
}

// Run handles one link: the sources in order until a complete NZB, then the best one goes
// to the target.
func (a *App) Run(ctx context.Context, l link.Link) (Result, error) {
	t0 := time.Now()
	rec := stats.Record{Header: l.Header, LinkGroups: l.Groups, LinkDate: linkDate(l.Date, l.Exact)}
	res, err := a.run(ctx, l, &rec)
	if a.Stats != nil {
		rec.Time, rec.Seconds = time.Now(), seconds(time.Since(t0))
		rec.Engine = res.Engine
		rec.SetPost(res.NZB)
		switch {
		case err == nil && res.Check.Complete:
			rec.Outcome = "complete"
		case err == nil:
			rec.Outcome = "incomplete"
		case errors.Is(err, ErrIncomplete):
			rec.Outcome = "rejected"
		case errors.Is(err, ErrNothingFound):
			rec.Outcome = "nothing"
		case ctx.Err() != nil:
			rec.Outcome = "cancelled"
		default:
			rec.Outcome = "error"
		}
		// a later round (wider, or another server) found it again: its span counts
		last := map[string]int{}
		for i, s := range rec.Spans {
			last[s.Group] = i
		}
		var spans []stats.Span
		for i, s := range rec.Spans {
			if last[s.Group] == i {
				spans = append(spans, s)
			}
		}
		rec.Spans = spans
		if err := a.Stats.Add(rec); err != nil {
			a.Log.Info("stats not written", "err", err)
		}
	}
	return res, err
}

// linkDate: the day of the link, or its time to the minute (UTC) if exact.
func linkDate(d time.Time, exact bool) string {
	switch {
	case d.IsZero():
		return ""
	case exact:
		return d.UTC().Format("2006-01-02 15:04")
	}
	return d.Format("2006-01-02")
}

func seconds(d time.Duration) float64 { return float64(d.Milliseconds()) / 1000 }

func (a *App) run(ctx context.Context, l link.Link, rec *stats.Record) (Result, error) {
	log := a.Log
	log.Info("request", "link", l)
	for _, w := range l.Warnings {
		a.UI.Warn("%s", w)
	}
	q := engines.Query{Header: l.Header, Groups: l.Groups, Date: l.Date, Exact: l.Exact, Progress: a.UI.Progress,
		Warn: func(w string) { a.UI.Warn("%s", w) },
		Note: func(m string) { a.note("%s", m) },
		Span: func(group string, articles int, rate float64) {
			rec.Spans = append(rec.Spans, stats.Span{Group: group, Articles: articles, Rate: rate})
		}}
	if log.Enabled(ctx, slog.LevelInfo) { // the details (each request of a scan) only for a debug log
		q.Detail = func(m string) { log.Info("detail", "msg", m) }
	}
	a.useSeen(&q)
	asked := false
	var best *Result
	b := a.Board
	if b != nil {
		names := make([]string, len(a.Engines))
		for i, e := range a.Engines {
			names[i] = e.Name()
		}
		b.Sources(names)
		q.Watch = b.Watcher()
	}
	shown := func(e engines.Engine, result string, found bool) {
		if b != nil {
			b.SourceDone(e.Name(), result, found)
		}
	}
	// the servers whose window reached back to the oldest articles they keep (by engine)
	notKept := map[string]*engines.NotKept{}
	// try runs one engine; done: a complete NZB; widen: a time window without a complete post
	try := func(e engines.Engine) (done, widen bool) {
		w, windowed := e.(engines.Windowed)
		windowed = windowed && w.TimeWindow()
		// (no groups: the direct search cannot run, a date would not help)
		if windowed && q.Date.IsZero() && len(q.Groups) > 0 && a.DateTimeout > 0 && !asked {
			asked = true
			if d, exact, ok := a.UI.AskDate(a.DateTimeout); ok {
				q.Date, q.Exact = d, exact
				rec.LinkDate, rec.DateEntered = linkDate(d, exact), true
				log.Info("date entered", "date", d, "exact", exact)
			} else {
				a.UI.Warn("No date: searching back from now")
			}
		}
		a.UI.Step("Searching %s ...", e.Name())
		if b != nil {
			b.SourceStart(e.Name())
		}
		t0 := time.Now()
		n, err := e.Search(ctx, q)
		took := time.Since(t0)
		log.Info("engine done", "engine", e.Name(), "widen", q.Widen, "took", took.Round(time.Millisecond), "err", err)
		note := func(result string) {
			rec.Sources = append(rec.Sources, stats.Source{Engine: e.Name(), Widen: q.Widen, Seconds: seconds(took), Result: result})
		}
		if err != nil {
			if errors.Is(err, engines.ErrNotFound) {
				a.UI.Info("%s: nothing found", e.Name())
				shown(e, "nothing found", false)
				note("nothing found")
				var nk *engines.NotKept
				if errors.As(err, &nk) {
					notKept[e.Name()] = nk
					a.UI.Info("%s: %s", e.Name(), nk.Text())
					log.Info("not kept", "engine", e.Name(), "groups", nk.Groups, "oldest", nk.Oldest, "whole", nk.Whole)
					// a whole group read: a wider window holds nothing more
					return false, windowed && !nk.Whole
				}
				return false, windowed
			}
			if ctx.Err() != nil { // cancelled: said once, at the end
				shown(e, "cancelled", false)
				note("cancelled")
				return false, false
			}
			a.UI.Warn("%s: %v", e.Name(), err)
			shown(e, "failed", false)
			note("failed")
			return false, false
		}
		c := a.Limits.Evaluate(n)
		if best == nil || better(c, best.Check) {
			a.notePost(&q, n)
		}
		a.UI.Info("%s: %d/%d files, %d/%d segments (%.2f %% missing)", e.Name(), c.Files, c.TotalFiles,
			c.Segments, c.TotalSegments, c.MissingSegmentsPercent)
		res := fmt.Sprintf("%d/%d files", c.Files, c.TotalFiles)
		if !c.Complete {
			res += fmt.Sprintf(", %.2f %% missing", c.MissingSegmentsPercent)
		}
		shown(e, res, true)
		note(res)
		prev := best
		if best == nil || better(c, best.Check) {
			best = &Result{Engine: e.Name(), NZB: n, Check: c}
		}
		if a.Merge && prev != nil && !best.Check.Complete {
			a.merge(prev, &Result{Engine: e.Name(), NZB: n, Check: c}, &best)
		}
		if best.Check.Repairable && !best.Check.Complete {
			a.UI.Info("Only %d of %d segments missing and the post's PAR2 volumes (%d segments) repair them: not searching on (enough_missing_segments_percent = 0 searches on)",
				best.Check.Missing, best.Check.TotalSegments, best.Check.Recovery)
			log.Info("repairable", "engine", best.Engine, "missing", best.Check.Missing, "segments", best.Check.TotalSegments, "recovery", best.Check.Recovery)
			return true, false
		}
		return best.Check.Complete, windowed && !best.Check.Complete
	}
	// run tries the engines in order until one has a complete post; it returns those whose
	// time window held no complete post, for a wider search
	run := func(list []engines.Engine) (again []engines.Engine, done bool) {
		for _, e := range list {
			if ctx.Err() != nil {
				return nil, false
			}
			complete, widen := try(e)
			if complete {
				return nil, true
			}
			if widen {
				again = append(again, e)
			}
		}
		return again, false
	}
	again, done := run(a.Engines)
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	// nothing found: twice as wide at once (the user wants the file), 4 times only if asked
	// for; after that the link itself has to be checked (date, groups, header). A post found
	// incomplete is not searched wider: its other groups were read around it already, and
	// the missing part is rarely elsewhere. A wider round treats every server alike, in the
	// same order; each reads only what it has not read yet
	if !done && len(again) > 0 && a.WidenTimeout > 0 && best == nil {
		a.UI.Info("Nothing found in the time window: searching one twice as wide")
		log.Info("widen window", "widen", 2, "engines", len(again))
		q.Widen = 2
		again, done = run(again)
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		if !done && len(again) > 0 && best == nil {
			yes := a.UI.Confirm("Still nothing found. Search a window 4 times as wide?", a.WidenTimeout, false)
			log.Info("widen window", "widen", 4, "yes", yes, "engines", len(again))
			if yes {
				q.Widen = 4
				run(again)
				if ctx.Err() != nil {
					return Result{}, ctx.Err()
				}
			}
		}
	}
	if best == nil {
		if msg := notKeptAnywhere(a.Engines, notKept); msg != "" {
			a.UI.Warn("%s", msg)
		}
		return Result{}, ErrNothingFound
	}
	if !best.Check.Acceptable {
		return *best, fmt.Errorf("%w: best from %s with %d/%d files", ErrIncomplete, best.Engine, best.Check.Files, best.Check.TotalFiles)
	}
	if !best.Check.Complete && !best.Check.Repairable {
		a.UI.Warn("The NZB is probably incomplete")
	}
	n := best.NZB
	if f, ok := a.Seen.(interface {
		Found(header string, n *nzbparser.Nzb)
	}); ok && a.Seen != nil {
		f.Found(l.Header, n) // the local index learns where it is, to the minute
	}
	n.Comment = fmt.Sprintf("Found by %s with nzblnk-turbo %s", best.Engine, a.Version)
	if n.Meta == nil {
		n.Meta = map[string]string{}
	}
	n.Meta["title"] = html.EscapeString(l.Title)
	if l.Password != "" {
		n.Meta["password"] = html.EscapeString(l.Password)
	}
	text, err := nzbparser.WriteString(n)
	if err != nil {
		return *best, fmt.Errorf("writing the NZB: %w", err)
	}
	if a.DryRun {
		best.Location = "not sent (--dry-run)"
		log.Info("dry run: not delivered", "target", a.Target.Name(), "engine", best.Engine)
		return *best, nil
	}
	a.UI.Step("Sending to %s ...", a.Target.Name())
	loc, err := a.Target.Send(ctx, []byte(text), targets.Meta{Title: l.Title, Password: l.Password, Category: a.Category})
	best.Location = loc
	if err != nil && loc == "" {
		return *best, fmt.Errorf("%s: %w", a.Target.Name(), err)
	}
	if err != nil {
		a.UI.Warn("%v", err)
	}
	log.Info("delivered", "target", a.Target.Name(), "engine", best.Engine)
	return *best, nil
}

// notKeptAnywhere: when every server searched (the direct searches) read back to the
// oldest articles it keeps in a group of the link, the post is probably older than any of
// them keeps: a line that says so ("" otherwise).
func notKeptAnywhere(list []engines.Engine, nk map[string]*engines.NotKept) string {
	servers := 0
	for _, e := range list {
		if w, ok := e.(engines.Windowed); ok && w.TimeWindow() {
			servers++
		}
	}
	if servers == 0 || len(nk) < servers {
		return ""
	}
	// the groups every server reached the start of, with the oldest date any of them keeps
	oldest := map[string]time.Time{}
	count := map[string]int{}
	for _, k := range nk {
		for i, g := range k.Groups {
			count[g]++
			if d := k.Oldest[i]; !d.IsZero() && (oldest[g].IsZero() || d.Before(oldest[g])) {
				oldest[g] = d
			}
		}
	}
	var parts []string
	for g, n := range count {
		if n < servers {
			continue
		}
		if d := oldest[g]; !d.IsZero() {
			parts = append(parts, fmt.Sprintf("%s from before %s", g, d.Format("02.01.2006")))
		} else {
			parts = append(parts, g+" from before the window")
		}
	}
	if len(parts) == 0 {
		return ""
	}
	slices.Sort(parts)
	who := "The server keeps nothing of "
	if servers > 1 {
		who = fmt.Sprintf("None of the %d servers keeps anything of ", servers)
	}
	return who + strings.Join(parts, ", ") + ": the post is probably older than what is kept"
}
