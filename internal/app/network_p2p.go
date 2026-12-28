//go:build p2p

package app

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/baunauhau/nzblnk-turbo/internal/config"
	"github.com/baunauhau/nzblnk-turbo/internal/p2p"
	"github.com/baunauhau/nzblnk-turbo/internal/tiles"
)

// startNetwork connects the index with the other computers of [network] (by their
// addresses for now). Only in builds with the p2p tag: the network is still a test.
func startNetwork(ctx context.Context, cfg config.Config, env Env, st *tiles.Store, cr *tiles.Crawler, u Console) {
	nw := cfg.Network
	if !nw.On() {
		return
	}
	name := nw.Name
	if name == "" {
		name = "nzblnk-turbo"
	}
	node := &p2p.Node{Store: st, Name: name, Key: nw.Key, Listen: nw.Listen, Dial: nw.Peers, Log: cr.Log,
		Dates: filepath.Join(env.Dirs.Cache, "dates"), // (only to computers with the key: they tell where searches looked)
		Queue: cr.QueuedReads}
	cr.Net = node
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
