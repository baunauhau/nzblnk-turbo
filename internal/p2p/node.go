package p2p

import (
	"context"
	"errors"
	"log/slog"
	"math/bits"
	"net"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/search"
	"github.com/baunauhau/nzblnk-turbo/internal/tiles"
)

// Node connects the index to other computers by their addresses (no lookup of them yet):
// it listens on Listen, if set, and dials each of Dial, again after a while when a
// connection ends. Each connection carries questions both ways, so a computer behind a
// router only dials out and still answers. What each other side has is asked when it
// connects and every HaveEvery.
type Node struct {
	Store *tiles.Store
	// Name: what this side calls itself (a program name, nothing personal)
	Name string
	// Key: every side must give the same, or the connection ends after the hello
	Key string
	// Dates (optional): the date cache folder, its points are given as well
	Dates  string
	Listen string   // host:port to take connections on ("" = none)
	Dial   []string // host:port of the others to dial
	Log    *slog.Logger
	// HaveEvery: how often the others are asked what they have (0 = a minute); Redial: how
	// long to wait before dialing again (0 = 30 s)
	HaveEvery, Redial time.Duration
	// Queue (optional): the days this side has queued to read, told to the others; theirs
	// are asked every QueueEvery (0 = 10 s)
	Queue      func() []tiles.Have
	QueueEvery time.Duration
	// Paused (optional): while true, the others get no days or date points from here
	Paused func() bool

	// in, out: bytes received from and sent to the others (since the start)
	in, out atomic.Int64

	mu    sync.Mutex
	conns map[*conn]bool
	dials map[string]string // address dialed -> why its last try failed ("" = connected)
	addr  string            // where it listens, once it does
}

type conn struct {
	p     *Peer
	addr  string
	out   bool // dialed by this side
	since time.Time
	have  map[TileKey]uint64
	queue map[TileKey]uint64
	dates []DateHave
	asked time.Time
}

func (n *Node) log() *slog.Logger {
	if n.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return n.Log
}

func (n *Node) every() time.Duration {
	if n.HaveEvery > 0 {
		return n.HaveEvery
	}
	return time.Minute
}

// Addr is where the node listens ("" until it does, or if it does not).
func (n *Node) Addr() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.addr
}

// Run connects until ctx ends.
func (n *Node) Run(ctx context.Context) error {
	n.mu.Lock()
	n.conns, n.dials = map[*conn]bool{}, map[string]string{}
	n.mu.Unlock()
	var wg sync.WaitGroup
	defer wg.Wait()
	if n.Listen != "" {
		ln, err := net.Listen("tcp", n.Listen)
		if err != nil {
			return err
		}
		n.mu.Lock()
		n.addr = ln.Addr().String()
		n.mu.Unlock()
		n.log().Info("network listens", "addr", n.addr)
		context.AfterFunc(ctx, func() { ln.Close() })
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				wg.Add(1)
				go func() { defer wg.Done(); n.serve(ctx, c, c.RemoteAddr().String(), false) }()
			}
		}()
	}
	for _, a := range n.Dial {
		wg.Add(1)
		go func() {
			defer wg.Done()
			wait := n.Redial
			if wait <= 0 {
				wait = 30 * time.Second
			}
			for ctx.Err() == nil {
				d := net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
				c, err := d.DialContext(ctx, "tcp", a)
				if err != nil {
					n.setDial(a, err.Error())
				} else {
					n.setDial(a, "")
					n.serve(ctx, c, a, true)
				}
				select {
				case <-ctx.Done():
				case <-time.After(wait):
				}
			}
		}()
	}
	<-ctx.Done()
	n.mu.Lock()
	for c := range n.conns {
		c.p.Close()
	}
	n.mu.Unlock()
	return nil
}

func (n *Node) setDial(a, why string) {
	n.mu.Lock()
	n.dials[a] = why
	n.mu.Unlock()
}

// serve runs one connection: hello, then what the other side has, again every minute.
// Traffic returns the bytes received from and sent to the others since the start.
func (n *Node) Traffic() (in, out int64) { return n.in.Load(), n.out.Load() }

// countConn counts the bytes of a connection into its node's totals.
type countConn struct {
	net.Conn
	n *Node
}

func (c countConn) Read(p []byte) (int, error) {
	k, err := c.Conn.Read(p)
	c.n.in.Add(int64(k))
	return k, err
}

func (c countConn) Write(p []byte) (int, error) {
	k, err := c.Conn.Write(p)
	c.n.out.Add(int64(k))
	return k, err
}

func (n *Node) serve(ctx context.Context, nc net.Conn, addr string, out bool) {
	nc = countConn{nc, n}
	hctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	var opts []Option
	if n.Dates != "" {
		opts = append(opts, WithDates(n.Dates))
	}
	if n.Queue != nil {
		opts = append(opts, WithQueue(n.Queue))
	}
	if n.Paused != nil {
		opts = append(opts, WithPaused(n.Paused))
	}
	p, err := Open(hctx, nc, n.Store, n.Name, n.Key, opts...)
	cancel()
	if err != nil {
		nc.Close()
		n.log().Info("network connection refused", "addr", addr, "out", out, "err", err)
		if out {
			n.setDial(addr, err.Error())
		}
		return
	}
	c := &conn{p: p, addr: addr, out: out, since: time.Now()}
	n.mu.Lock()
	n.conns[c] = true
	n.mu.Unlock()
	n.log().Info("network connected", "addr", addr, "out", out, "name", p.Name)
	defer func() {
		p.Close()
		n.mu.Lock()
		delete(n.conns, c)
		n.mu.Unlock()
		n.log().Info("network connection ended", "addr", addr, "name", p.Name, "err", p.Err())
		if out {
			n.setDial(addr, "connection ended: "+errText(p.Err()))
		}
	}()
	qEvery := n.QueueEvery
	if qEvery <= 0 {
		qEvery = 10 * time.Second
	}
	for {
		if q, err := p.Queue(); err == nil {
			m := map[TileKey]uint64{}
			for _, h := range q {
				m[TileKey{Group: h.Group, Month: h.Month}] |= h.Days
			}
			n.mu.Lock()
			c.queue = m
			n.mu.Unlock()
		} else if p.Err() != nil {
			return
		}
		n.mu.Lock()
		due := time.Since(c.asked) >= n.every()
		n.mu.Unlock()
		if !due {
			select {
			case <-ctx.Done():
				return
			case <-p.Done():
				return
			case <-time.After(min(qEvery, n.every())):
			}
			continue
		}
		if have, err := p.Have(); err == nil {
			m := map[TileKey]uint64{}
			for _, h := range have {
				m[TileKey{Group: h.Group, Month: h.Month}] |= h.Days
			}
			n.mu.Lock()
			c.have, c.asked = m, time.Now()
			n.mu.Unlock()
		} else if p.Err() != nil {
			return
		}
		if ds, err := p.DatesHave(); err == nil {
			n.mu.Lock()
			c.dates = ds
			n.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return
		case <-p.Done():
			return
		case <-time.After(min(qEvery, n.every())):
		}
	}
}

// Queued: the days the connected others have queued to read, per tile.
func (n *Node) Queued() map[TileKey]uint64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := map[TileKey]uint64{}
	for c := range n.conns {
		for k, d := range c.queue {
			out[k] |= d
		}
	}
	return out
}

func errText(err error) string {
	if err == nil {
		return "closed"
	}
	return err.Error()
}

// Have: the days the connected others can give, per tile, and how many of them have any.
func (n *Node) Have() map[TileKey]NetDays {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := map[TileKey]NetDays{}
	for c := range n.conns {
		for k, d := range c.have {
			v := out[k]
			v.Days |= d
			v.Peers++
			out[k] = v
		}
	}
	return out
}

// Peers: the connections and the addresses dialed, for the page.
func (n *Node) Peers() []PeerView {
	n.mu.Lock()
	defer n.mu.Unlock()
	var out []PeerView
	up := map[string]bool{}
	for c := range n.conns {
		days := 0
		for _, d := range c.have {
			days += bits.OnesCount64(d)
		}
		out = append(out, PeerView{Name: c.p.Name, Addr: c.addr, Out: c.out, Up: true, Since: c.since,
			Tiles: len(c.have), Days: days})
		if c.out {
			up[c.addr] = true
		}
	}
	for a, why := range n.dials {
		if !up[a] {
			out = append(out, PeerView{Addr: a, Out: true, Err: why})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Addr < out[j].Addr })
	return out
}

// Fetch takes the names of the days of a tile from the others that have them (the one
// with the most of them first), a few days per question; got says which days came.
func (n *Node) Fetch(ctx context.Context, group, month string, days uint64) (got uint64, recs []tiles.Record, from string, err error) {
	k := TileKey{Group: group, Month: month}
	n.mu.Lock()
	var cs []*conn
	for c := range n.conns {
		if c.have[k]&days != 0 {
			cs = append(cs, c)
		}
	}
	n.mu.Unlock()
	sort.Slice(cs, func(i, j int) bool {
		return bits.OnesCount64(cs[i].have[k]&days) > bits.OnesCount64(cs[j].have[k]&days)
	})
	var names []string
	var last error
	for _, c := range cs {
		want := c.have[k] & days &^ got
		if want == 0 {
			continue
		}
		g, r, err := getDays(ctx, c.p, group, month, want, 8)
		got |= g
		recs = append(recs, r...)
		if g != 0 {
			names = append(names, c.p.Name)
		}
		if err != nil {
			if ctx.Err() != nil {
				return got, recs, strings.Join(names, ", "), ctx.Err()
			}
			last = err
		}
	}
	if got == 0 && last == nil && len(cs) == 0 {
		last = errors.New("no other computer has these days now")
	}
	if got&days == days {
		last = nil
	}
	return got, recs, strings.Join(names, ", "), last
}

// getDays asks for the days at most per at a time, fewer if an answer is too large.
func getDays(ctx context.Context, p *Peer, group, month string, days uint64, per int) (uint64, []tiles.Record, error) {
	var got uint64
	var recs []tiles.Record
	var batch uint64
	flush := func() error {
		if batch == 0 {
			return nil
		}
		g, r, err := p.GetContext(ctx, group, month, batch)
		// one day too large for an answer (a busy day of a big group): in parts by hash,
		// twice as many each time one is still too large
		for parts := 2; err != nil && strings.Contains(err.Error(), errTooLarge) && bits.OnesCount64(batch) == 1 && parts <= maxParts; parts *= 2 {
			g, r, err = p.getParts(ctx, group, month, batch, parts)
		}
		if err != nil && strings.Contains(err.Error(), errTooLarge) && bits.OnesCount64(batch) > 1 {
			// halves
			lo, hi := uint64(0), batch
			for i := 0; i < bits.OnesCount64(batch)/2; i++ {
				b := hi & -hi
				lo, hi = lo|b, hi&^b
			}
			g1, r1, err1 := getDays(ctx, p, group, month, lo, 1<<30)
			g2, r2, err2 := getDays(ctx, p, group, month, hi, 1<<30)
			g, r, err = g1|g2, append(r1, r2...), errors.Join(err1, err2)
		}
		got |= g
		recs = append(recs, r...)
		batch = 0
		return err
	}
	for d := days; d != 0; d &= d - 1 {
		batch |= d & -d
		if bits.OnesCount64(batch) >= per {
			if err := flush(); err != nil {
				return got, recs, err
			}
		}
	}
	return got, recs, flush()
}

// DatesHave: the date points the connected others give, per group and server (the most
// any of them has, and how many have some).
func (n *Node) DatesHave() map[string][]NetDates {
	n.mu.Lock()
	defer n.mu.Unlock()
	type k struct{ g, s string }
	m := map[k]NetDates{}
	for c := range n.conns {
		for _, d := range c.dates {
			v := m[k{d.Group, d.Server}]
			v.Server, v.Points, v.Peers = d.Server, max(v.Points, d.Points), v.Peers+1
			m[k{d.Group, d.Server}] = v
		}
	}
	out := map[string][]NetDates{}
	for key, v := range m {
		out[key.g] = append(out[key.g], v)
	}
	for _, l := range out {
		sort.Slice(l, func(i, j int) bool { return l[i].Server < l[j].Server })
	}
	return out
}

// FetchDates takes the date points of a group on a server from the other that has the
// most of them.
func (n *Node) FetchDates(ctx context.Context, server, group string) ([]search.DatePoint, string, error) {
	n.mu.Lock()
	var best *conn
	most := 0
	for c := range n.conns {
		for _, d := range c.dates {
			if d.Server == server && d.Group == group && d.Points > most {
				best, most = c, d.Points
			}
		}
	}
	n.mu.Unlock()
	if best == nil {
		return nil, "", errors.New("no other computer has date points of it now")
	}
	pts, err := best.p.Dates(ctx, server, group)
	return pts, best.p.Name, err
}
