package main

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/baunauhau/nzblnk-turbo/internal/app"
	"github.com/baunauhau/nzblnk-turbo/internal/config"
	"github.com/baunauhau/nzblnk-turbo/internal/p2p"
	"github.com/baunauhau/nzblnk-turbo/internal/tiles"
)

// startNetwork connects the index with the other computers of [network] (by their
// addresses for now): their days and date points come as jobs of their own, and the page
// gets its network part.
func startNetwork(ctx context.Context, cfg config.Config, env app.Env, st *tiles.Store, cr *tiles.Crawler, u app.Console) {
	nw, err := p2p.ParseConfig(cfg.Others["network"])
	if err != nil {
		u.Warn("Network: %v (the network stays off)", err)
		return
	}
	if !nw.On() {
		return
	}
	name := nw.Name
	if name == "" {
		name = "nzblnk-turbo"
	}
	dates := filepath.Join(env.Dirs.Cache, "dates")
	node := &p2p.Node{Store: st, Name: name, Key: nw.Key, Listen: nw.Listen, Dial: nw.Peers, Log: cr.Log,
		Dates: dates, // (only to computers with the key: they tell where searches looked)
		Queue: cr.QueuedReads}
	cr.Network = node.Traffic
	jobs := &p2p.Jobs{C: cr, Net: node, TakeDates: nw.TakeDates, DatesDir: dates, Parallel: nw.Parallel}
	cr.Extras = append(cr.Extras, jobs)
	// the network's pause button: no days copied from the others, none handed out
	node.Paused = func() bool { return cr.LaneHeld(jobs.Name()) }
	go func() {
		if err := node.Run(ctx); err != nil {
			u.Warn("Network: %v", err)
		}
	}()
	what := []string{}
	if nw.Listen != "" {
		what = append(what, "takes connections on "+nw.Listen)
	}
	if len(nw.Peers) > 0 {
		what = append(what, "dials "+strings.Join(nw.Peers, ", "))
	}
	u.Info("Network: %s (as %q)", strings.Join(what, ", "), name)
}
