package nntp

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
)

// TestResolverOnce: many connections at once look the name up once; when none of the
// addresses answers, the next connection looks it up again.
func TestResolverOnce(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	var lookups atomic.Int32
	addrs := []string{"127.0.0.1"}
	r := &Resolver{lookup: func(context.Context, string) ([]string, error) { lookups.Add(1); return addrs, nil }}
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := r.dial(context.Background(), &net.Dialer{}, net.JoinHostPort("news.example.invalid", port))
			if err != nil {
				t.Error(err)
				return
			}
			c.Close()
		}()
	}
	wg.Wait()
	if n := lookups.Load(); n != 1 {
		t.Fatalf("%d lookups for 20 connections", n)
	}
	// with several addresses the connections take them in turn
	seen := map[int]int{}
	r2 := &Resolver{lookup: func(context.Context, string) ([]string, error) {
		return []string{"127.0.0.1", "127.0.0.3", "127.0.0.4"}, nil
	}}
	for range 6 {
		_, start, _ := r2.addresses(context.Background(), "news.example.invalid")
		seen[start%3]++
	}
	if len(seen) != 3 {
		t.Fatalf("the connections do not take the addresses in turn: %v", seen)
	}
	ln.Close()
	if _, err := r.dial(context.Background(), &net.Dialer{}, net.JoinHostPort("news.example.invalid", port)); err == nil {
		t.Fatal("dialled a closed port")
	}
	r.lookup = func(context.Context, string) ([]string, error) { lookups.Add(1); return nil, errors.New("down") }
	if _, err := r.dial(context.Background(), &net.Dialer{}, net.JoinHostPort("news.example.invalid", port)); err == nil || lookups.Load() != 2 {
		t.Fatalf("no new lookup after the addresses failed: %v, %d", err, lookups.Load())
	}
	var nilR *Resolver // without one: as before
	if _, err := nilR.dial(context.Background(), &net.Dialer{}, "127.0.0.1:1"); err == nil {
		t.Fatal("port 1 answered")
	}
}
