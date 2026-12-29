// Package p2p shares the local index with other computers: which days of which groups'
// months they have read, the names of those days, and a search by hash prefix. The
// protocol runs over any stream (a TCP or libp2p connection): one JSON line per request
// and per answer. Both sides ask over the same connection: a computer behind a router
// dials out, and the other one asks back through it (no port needs to be open there).
//
// Only days read by the index (or received) are given away; the names and times a search
// saw stay on the computer, as they tell what was searched. A search asks with the first 16
// bits of a hash only, so the other side does not learn which name it looks for.
package p2p

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"regexp"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/index"
	"github.com/baunauhau/nzblnk-turbo/internal/search"
	"github.com/baunauhau/nzblnk-turbo/internal/tiles"
)

// Version of the protocol.
const Version = 1

// Limits of one line: requests are small, answers may carry the names of a busy day.
const (
	maxRequest = 64 << 10
	maxGroups  = 64
	recordLen  = 10
)

var (
	safeGroup = regexp.MustCompile(`^[a-z0-9][a-z0-9._+-]{0,200}$`)
	safeMonth = regexp.MustCompile(`^(19|20)\d\d-(0[1-9]|1[0-2])$`)
)

type request struct {
	ID      int      `json:"id"`
	Op      string   `json:"op"` // hello, have, get, find
	Version int      `json:"version,omitempty"`
	Name    string   `json:"name,omitempty"` // hello: who asks (a program name, nothing personal)
	Key     string   `json:"key,omitempty"`  // hello: the key both sides were given
	Groups  []string `json:"groups,omitempty"`
	Group   string   `json:"group,omitempty"`
	Month   string   `json:"month,omitempty"`
	Days    uint64   `json:"days,omitempty"`
	Prefix  uint16   `json:"prefix,omitempty"`
	Server  string   `json:"server,omitempty"` // dates: the server of the points
	// get: only the names whose hash, in Parts (a power of two, at most maxParts) equal
	// ranges, falls into range Part (a busy day too large for one answer comes in parts)
	Part  int `json:"part,omitempty"`
	Parts int `json:"parts,omitempty"`
}

// maxAnswer: the longest line (a variable for the tests)
var maxAnswer = 64 << 20

// maxParts: the most parts a day's names are asked for in
const maxParts = 64

// DateHave: date points of a group on a server (the folder name of the date cache).
type DateHave struct {
	Server string `json:"server"`
	Group  string `json:"group"`
	Points int    `json:"points"`
}

type answer struct {
	Re      int               `json:"re"`
	Error   string            `json:"error,omitempty"`
	Version int               `json:"version,omitempty"`
	Name    string            `json:"name,omitempty"`
	Have    []tiles.Have      `json:"have,omitempty"`
	Days    uint64            `json:"days,omitempty"`
	Records string            `json:"records,omitempty"` // base64 of 10-byte records
	Hits    []tiles.PrefixHit `json:"hits,omitempty"`
	Dates   []DateHave        `json:"dates,omitempty"`
	Points  [][2]int64        `json:"points,omitempty"` // article, unix time
	Parts   int               `json:"parts,omitempty"`  // get: the parts the names were cut in (0 = all names)
}

// inPart: the hash falls into part of parts (a power of two). The hash is mixed first
// (splitmix64's finish): names alike differ mostly in the low bits of their FNV hash, and
// the parts would be very unequal by the top bits.
func inPart(hash uint64, part, parts int) bool {
	if parts <= 1 {
		return true
	}
	h := hash
	h = (h ^ h>>30) * 0xbf58476d1ce4e5b9
	h = (h ^ h>>27) * 0x94d049bb133111eb
	h ^= h >> 31
	return int(h>>(64-bits.TrailingZeros(uint(parts)))) == part
}

var safeServer = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,200}$`)

// Option sets up what a Peer gives besides the tiles.
type Option func(*Peer)

// WithQueue tells the others the days this index has queued to read (Crawler.QueuedReads).
func WithQueue(f func() []tiles.Have) Option { return func(p *Peer) { p.queue = f } }

// WithDates gives the date points of the date cache in dir (index.DateCache) as well.
// They come from the searches too (where a search looked tells what it looked for): give
// them only to computers of your own.
func WithDates(dir string) Option { return func(p *Peer) { p.dates = dir } }

// ErrPaused: this side's network is paused; it hands out no days or date points meanwhile.
var ErrPaused = errors.New("p2p: paused on the other side")

// WithPaused: while paused() is true, this side answers what it has, but hands out no
// days and no date points (ErrPaused).
func WithPaused(paused func() bool) Option { return func(p *Peer) { p.paused = paused } }

func pack(recs []tiles.Record) string {
	b := make([]byte, len(recs)*recordLen)
	for i, r := range recs {
		binary.BigEndian.PutUint64(b[i*recordLen:], r.Hash)
		binary.BigEndian.PutUint16(b[i*recordLen+8:], r.Minute)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func unpack(s string) ([]tiles.Record, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b)%recordLen != 0 {
		return nil, errors.New("p2p: bad records")
	}
	out := make([]tiles.Record, len(b)/recordLen)
	for i := range out {
		out[i] = tiles.Record{Hash: binary.BigEndian.Uint64(b[i*recordLen:]), Minute: binary.BigEndian.Uint16(b[i*recordLen+8:])}
	}
	return out, nil
}

// readLine reads one line of at most limit bytes.
func readLine(r *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for {
		part, more, err := r.ReadLine()
		if err != nil {
			return nil, err
		}
		line = append(line, part...)
		if len(line) > limit {
			return nil, errors.New("p2p: line too long")
		}
		if !more {
			return line, nil
		}
	}
}

func checkGroups(gs []string) error {
	if len(gs) > maxGroups {
		return errors.New("too many groups")
	}
	for _, g := range gs {
		if !safeGroup.MatchString(g) {
			return fmt.Errorf("bad group %.40q", g)
		}
	}
	return nil
}

// line is either a request (Op set) or an answer (Re set): read first for these two, then
// as the one it is (fields of the same name in both would get lost in one struct).
type line struct {
	ID int    `json:"id"`
	Op string `json:"op"`
	Re int    `json:"re"`
	// (only for the tests' reading)
	Error string `json:"error"`
}

// ErrKey: the other side gave another key, or none.
var ErrKey = errors.New("p2p: wrong key")

// Peer is a connection to another computer: both sides ask and answer over it.
type Peer struct {
	// Name: what the other side calls itself; Version: its protocol
	Name    string
	Version int
	// Timeout of one answer (0 = 60 s)
	Timeout time.Duration

	rw      io.ReadWriteCloser
	st      *tiles.Store
	name    string
	key     string
	dates   string // the date cache folder ("" = none given)
	wmu     sync.Mutex
	w       *bufio.Writer
	mu      sync.Mutex
	nextID  int
	pending map[int]chan answer
	queue   func() []tiles.Have // (WithQueue)
	paused  func() bool         // (WithPaused)
	// maxAnswer: the longest line (maxAnswer when opened)
	maxAnswer int
	greeted   chan struct{} // the other side said hello with the right key
	keyBad    atomic.Bool   // ... or with another key
	done      chan struct{}
	err       error
}

// Open starts the protocol on rw: both sides say hello with their key; it returns once
// the other side's hello came and its own was answered. st answers the other side's
// questions (nil: none are answered, a computer that only asks).
func Open(ctx context.Context, rw io.ReadWriteCloser, st *tiles.Store, name, key string, opts ...Option) (*Peer, error) {
	p := &Peer{rw: rw, st: st, name: name, key: key, w: bufio.NewWriter(rw), pending: map[int]chan answer{}, maxAnswer: maxAnswer,
		greeted: make(chan struct{}), done: make(chan struct{})}
	for _, o := range opts {
		o(p)
	}
	go p.read()
	stop := context.AfterFunc(ctx, func() { p.close(ctx.Err()) })
	defer stop()
	a, err := p.ask(request{Op: "hello", Version: Version, Name: name, Key: key})
	if err != nil {
		p.close(err)
		if a.Error == ErrKey.Error() || p.keyBad.Load() {
			return nil, ErrKey
		}
		return nil, err
	}
	p.Name, p.Version = a.Name, a.Version
	select {
	case <-p.greeted:
	case <-p.done:
		if p.keyBad.Load() {
			return nil, ErrKey
		}
		return nil, p.Err()
	case <-time.After(p.timeout()):
		p.close(errors.New("p2p: no hello from the other side"))
		return nil, p.Err()
	}
	return p, nil
}

func (p *Peer) timeout() time.Duration {
	if p.Timeout > 0 {
		return p.Timeout
	}
	return 60 * time.Second
}

// Done is closed when the connection ends; Err then says why.
func (p *Peer) Done() <-chan struct{} { return p.done }

// Err is why the connection ended (nil while it is open, io.EOF if the other side closed).
func (p *Peer) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

// Close ends the connection.
func (p *Peer) Close() error { p.close(errors.New("p2p: closed")); return nil }

func (p *Peer) close(err error) {
	p.mu.Lock()
	select {
	case <-p.done:
		p.mu.Unlock()
		return
	default:
	}
	p.err = err
	close(p.done)
	p.mu.Unlock()
	p.rw.Close()
}

func (p *Peer) send(v any) error {
	b, _ := json.Marshal(v)
	p.wmu.Lock()
	defer p.wmu.Unlock()
	p.w.Write(b)
	p.w.WriteByte('\n')
	return p.w.Flush()
}

// read takes the lines of the other side: answers go to who asked, questions are
// answered one after another (by one worker: a slow answer does not hold up the reading).
// maxServe: the questions for names (get) of one connection answered at the same time;
// the others wait their turn (each answer can hold up to maxAnswer bytes).
const maxServe = 4

func (p *Peer) read() {
	r := bufio.NewReaderSize(p.rw, 64<<10)
	work := make(chan request, 64)
	answer1 := func(q request) bool {
		a := p.handle(q)
		a.Re = q.ID
		b, _ := json.Marshal(a)
		if len(b) > p.maxAnswer {
			a = answer{Re: q.ID, Error: errTooLarge}
		}
		return p.send(a) == nil
	}
	go func() {
		for q := range work {
			if !answer1(q) {
				return
			}
			if q.Op == "hello" && p.keyBad.Load() {
				time.Sleep(100 * time.Millisecond) // (the answer goes out first)
				p.close(ErrKey)
			}
		}
	}()
	defer close(work)
	serving := make(chan struct{}, maxServe)
	for {
		b, err := readLine(r, p.maxAnswer)
		if err != nil {
			p.close(err)
			return
		}
		var l line
		if json.Unmarshal(b, &l) != nil {
			p.close(errors.New("p2p: bad line"))
			return
		}
		if l.Op != "" {
			var q request
			if len(b) > maxRequest || json.Unmarshal(b, &q) != nil {
				p.close(errors.New("p2p: bad request"))
				return
			}
			if q.Op == "get" && p.greetedNow() {
				// names of days: a few at once, the other side asks for several batches
				select {
				case serving <- struct{}{}:
				case <-p.done:
					return
				}
				go func() {
					defer func() { <-serving }()
					answer1(q)
				}()
				continue
			}
			select {
			case work <- q:
			case <-p.done:
				return
			}
			continue
		}
		var a answer
		if json.Unmarshal(b, &a) != nil {
			p.close(errors.New("p2p: bad answer"))
			return
		}
		p.mu.Lock()
		ch := p.pending[a.Re]
		delete(p.pending, a.Re)
		p.mu.Unlock()
		if ch != nil {
			ch <- a
		}
	}
}

const errTooLarge = "answer too large: ask for fewer days"

// greetedNow: the other side said hello with the right key.
func (p *Peer) greetedNow() bool {
	select {
	case <-p.greeted:
		return true
	default:
		return false
	}
}

// handle answers one question of the other side; nothing but hello before a hello with
// the right key.
func (p *Peer) handle(q request) answer {
	if q.Op == "hello" {
		if subtle.ConstantTimeCompare([]byte(q.Key), []byte(p.key)) != 1 {
			p.keyBad.Store(true)
			return answer{Error: ErrKey.Error()}
		}
		select {
		case <-p.greeted:
		default:
			close(p.greeted)
		}
		return answer{Version: Version, Name: p.name}
	}
	select {
	case <-p.greeted:
	default:
		return answer{Error: "say hello first"}
	}
	if (q.Op == "get" || q.Op == "dates") && p.paused != nil && p.paused() {
		return answer{Error: ErrPaused.Error()}
	}
	switch q.Op {
	case "queue":
		if p.queue == nil {
			return answer{}
		}
		return answer{Have: p.queue()}
	case "dates_have":
		if p.dates == "" {
			return answer{}
		}
		var out []DateHave
		for sv, gs := range index.Servers(p.dates) {
			for g, n := range gs {
				if safeServer.MatchString(sv) && safeGroup.MatchString(g) {
					out = append(out, DateHave{Server: sv, Group: g, Points: n})
				}
			}
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].Group != out[j].Group {
				return out[i].Group < out[j].Group
			}
			return out[i].Server < out[j].Server
		})
		return answer{Dates: out}
	case "dates":
		if p.dates == "" {
			return answer{Error: "no date points given here"}
		}
		if !safeServer.MatchString(q.Server) || !safeGroup.MatchString(q.Group) {
			return answer{Error: "bad server or group"}
		}
		pts := index.NewDateCache(p.dates, q.Server).Points(q.Group)
		sort.Slice(pts, func(i, j int) bool { return pts[i].Article < pts[j].Article })
		out := make([][2]int64, 0, len(pts))
		for _, pt := range pts {
			out = append(out, [2]int64{int64(pt.Article), pt.Date.Unix()})
		}
		return answer{Points: out}
	}
	if p.st == nil {
		return answer{Error: "this side answers nothing"}
	}
	return handle(p.st, q)
}

func (p *Peer) ask(q request) (answer, error) { return p.askCtx(context.Background(), q) }

func (p *Peer) askCtx(ctx context.Context, q request) (answer, error) {
	ch := make(chan answer, 1)
	p.mu.Lock()
	p.nextID++
	q.ID = p.nextID
	p.pending[q.ID] = ch
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.pending, q.ID)
		p.mu.Unlock()
	}()
	if err := p.send(q); err != nil {
		p.close(err)
		return answer{}, err
	}
	select {
	case a := <-ch:
		if a.Error != "" {
			return a, fmt.Errorf("p2p: %s", a.Error)
		}
		return a, nil
	case <-p.done:
		return answer{}, p.Err()
	case <-ctx.Done():
		return answer{}, ctx.Err()
	case <-time.After(p.timeout()):
		return answer{}, errors.New("p2p: no answer in time")
	}
}

func handle(st *tiles.Store, q request) answer {
	switch q.Op {
	case "have":
		if err := checkGroups(q.Groups); err != nil {
			return answer{Error: err.Error()}
		}
		have, err := st.Shared(q.Groups...)
		if err != nil {
			return answer{Error: "cannot list"}
		}
		return answer{Have: have}
	case "get":
		if !safeGroup.MatchString(q.Group) || !safeMonth.MatchString(q.Month) || q.Days == 0 {
			return answer{Error: "bad group, month or days"}
		}
		if q.Parts != 0 && (q.Parts < 2 || q.Parts > maxParts || q.Parts&(q.Parts-1) != 0 || q.Part < 0 || q.Part >= q.Parts) {
			return answer{Error: "bad part"}
		}
		days, recs, err := st.DayRecords(q.Group, q.Month, q.Days)
		if err != nil {
			return answer{Error: "cannot read"}
		}
		if q.Parts > 1 {
			keep := recs[:0]
			for _, r := range recs {
				if inPart(r.Hash, q.Part, q.Parts) {
					keep = append(keep, r)
				}
			}
			recs = keep
		}
		return answer{Days: days, Records: pack(recs), Parts: q.Parts}
	case "find":
		if len(q.Groups) == 0 {
			return answer{Error: "find needs groups"}
		}
		if err := checkGroups(q.Groups); err != nil {
			return answer{Error: err.Error()}
		}
		hits, err := st.Prefix(q.Groups, q.Prefix)
		if err != nil {
			return answer{Error: "cannot search"}
		}
		return answer{Hits: hits}
	}
	return answer{Error: "unknown request"}
}

// Have returns the days the other side can give (of the groups, or all).
func (c *Peer) Have(groups ...string) ([]tiles.Have, error) {
	a, err := c.ask(request{Op: "have", Groups: groups})
	if err != nil {
		return nil, err
	}
	var out []tiles.Have
	for _, h := range a.Have { // only what can be right
		if safeGroup.MatchString(h.Group) && safeMonth.MatchString(h.Month) {
			if h.Days &= tiles.AllDays(h.Month); h.Days != 0 {
				out = append(out, h)
			}
		}
	}
	return out, nil
}

// Get returns the names of the days of a tile, and which of the days the other side had.
func (c *Peer) Get(group, month string, days uint64) (uint64, []tiles.Record, error) {
	return c.GetContext(context.Background(), group, month, days)
}

// GetContext is Get, given up when ctx ends.
func (c *Peer) GetContext(ctx context.Context, group, month string, days uint64) (uint64, []tiles.Record, error) {
	a, err := c.askCtx(ctx, request{Op: "get", Group: group, Month: month, Days: days})
	if err != nil {
		return 0, nil, err
	}
	recs, err := unpack(a.Records)
	if err != nil {
		return 0, nil, err
	}
	return a.Days & days, recs, nil
}

// getParts returns the names of the days in parts parts (by hash), together: the days
// count as had only if every part came. An earlier version of the other side, which does
// not cut, answers the whole days to the first part.
func (c *Peer) getParts(ctx context.Context, group, month string, days uint64, parts int) (uint64, []tiles.Record, error) {
	had := days
	var recs []tiles.Record
	for part := 0; part < parts; part++ {
		a, err := c.askCtx(ctx, request{Op: "get", Group: group, Month: month, Days: days, Part: part, Parts: parts})
		if err != nil {
			return 0, nil, err
		}
		r, err := unpack(a.Records)
		if err != nil {
			return 0, nil, err
		}
		recs = append(recs, r...)
		had &= a.Days
		if a.Parts != parts { // (all names came at once)
			break
		}
	}
	return had & days, recs, nil
}

// Find returns the names in the groups whose hash begins with prefix.
func (c *Peer) Find(groups []string, prefix uint16) ([]tiles.PrefixHit, error) {
	a, err := c.ask(request{Op: "find", Groups: groups, Prefix: prefix})
	if err != nil {
		return nil, err
	}
	asked := map[string]bool{}
	for _, g := range groups {
		asked[g] = true
	}
	var out []tiles.PrefixHit
	for _, h := range a.Hits {
		if asked[h.Group] && safeMonth.MatchString(h.Month) && uint16(h.Hash>>48) == prefix &&
			h.HashBits > 0 && h.HashBits <= tiles.MaxHashBits && int(h.Minute) < tiles.Days(h.Month)*24*60 {
			out = append(out, h)
		}
	}
	return out, nil
}

// DatesHave lists the date points the other side gives (none if it gives none).
// Queue returns the days the other side has queued to read (none from an earlier version,
// which does not know the question).
func (c *Peer) Queue() ([]tiles.Have, error) {
	a, err := c.ask(request{Op: "queue"})
	if err != nil {
		return nil, err
	}
	var out []tiles.Have
	for _, h := range a.Have {
		if safeGroup.MatchString(h.Group) && safeMonth.MatchString(h.Month) {
			if h.Days &= tiles.AllDays(h.Month); h.Days != 0 {
				out = append(out, h)
			}
		}
	}
	return out, nil
}

func (c *Peer) DatesHave() ([]DateHave, error) {
	a, err := c.ask(request{Op: "dates_have"})
	if err != nil {
		return nil, err
	}
	var out []DateHave
	for _, d := range a.Dates {
		if safeServer.MatchString(d.Server) && safeGroup.MatchString(d.Group) && d.Points > 0 {
			out = append(out, d)
		}
	}
	return out, nil
}

// Dates returns the other side's date points of a group on a server.
func (c *Peer) Dates(ctx context.Context, server, group string) ([]search.DatePoint, error) {
	a, err := c.askCtx(ctx, request{Op: "dates", Server: server, Group: group})
	if err != nil {
		return nil, err
	}
	out := make([]search.DatePoint, 0, len(a.Points))
	for _, pt := range a.Points {
		if pt[0] > 0 && pt[1] > 946684800 && pt[1] < time.Now().Add(48*time.Hour).Unix() { // 2000 .. now
			out = append(out, search.DatePoint{Article: int(pt[0]), Date: time.Unix(pt[1], 0)})
		}
	}
	return out, nil
}
