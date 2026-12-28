package p2p

import (
	"context"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/search"
	"github.com/baunauhau/nzblnk-turbo/internal/tiles"
)

// Source is the other computers the index takes tiles and date points from (a Node).
type Source interface {
	// Have: the days the others can give now, per tile, and how many of them have any
	Have() map[TileKey]NetDays
	// Fetch takes the names of the days of a tile from the others: got are the days that
	// came, from who gave them
	Fetch(ctx context.Context, group, month string, days uint64) (got uint64, recs []tiles.Record, from string, err error)
	// Peers: the connections, for the page
	Peers() []PeerView
	// DatesHave: the date points the others give, per group, a NetDates per server
	DatesHave() map[string][]NetDates
	// FetchDates takes the date points of a group on a server (as the date cache names
	// it) from the others
	FetchDates(ctx context.Context, server, group string) (pts []search.DatePoint, from string, err error)
}

// Queuer is a Source that also tells what the others have queued to read (optional).
type Queuer interface {
	// Queued: the days the others will read from their news servers (waiting, paused or
	// running), per tile
	Queued() map[TileKey]uint64
}

// NetDates: date points of a group on a server that the network has.
type NetDates struct {
	Server string `json:"server"`
	Points int    `json:"points"` // the most one of the others has
	Here   int    `json:"here"`   // points of it here
	Peers  int    `json:"peers"`
	// Mine: a server configured here (or with the same numbering as one): only its points
	// are of use here
	Mine bool `json:"mine"`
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
