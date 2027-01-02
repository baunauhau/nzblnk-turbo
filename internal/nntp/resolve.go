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
	addrs, err := r.addresses(ctx, host)
	if err != nil {
		return nil, err
	}
	var last error
	for _, a := range addrs {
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

func (r *Resolver) addresses(ctx context.Context, host string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock() // (one lookup at a time: the others wait for its answer)
	if r.host == host && len(r.addrs) > 0 && time.Since(r.at) < resolveFor {
		return r.addrs, nil
	}
	look := r.lookup
	if look == nil {
		look = net.DefaultResolver.LookupHost
	}
	addrs, err := look(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, &net.DNSError{Err: "no addresses", Name: host, IsNotFound: true}
	}
	r.host, r.addrs, r.at = host, addrs, time.Now()
	return addrs, nil
}

func (r *Resolver) forget(host string) {
	r.mu.Lock()
	if r.host == host {
		r.addrs = nil
	}
	r.mu.Unlock()
}
