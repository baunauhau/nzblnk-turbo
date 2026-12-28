package p2p

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// Config is the section [network] of the configuration: the index takes connections on
// Listen and dials Peers (host:port each); every side needs the same Key. Name is what
// this side calls itself to the others.
type Config struct {
	Listen string
	Peers  []string
	Key    string
	Name   string
	// TakeDates: taking a group's days from the network takes its date points too, of the
	// servers configured here (and those with the same numbering): points of other servers
	// are of no use here, their article numbers differ
	TakeDates bool
	// Parallel: the batches of days a fetch asks for at the same time (each answer up to
	// 64 MiB); the other side answers up to 4 at once per connection
	Parallel int
}

// On: a network is set up.
func (c Config) On() bool { return c.Listen != "" || len(c.Peers) > 0 }

// ParseConfig reads [network] (its keys in lower case, as config.Config.Others has them).
func ParseConfig(sec map[string]string) (Config, error) {
	c := Config{Listen: sec["listen"], Key: sec["key"], Name: sec["name"], TakeDates: true, Parallel: DefaultParallel}
	if v := sec["parallel"]; v != "" {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n < 1 || n > 16 {
			return c, fmt.Errorf("[network] parallel: a number from 1 to 16 expected: %q", v)
		}
		c.Parallel = n
	}
	for _, p := range strings.FieldsFunc(sec["peers"], func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
		c.Peers = append(c.Peers, p)
	}
	if v := sec["take_dates"]; v != "" {
		b, err := strconv.ParseBool(strings.ToLower(v))
		if err != nil {
			return c, fmt.Errorf("[network] take_dates: not true or false: %q", v)
		}
		c.TakeDates = b
	}
	if !c.On() {
		return c, nil
	}
	if len(c.Key) < 16 {
		return c, errors.New("[network] key: give every computer the same key of at least 16 characters")
	}
	for _, a := range append([]string{c.Listen}, c.Peers...) {
		if a == "" {
			continue
		}
		if _, port, err := net.SplitHostPort(a); err != nil || port == "" {
			return c, fmt.Errorf("[network] %q: host:port expected (e.g. 127.0.0.1:8091)", a)
		}
	}
	return c, nil
}
