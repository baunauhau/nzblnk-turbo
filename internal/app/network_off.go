//go:build !p2p

package app

import (
	"context"

	"github.com/baunauhau/nzblnk-turbo/internal/config"
	"github.com/baunauhau/nzblnk-turbo/internal/tiles"
)

// startNetwork: this build has no network (it comes with the p2p build tag).
func startNetwork(ctx context.Context, cfg config.Config, env Env, st *tiles.Store, cr *tiles.Crawler, u Console) {
	if cfg.Network.On() {
		u.Warn("[network] is set, but this build has no network: the section is ignored")
	}
}
