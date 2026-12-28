package tiles

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/baunauhau/nzblnk-turbo/internal/nntp"
	"github.com/baunauhau/nzblnk-turbo/internal/pool"
)

// GroupList is the largest groups of the first server, for adding a group on the page.
type GroupList struct {
	Server string      `json:"server"`
	At     time.Time   `json:"at,omitzero"` // when the server was asked
	Groups []GroupSize `json:"groups"`
	Error  string      `json:"error,omitempty"`
}

// GroupSize is a group and the articles its server holds (the range of article numbers).
type GroupSize struct {
	Name     string `json:"name"`
	Articles int    `json:"articles"`
}

// groupListAge: how long the list is kept before the server is asked again.
const groupListAge = 24 * time.Hour

// LargestGroups returns the n largest alt.binaries groups of the first server, from the
// file kept in dir while it is younger than a day; else it asks the server (LIST ACTIVE,
// one connection, a few seconds) and keeps the answer. If the server cannot be asked, an
// older list is returned with the error.
func (c *Crawler) LargestGroups(ctx context.Context, dir string, n int) GroupList {
	bs := c.backends()
	if len(bs) == 0 {
		return GroupList{Groups: []GroupSize{}}
	}
	b := bs[0]
	file := filepath.Join(dir, "groups-"+strings.ToLower(filepath.Base(b.Host))+".json")
	var old GroupList
	if raw, err := os.ReadFile(file); err == nil && json.Unmarshal(raw, &old) == nil && old.Server == b.Host {
		if c.now().Sub(old.At) < groupListAge {
			return cut(old, n)
		}
	}
	list, err := c.askGroups(ctx, b)
	if err != nil {
		if old.Groups == nil {
			old.Groups = []GroupSize{}
		}
		old.Server, old.Error = b.Host, err.Error()
		return cut(old, n)
	}
	list.Server, list.At = b.Host, c.now()
	if raw, err := json.Marshal(list); err == nil {
		os.WriteFile(file, raw, 0o644)
	}
	return cut(list, n)
}

func cut(l GroupList, n int) GroupList {
	if len(l.Groups) > n {
		l.Groups = l.Groups[:n]
	}
	return l
}

// askGroups asks the server for its alt.binaries groups, largest first (the 500 largest
// are kept).
// askGroups asks the server for its groups on a connection of the jobs' pool (waiting
// for one if all are busy: one more of our own would be refused when the jobs use all
// the account allows); without a pool (the jobs not started) on a connection of its own.
func (c *Crawler) askGroups(ctx context.Context, b *Backend) (GroupList, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var pl *pool.Pool
	c.mu.Lock()
	for p, host := range c.pools {
		if host == b.Host && (pl == nil || p.Stats().Limit > pl.Stats().Limit) {
			pl = p // (the read lane's: the largest)
		}
	}
	c.mu.Unlock()
	var conn *nntp.Conn
	var err error
	if pl != nil {
		conn, err = pl.Get(ctx, "")
	} else {
		conn, err = nntp.Dial(ctx, b.NNTP)
	}
	if err != nil {
		return GroupList{}, err
	}
	gs, err := conn.Active(ctx, "alt.binaries.*")
	switch {
	case pl == nil:
		conn.Close()
	case conn.Usable():
		pl.Put(conn)
	default:
		pl.Discard(conn)
	}
	if err != nil {
		return GroupList{}, err
	}
	var out []GroupSize
	for _, g := range gs {
		if strings.Count(g.Name, ".") >= 2 && g.Count > 0 { // (not "alt.binaries" itself)
			out = append(out, GroupSize{Name: g.Name, Articles: g.Count})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Articles > out[j].Articles })
	if len(out) > 500 {
		out = out[:500]
	}
	return GroupList{Groups: out}, nil
}
