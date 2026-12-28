package tiles

import (
	"context"
	"time"
)

// Network is the other computers the index takes tiles from (package p2p).
type Network interface {
	// Have: the days the others can give now, per tile, and how many of them have any
	Have() map[TileKey]NetDays
	// Fetch takes the names of the days of a tile from the others: got are the days that
	// came, from who gave them
	Fetch(ctx context.Context, group, month string, days uint64) (got uint64, recs []Record, from string, err error)
	// Peers: the connections, for the page
	Peers() []PeerView
}

// TileKey is a group's month.
type TileKey struct{ Group, Month string }

// NetDays: the days of a tile on the network, and how many computers have some of them.
type NetDays struct {
	Days  uint64
	Peers int
}

// PeerView is another computer as the page shows it.
type PeerView struct {
	Name  string    `json:"name,omitempty"` // what it calls itself
	Addr  string    `json:"addr"`
	Out   bool      `json:"out"` // dialed by this side
	Up    bool      `json:"up"`
	Since time.Time `json:"since,omitzero"`
	Tiles int       `json:"tiles"` // months it has days of
	Days  int       `json:"days"`
	Err   string    `json:"err,omitempty"` // why the last try failed
}
