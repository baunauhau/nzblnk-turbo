package nntp

import (
	"context"
	"net"
	"sync"
	"time"
)

// resolveFor: how long a Resolver keeps the addresses it looked up
const resolveFor = 5 * time.Minute

// Resolver keeps the addresses of a server's name for the connections that share it.
type Resolver struct {
	mu    sync.Mutex
	host  string
	addrs []string
	at    time.Time
	next  int // the address the next connection tries first (they take turns)
	// lookup: net.DefaultResolver.LookupHost (tests replace it)
	lookup func(ctx context.Context, host string) ([]string, error)
}

// dial connects to addr ("host:port"): with a Resolver by the addresses it keeps for host
// (looked up once, again after resolveFor or when none of them answers), else as usual.
func (r *Resolver) dial(ctx context.Context, d *net.Dialer, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if r == nil || err != nil || net.ParseIP(host) != nil {
		return d.DialContext(ctx, "tcp", addr)
	}
	addrs, start, err := r.addresses(ctx, host)
	if err != nil {
		return nil, err
	}
	var last error
	// the connections take the addresses in turn, as the rotating answers of the name
	// server spread them when each looked the name up itself
	for i := range addrs {
		a := addrs[(start+i)%len(addrs)]
		nc, err := d.DialContext(ctx, "tcp", net.JoinHostPort(a, port))
		if err == nil {
			return nc, nil
		}
		last = err
		if ctx.Err() != nil {
			break
		}
	}
	r.forget(host) // none answered: look the name up again next time
	return nil, last
}

func (r *Resolver) addresses(ctx context.Context, host string) ([]string, int, error) {
	r.mu.Lock()
	defer r.mu.Unlock() // (one lookup at a time: the others wait for its answer)
	if r.host == host && len(r.addrs) > 0 && time.Since(r.at) < resolveFor {
		r.next++
		return r.addrs, r.next, nil
	}
	look := r.lookup
	if look == nil {
		look = net.DefaultResolver.LookupHost
	}
	addrs, err := look(ctx, host)
	if err != nil {
		return nil, 0, err
	}
	if len(addrs) == 0 {
		return nil, 0, &net.DNSError{Err: "no addresses", Name: host, IsNotFound: true}
	}
	r.host, r.addrs, r.at, r.next = host, addrs, time.Now(), 0
	return addrs, 0, nil
}

func (r *Resolver) forget(host string) {
	r.mu.Lock()
	if r.host == host {
		r.addrs = nil
	}
	r.mu.Unlock()
}
