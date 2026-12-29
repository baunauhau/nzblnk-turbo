// nzblnk-viz-demo plays made-up searches on the live board of internal/viz, to look at
// the display without a server.
//
//	nzblnk-viz-demo [-speed 1] [-wait 10] [-plain] [scenario]
//
// Scenarios: new (default), large, cache, two, widen, all.
package main

import (
	"flag"
	"fmt"
	"math"
	"math/rand"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/viz"
)

var speed = 1.0

// startLabel names the start of the next scan ("" = the date of the link)
var startLabel string

func sleep(d time.Duration) { time.Sleep(time.Duration(float64(d) / speed)) }

// post is the made-up post: files posted one after the other in [from, to].
type post struct {
	from, to  int64
	files     int
	segs      int
	missing   map[int]bool // files this server does not have
	covered   [][]viz.Span // per file: what has been read of it
	foundSeg  []int
	totalSegs []int
}

func newPost(from, to int64, files, segs int, missing ...int) *post {
	p := &post{from: from, to: to, files: files, segs: segs, missing: map[int]bool{}, covered: make([][]viz.Span, files)}
	for _, m := range missing {
		p.missing[m] = true
	}
	p.foundSeg, p.totalSegs = make([]int, files), make([]int, files)
	for i := range p.totalSegs {
		p.totalSegs[i] = segs / files
	}
	p.totalSegs[files-1] += segs - segs/files*files
	return p
}

// fileRange: the articles of file i.
func (p *post) fileRange(i int) viz.Span {
	l := float64(p.to-p.from+1) / float64(p.files)
	return viz.Span{From: p.from + int64(float64(i)*l), To: p.from + int64(float64(i+1)*l) - 1}
}

// read marks what a read range holds of the post; returns the hit spans.
func (p *post) read(s viz.Span) []viz.Span {
	var hits []viz.Span
	for i := 0; i < p.files; i++ {
		if p.missing[i] {
			continue
		}
		f := p.fileRange(i)
		a, b := max(f.From, s.From), min(f.To, s.To)
		if a > b {
			continue
		}
		p.covered[i] = append(p.covered[i], viz.Span{From: a, To: b})
		frac := float64(viz.SpanTotal(p.covered[i], f.From, f.To)) / float64(f.To-f.From+1)
		p.foundSeg[i] = max(1, int(frac*float64(p.totalSegs[i])))
		if frac >= 1 {
			p.foundSeg[i] = p.totalSegs[i]
		}
		hits = append(hits, viz.Span{From: a, To: b})
	}
	return hits
}

func (p *post) state() *viz.Post {
	out := &viz.Post{Of: p.segs}
	for i := 0; i < p.files; i++ {
		out.Segments += p.foundSeg[i]
		switch {
		case p.foundSeg[i] >= p.totalSegs[i]:
			out.Files = append(out.Files, viz.Complete)
		case p.foundSeg[i] > 0:
			out.Files = append(out.Files, viz.Partial)
		default:
			out.Files = append(out.Files, viz.Missing)
		}
	}
	return out
}

func (p *post) complete() bool {
	for i := range p.foundSeg {
		if p.foundSeg[i] < p.totalSegs[i] {
			return false
		}
	}
	return true
}

func (p *post) filesFound() (have int) {
	for i := range p.foundSeg {
		if p.foundSeg[i] > 0 {
			have++
		}
	}
	return
}

func (p *post) segsFound() (n int) {
	for _, s := range p.foundSeg {
		n += s
	}
	return
}

// engine: a search engine that answers after took.
func engine(b *viz.Board, s *viz.Source, took time.Duration, result string) {
	b.Do(func(b *viz.Board) { s.State = viz.Running; b.Addf("Searching %s ...", s.Name) })
	sleep(took)
	b.Do(func(b *viz.Board) {
		s.Took = took
		if result == "" {
			s.State, s.Result = viz.Nothing, "nothing found"
		} else {
			s.State, s.Result = viz.Done, result
		}
		b.Addf("   %s: %s", s.Name, s.Result)
	})
}

// dates: the date lookup over a group of size articles; the date lies at pos (0..1).
func dates(b *viz.Board, groupName, target string, first, size int64, pos float64, cached bool) int64 {
	d := &viz.Dates{Group: groupName, Target: target, Lo: 0, Hi: 1}
	b.Do(func(b *viz.Board) { b.Dates = []*viz.Dates{d} })
	art := first + int64(pos*float64(size))
	if cached {
		sleep(300 * time.Millisecond)
		b.Do(func(b *viz.Board) {
			d.Note, d.Done, d.Article, d.Lo, d.Hi = "from the date cache", true, art, pos-0.002, pos+0.002
		})
		b.Logf("   Search order from the date cache: %s (~%s articles)", groupName, "1.4 M")
		return art
	}
	r := rand.New(rand.NewSource(3))
	for round := 1; (d.Hi-d.Lo)*float64(size) > 20_000 && round <= 8; round++ {
		lo, hi := d.Lo, d.Hi
		var fresh []int
		b.Do(func(b *viz.Board) {
			d.Round = round
			for i := 1; i <= 8; i++ {
				x := lo + (hi-lo)*(float64(i)-0.5+0.6*(r.Float64()-0.5))/8
				d.Probes = append(d.Probes, viz.Probe{Pos: x, State: viz.Asking})
				fresh = append(fresh, len(d.Probes)-1)
			}
		})
		// answers come back one by one
		r.Shuffle(len(fresh), func(i, j int) { fresh[i], fresh[j] = fresh[j], fresh[i] })
		for _, i := range fresh {
			sleep(time.Duration(60+r.Intn(120)) * time.Millisecond)
			b.Do(func(b *viz.Board) {
				p := &d.Probes[i]
				if math.Abs(p.Pos-pos) > (hi-lo)/4 {
					p.State = viz.Far // clearly too far: grey at once
				} else {
					p.State = viz.Near
				}
			})
		}
		sleep(250 * time.Millisecond)
		// the two probes around the date hold the new range; every other one goes grey
		b.Do(func(b *viz.Board) {
			below, above := 0.0, 1.0
			for _, p := range d.Probes {
				if p.Pos <= pos && p.Pos > below {
					below = p.Pos
				}
				if p.Pos > pos && p.Pos < above {
					above = p.Pos
				}
			}
			for i := range d.Probes {
				if d.Probes[i].Pos == below || d.Probes[i].Pos == above {
					d.Probes[i].State = viz.Near
				} else {
					d.Probes[i].State = viz.Far
				}
			}
			d.Lo, d.Hi = below, above
			d.LoText, d.HiText = bound(below, pos, size), bound(above, pos, size)
		})
		sleep(300 * time.Millisecond)
	}
	b.Do(func(b *viz.Board) { d.Done, d.Article = true, art })
	b.Logf("   dates %s: article %d, %d probes", groupName, art, len(d.Probes))
	return art
}

// scan reads the window [first, last] for the post: battleship samples first (large
// windows), then outward from the start in chunks with conns connections.
func scan(b *viz.Board, groupName string, first, last, center int64, p *post, conns int, battleship bool, note string, already []viz.Span) {
	sc := &viz.Scan{Group: groupName, First: first, Last: last, Center: center, Note: note, Start: startLabel,
		Read: append([]viz.Span{}, already...)}
	startLabel = ""
	b.Do(func(b *viz.Board) { b.Scan, b.Post, b.MaxConns = sc, p.state(), conns })
	b.Logf("   Searching %s: articles %d to %d (%d), starting at %d", groupName, first, last, last-first+1, center)
	r := rand.New(rand.NewSource(7))
	stats := func(active int) {
		b.Do(func(b *viz.Board) {
			b.Conns = active
			b.Rate = 1.6 + r.Float64()
			b.Articles = 150_000 + r.Float64()*60_000
			b.Post = p.state()
		})
	}
	start := center
	if battleship {
		n := conns
		step := float64(last-first) / float64(n)
		order := r.Perm(n)
		for k, i := range order {
			from := first + int64((float64(i)+0.5)*step)
			s := viz.Span{From: from, To: from + 1_500}
			hits := p.read(s)
			b.Do(func(b *viz.Board) {
				sc.Samples = append(sc.Samples, s)
				sc.Hits = append(sc.Hits, hits...)
			})
			stats(min(conns, n-k))
			sleep(time.Duration(25+r.Intn(40)) * time.Millisecond)
		}
		// the scan starts at the hit nearest to the date
		best := int64(-1)
		for _, s := range sc.Samples {
			for _, h := range sc.Hits {
				if h.From <= s.To && h.To >= s.From && (best < 0 || abs(s.From-center) < abs(best-center)) {
					best = s.From
				}
			}
		}
		if best >= 0 {
			start = best
			b.Logf("   Battleship: %d samples, a hit at article %d", n, best)
		} else {
			b.Logf("   Battleship: %d samples, no hit", n)
		}
		sleep(400 * time.Millisecond)
	}
	const chunk = 5_000
	// chunks in order of their distance to start
	var chunks []viz.Span
	for a := first; a <= last; a += chunk {
		chunks = append(chunks, viz.Span{From: a, To: min(a+chunk-1, last)})
	}
	sort.Slice(chunks, func(i, j int) bool {
		return abs(chunks[i].From+chunk/2-start) < abs(chunks[j].From+chunk/2-start)
	})
	perTick := max(conns/4, 1)
	// "Load posts": a file complete in the scan is loaded while the scan goes on (a range
	// queued one tick, read the next); the rest once the scan is done
	ld := &viz.Load{Group: groupName}
	queued := map[int]bool{}
	var pending []viz.Span
	queue := func(all bool) {
		b.Do(func(b *viz.Board) {
			for i := range p.files {
				f := p.fileRange(i)
				if queued[i] || p.covered[i] == nil || !all && viz.SpanTotal(p.covered[i], f.From, f.To) < f.To-f.From+1 {
					continue
				}
				queued[i] = true
				if b.Load == nil {
					ld.First, ld.Last = f.From, f.To
					b.Load = ld
				}
				ld.First, ld.Last = min(ld.First, f.From), max(ld.Last, f.To)
				ld.Ranges = append(ld.Ranges, f)
				pending = append(pending, f)
			}
		})
	}
	readPending := func(n int) {
		b.Do(func(b *viz.Board) {
			for ; n > 0 && len(pending) > 0; n-- {
				ld.Read = append(ld.Read, pending[0])
				pending = pending[1:]
			}
		})
	}
	for i := 0; i < len(chunks); i += perTick {
		readPending(1)
		for _, c := range chunks[i:min(i+perTick, len(chunks))] {
			hits := p.read(c)
			b.Do(func(b *viz.Board) {
				sc.Read = append(sc.Read, c)
				sc.Hits = append(sc.Hits, hits...)
			})
		}
		queue(false)
		stats(conns - r.Intn(3))
		if p.complete() {
			break
		}
		sleep(time.Duration(float64(30*time.Millisecond) * math.Max(1, 1_400_000/float64(last-first+1))))
	}
	queue(true)
	for len(pending) > 0 {
		stats(min(conns, len(pending)))
		sleep(120 * time.Millisecond)
		readPending(2)
	}
	stats(0)
}

// bound: the date at x of a made-up group (30 days up to now) and its distance to the
// date looked for at pos
func bound(x, pos float64, size int64) string {
	now := time.Now()
	at := func(f float64) time.Time { return now.Add(-time.Duration((1 - f) * float64(30*24*time.Hour))) }
	d := at(x).Sub(at(pos))
	return fmt.Sprintf("%s (%s)", at(x).Format("02.01. 15:04"), viz.Ago(d))
}

func abs(x int64) int64 {
	if x < 0 {
		return -x
	}
	return x
}

func filesText(p *post) string {
	return fmt.Sprintf("%d/%d files, %d/%d segments (%.2f %% missing)", p.filesFound(), p.files, p.segsFound(), p.segs,
		100*float64(p.segs-p.segsFound())/float64(p.segs))
}

func board(title string, sources ...string) (*viz.Board, []*viz.Source) {
	b := &viz.Board{Title: title, Version: "v1.1.2-demo", Start: time.Now()}
	var ss []*viz.Source
	for _, n := range sources {
		s := &viz.Source{Name: n}
		ss = append(ss, s)
		b.Sources = append(b.Sources, s)
	}
	b.Logf("nzblnk-turbo v1.1.2-demo")
	return b, ss
}

func finish(b *viz.Board, s *viz.Source, t0 time.Time, p *post, from string) {
	b.Do(func(b *viz.Board) {
		s.Took = time.Since(t0)
		if p.complete() {
			s.State = viz.Done
		} else if p.segsFound() > 0 {
			s.State = viz.Done
		} else {
			s.State = viz.Nothing
		}
		s.Result = strings.SplitN(filesText(p), " (", 2)[0]
		b.Addf("   %s: %s", s.Name, filesText(p))
	})
}

// the scenarios

func scenarioNew() *viz.Board {
	b, s := board("A new post, 14 files", "NZBIndex", "Binsearch", "Direct search")
	go func() {
		engine(b, s[0], 600*time.Millisecond, "13/14 files")
		engine(b, s[1], 400*time.Millisecond, "13/14 files")
		t0 := time.Now()
		b.Do(func(b *viz.Board) {
			s[2].State, b.Owner, b.Dates, b.Scan, b.Post = viz.Running, s[2], nil, nil, nil
			b.Addf("Searching Direct search ...")
		})
		const first, size = 1_200_000_000, 1_060_000_000
		c := dates(b, "alt.binaries.test", "25.12. 14:00", first, size, 0.83, false)
		p := newPost(c+40_000, c+48_000, 14, 6136)
		scan(b, "alt.binaries.test", c-700_000, c+660_000, c, p, 40, true, "", nil)
		finish(b, s[2], t0, p, "Direct search")
		b.Logf("   Complete post found in alt.binaries.test: skipping the remaining groups")
		done(b, "Direct search")
	}()
	return b
}

func scenarioLarge() *viz.Board {
	b, s := board("A large post, 120 files, ~100 GB", "NZBIndex", "Binsearch", "Direct search")
	go func() {
		engine(b, s[0], 700*time.Millisecond, "")
		engine(b, s[1], 500*time.Millisecond, "")
		t0 := time.Now()
		b.Do(func(b *viz.Board) {
			s[2].State, b.Owner, b.Dates, b.Scan, b.Post = viz.Running, s[2], nil, nil, nil
			b.Addf("Searching Direct search ...")
		})
		const first, size = 2_000_000_000, 1_400_000_000
		c := dates(b, "alt.binaries.test", "17.12. (whole day)", first, size, 0.31, false)
		p := newPost(c-3_900_000, c-1_100_000, 120, 252_321)
		scan(b, "alt.binaries.test", c-12_000_000, c+12_000_000, c, p, 40, true, "", nil)
		finish(b, s[2], t0, p, "Direct search")
		done(b, "Direct search")
	}()
	return b
}

func scenarioCache() *viz.Board {
	b, s := board("Searched before: date cache and header index", "NZBIndex", "Binsearch", "Direct search")
	go func() {
		engine(b, s[0], 500*time.Millisecond, "")
		engine(b, s[1], 400*time.Millisecond, "")
		t0 := time.Now()
		b.Do(func(b *viz.Board) {
			s[2].State, b.Owner, b.Dates, b.Scan, b.Post = viz.Running, s[2], nil, nil, nil
			b.Addf("Searching Direct search ...")
		})
		const first, size = 1_200_000_000, 1_060_000_000
		c := dates(b, "alt.binaries.test", "31.10.2021", first, size, 0.42, true)
		pos := c + 210_000
		b.Logf("   Header index: post confirmed in alt.binaries.test at article %d, inside the time window", pos)
		p := newPost(pos-3_000, pos+9_000, 84, 19_569)
		startLabel = "where the header index saw the post"
		scan(b, "alt.binaries.test", c-700_000, c+700_000, pos, p, 40, false, "", nil)
		finish(b, s[2], t0, p, "Direct search")
		done(b, "Direct search")
	}()
	return b
}

func scenarioTwo() *viz.Board {
	b, s := board("Two servers: the first lacks a file", "NZBIndex", "Binsearch", "Direct search", "Direct search (block)")
	go func() {
		engine(b, s[0], 500*time.Millisecond, "")
		engine(b, s[1], 400*time.Millisecond, "")
		t0 := time.Now()
		b.Do(func(b *viz.Board) {
			s[2].State, b.Owner, b.Dates, b.Scan, b.Post = viz.Running, s[2], nil, nil, nil
			b.Addf("Searching Direct search ...")
		})
		const first, size = 1_200_000_000, 1_060_000_000
		c := dates(b, "alt.binaries.test", "24.12.", first, size, 0.77, false)
		p := newPost(c-60_000, c-52_000, 18, 6130, 4)
		scan(b, "alt.binaries.test", c-320_000, c+320_000, c, p, 40, false, "", nil)
		finish(b, s[2], t0, p, "Direct search")
		sleep(500 * time.Millisecond)
		t1 := time.Now()
		b.Do(func(b *viz.Board) {
			s[3].State, b.Owner, b.Dates, b.Scan, b.Post = viz.Running, s[3], nil, nil, nil
			b.Addf("Searching Direct search (block) ...")
		})
		b.Logf("   Reading only around the files found before")
		c2 := dates(b, "alt.binaries.test", "around the files found", 3_000_000_000, 900_000_000, 0.55, false)
		p2 := newPost(c2-4_000, c2+4_000, 18, 6130)
		scan(b, "alt.binaries.test", c2-60_000, c2+60_000, c2, p2, 40, false, "only around the files found before", nil)
		finish(b, s[3], t1, p2, "Direct search (block)")
		done(b, "Direct search (block)")
	}()
	return b
}

func scenarioWiden() *viz.Board {
	b, s := board("The link's date is off: a wider window", "NZBIndex", "Binsearch", "Direct search")
	go func() {
		engine(b, s[0], 500*time.Millisecond, "")
		engine(b, s[1], 400*time.Millisecond, "")
		t0 := time.Now()
		b.Do(func(b *viz.Board) {
			s[2].State, b.Owner, b.Dates, b.Scan, b.Post = viz.Running, s[2], nil, nil, nil
			b.Addf("Searching Direct search ...")
		})
		const first, size = 1_200_000_000, 1_060_000_000
		c := dates(b, "alt.binaries.test", "10.12.", first, size, 0.6, false)
		p := newPost(c+1_150_000, c+1_158_000, 14, 6000)
		scan(b, "alt.binaries.test", c-700_000, c+700_000, c, p, 40, false, "", nil)
		b.Logf("   Nothing found in the time window: searching one twice as wide")
		sleep(1500 * time.Millisecond)
		var before []viz.Span
		b.Do(func(b *viz.Board) { before = b.Scan.Read })
		b.Logf("   alt.binaries.test: articles %d to %d were read before: only the rest", c-700_000, c+700_000)
		scan(b, "alt.binaries.test", c-1_400_000, c+1_400_000, c, p, 40, false, "twice as wide, only the new edges", before)
		finish(b, s[2], t0, p, "Direct search")
		done(b, "Direct search")
	}()
	return b
}

var finished = make(chan struct{}, 1)

func done(b *viz.Board, from string) {
	b.Do(func(b *viz.Board) {
		b.End = time.Now()
		b.Addf("Done in %.1f s: Demo from %s -> /home/demo/Downloads/nzb/Demo.nzb", b.End.Sub(b.Start).Seconds(), from)
	})
	sleep(800 * time.Millisecond)
	finished <- struct{}{}
}

func main() {
	fs := flag.NewFlagSet("nzblnk-viz-demo", flag.ExitOnError)
	sp := fs.Float64("speed", 1, "playback speed (2 = twice as fast)")
	wait := fs.Int("wait", 10, "seconds the result stays before the program ends")
	plain := fs.Bool("plain", false, "no colours")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: nzblnk-viz-demo [-speed 1] [-wait 10] [-plain] [new|large|cache|two|widen|all]")
		fs.PrintDefaults()
	}
	fs.Parse(os.Args[1:])
	speed = math.Max(*sp, 0.1)
	which := "new"
	if fs.NArg() > 0 {
		which = fs.Arg(0)
	}
	all := map[string]func() *viz.Board{"new": scenarioNew, "large": scenarioLarge, "cache": scenarioCache,
		"two": scenarioTwo, "widen": scenarioWiden}
	names := []string{which}
	if which == "all" {
		names = []string{"new", "large", "cache", "two", "widen"}
	}
	for i, n := range names {
		f, ok := all[n]
		if !ok {
			fs.Usage()
			os.Exit(2)
		}
		b := f()
		scr := &viz.Screen{Board: b, Out: os.Stdout, Style: viz.Style{Color: !*plain && os.Getenv("NO_COLOR") == ""}, Signals: true}
		scr.Start()
		<-finished
		scr.Stop()
		w := *wait
		if i < len(names)-1 {
			w = min(w, 3)
		}
		for s := w; s > 0; s-- {
			fmt.Printf("\r   closes in %d s ", s)
			time.Sleep(time.Second)
		}
		fmt.Print("\r\x1b[K\n")
	}
}
