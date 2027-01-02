package nntp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Errors a caller acts on.
var (
	// ErrTooManyConnections: the server refused the connection (502/482); wait and retry.
	ErrTooManyConnections = errors.New("nntp: too many connections")
	// ErrNoGreeting: the server closed the connection before its greeting (some do so
	// instead of 502 when an account has too many connections).
	ErrNoGreeting = errors.New("nntp: closed before the greeting")
	// ErrAuth: the server rejected the login.
	ErrAuth = errors.New("nntp: authentication failed")
	// ErrNoGroup: the group does not exist.
	ErrNoGroup = errors.New("nntp: no such group")
	// ErrAborted: the connection was aborted (Abort or a cancelled context); discard it.
	ErrAborted = errors.New("nntp: connection aborted")
	// ErrBroken: the connection is out of sync or closed; discard it.
	ErrBroken = errors.New("nntp: connection broken")
	// ErrBadCommand: a command with a line break or NUL in it (a group name from a link,
	// say) is not sent: the rest of the line would reach the server as a command of its own
	ErrBadCommand = errors.New("nntp: a line break in a command: not sent")
)

// ProtocolError is an unexpected status line.
type ProtocolError struct {
	Code int
	Line string
}

func (e *ProtocolError) Error() string { return "nntp: unexpected answer: " + e.Line }

// Config describes how to reach and log in to a server.
type Config struct {
	Addr       string // host:port
	TLS        bool
	ServerName string // for TLS; empty = host of Addr
	User, Pass string // empty User = no login
	Compress   bool   // ask for XFEATURE COMPRESS GZIP TERMINATOR
	// Resolver (nil = a lookup per connection) looks the server's name up once for all the
	// connections that share it (a pool): a slow lookup then costs once, not per connection
	Resolver    *Resolver
	DialTimeout time.Duration
	// CommandTimeout: the most a simple command (login, GROUP, DATE, STAT) may wait for
	// its answer; a connection that dies meanwhile would else block until the system
	// gives up on it (about 15 minutes on Linux). Default 30 s. Data requests are watched
	// for stalls by the caller instead.
	CommandTimeout time.Duration
	// TLSConfig overrides the TLS settings (tests); nil = system roots.
	TLSConfig *tls.Config
	// Counter, if set, adds every byte received (as on the line: compressed, with TLS
	// overhead left out), e.g. for a quota
	Counter *atomic.Int64
}

// Conn is one NNTP connection. It is not safe for concurrent requests, but Abort and
// LastData may be called from any goroutine.
type Conn struct {
	nc         net.Conn
	r          *bufio.Reader
	w          *bufio.Writer
	terminator bool // compression with TERMINATOR is active
	// lastSum: the checksum of the last compressed answer (a server may send it twice)
	lastSum []byte
	inf     *inflater // for the compressed answers, kept between them
	// xzhdr, xzver: the server refused XFEATURE COMPRESS but offers these compressed
	// variants of XHDR and XOVER (see xz.go); they are used instead
	xzhdr, xzver bool
	group        string
	lastData     atomic.Int64 // unix nanos of the last byte received
	counter      *atomic.Int64
	aborted      atomic.Bool
	broken       bool
	ended        bool // broken by the server (it closed or reset the connection)
	closeOnce    sync.Once
	timeout      time.Duration // CommandTimeout
	// noSum: the checksums of compressed answers are skipped, not computed (with TLS,
	// which guards the bytes already; computing them was a twentieth of the CPU)
	noSum bool
}

// Dial connects, reads the greeting, logs in and switches on compression if asked for and
// offered. A server that refuses compression is used uncompressed.
func Dial(ctx context.Context, cfg Config) (*Conn, error) {
	d := net.Dialer{Timeout: cfg.DialTimeout}
	if d.Timeout == 0 {
		d.Timeout = 30 * time.Second
	}
	nc, err := cfg.Resolver.dial(ctx, &d, cfg.Addr)
	if err != nil {
		return nil, err
	}
	if cfg.TLS {
		tc := cfg.TLSConfig
		if tc == nil {
			tc = &tls.Config{}
		}
		tc = tc.Clone()
		if tc.ServerName == "" {
			tc.ServerName = cfg.ServerName
			if tc.ServerName == "" {
				tc.ServerName, _, _ = net.SplitHostPort(cfg.Addr)
			}
		}
		tlsConn := tls.Client(nc, tc)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			nc.Close()
			return nil, err
		}
		nc = tlsConn
	}
	c := &Conn{nc: nc, w: bufio.NewWriterSize(nc, 4096), timeout: cfg.CommandTimeout, counter: cfg.Counter, noSum: cfg.TLS}
	if c.timeout <= 0 {
		c.timeout = 30 * time.Second
	}
	c.r = bufio.NewReaderSize(&dataReader{c: c}, 64*1024)
	c.lastData.Store(time.Now().UnixNano())
	stop := context.AfterFunc(ctx, c.Abort)
	defer stop()
	c.nc.SetDeadline(time.Now().Add(c.timeout))
	err = c.handshake(cfg)
	c.nc.SetDeadline(time.Time{})
	if err != nil {
		c.nc.Close()
		if c.aborted.Load() {
			return nil, ErrAborted
		}
		return nil, err
	}
	return c, nil
}

func (c *Conn) handshake(cfg Config) error {
	if _, err := c.r.Peek(1); errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET) {
		c.broken = true
		return fmt.Errorf("%w: %v", ErrNoGreeting, err)
	}
	code, line, err := c.status()
	if err != nil {
		return err
	}
	switch code {
	case 200, 201:
	case 502, 482:
		return ErrTooManyConnections
	default:
		return &ProtocolError{code, line}
	}
	if cfg.User != "" {
		code, line, err = c.cmd("AUTHINFO USER " + cfg.User)
		if err != nil {
			return err
		}
		if code == 381 {
			code, line, err = c.cmd("AUTHINFO PASS " + cfg.Pass)
			if err != nil {
				return err
			}
		}
		switch code {
		case 281:
		case 481:
			return ErrAuth
		case 502, 482:
			return ErrTooManyConnections
		default:
			return &ProtocolError{code, line}
		}
	}
	if cfg.Compress {
		code, _, err = c.cmd("XFEATURE COMPRESS GZIP TERMINATOR")
		if err != nil {
			return err
		}
		c.terminator = code == 290
		if !c.terminator {
			if err := c.xzCapabilities(); err != nil {
				return err
			}
		}
	}
	return nil
}

// dataReader feeds the bufio.Reader from the network and notes when data arrived.
type dataReader struct{ c *Conn }

func (d *dataReader) Read(p []byte) (int, error) {
	n, err := d.c.nc.Read(p)
	if n > 0 {
		d.c.lastData.Store(time.Now().UnixNano())
		if d.c.counter != nil {
			d.c.counter.Add(int64(n))
		}
	}
	return n, err
}

// Compressed reports whether answers are compressed.
func (c *Conn) Compressed() bool { return c.terminator || c.xzhdr || c.xzver }

// RemoteAddr is the server's address of the connection (host:port), for logs.
func (c *Conn) RemoteAddr() string { return c.nc.RemoteAddr().String() }

// LastData is when the last byte arrived; a caller aborts a connection that has been
// silent too long during a request.
func (c *Conn) LastData() time.Time { return time.Unix(0, c.lastData.Load()) }

// Abort closes the connection at once, also while another goroutine reads from it; that
// read then fails with ErrAborted. The connection cannot be used again.
func (c *Conn) Abort() {
	c.aborted.Store(true)
	c.closeOnce.Do(func() { c.nc.Close() })
}

// Close says goodbye and closes the connection.
func (c *Conn) Close() error {
	if !c.aborted.Load() && !c.broken {
		c.nc.SetDeadline(time.Now().Add(2 * time.Second))
		c.cmd("QUIT")
	}
	var err error
	c.closeOnce.Do(func() { err = c.nc.Close() })
	return err
}

// Ended reports whether the server ended the connection (closed or reset it): it no longer
// counts it, unlike one we cut or that timed out.
func (c *Conn) Ended() bool { return c.ended && !c.aborted.Load() }

// Usable reports whether further requests may be sent.
func (c *Conn) Usable() bool { return !c.aborted.Load() && !c.broken }

func (c *Conn) fail(err error) error {
	if c.aborted.Load() {
		return ErrAborted
	}
	c.broken = true
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) {
		c.ended = true
	}
	if errors.Is(err, ErrBroken) {
		return err
	}
	return fmt.Errorf("%w: %v", ErrBroken, err)
}

func (c *Conn) status() (int, string, error) {
	// a second copy of the checksum of the compressed answer before (a status always
	// follows one: it is waited for anyway); the checksum may hold "\n"
	if sum := c.lastSum; sum != nil {
		c.lastSum = nil
		if p, err := c.r.Peek(len(sum)); err == nil && bytes.Equal(p, sum) {
			c.r.Discard(len(sum))
		}
	}
	line, err := c.r.ReadString('\n')
	if err != nil {
		return 0, "", c.fail(err)
	}
	line = strings.TrimRight(line, "\r\n")
	if len(line) < 3 {
		return 0, line, c.fail(fmt.Errorf("short status %q", line))
	}
	code, err := strconv.Atoi(line[:3])
	if err != nil {
		return 0, line, c.fail(fmt.Errorf("bad status %q", line))
	}
	return code, line, nil
}

func (c *Conn) send(cmds ...string) error {
	if !c.Usable() {
		if c.aborted.Load() {
			return ErrAborted
		}
		return ErrBroken
	}
	for _, s := range cmds {
		if strings.ContainsAny(s, "\r\n\x00") { // one command per line, always
			word, _, _ := strings.Cut(s, " ") // not the rest: it may be a password
			return fmt.Errorf("%w (%.20q)", ErrBadCommand, word)
		}
	}
	for _, s := range cmds {
		c.w.WriteString(s)
		c.w.WriteString("\r\n")
	}
	if err := c.w.Flush(); err != nil {
		return c.fail(err)
	}
	return nil
}

func (c *Conn) cmd(s string) (int, string, error) {
	c.nc.SetDeadline(time.Now().Add(c.timeout))
	defer c.nc.SetDeadline(time.Time{})
	if err := c.send(s); err != nil {
		return 0, "", err
	}
	return c.status()
}

// GroupInfo is the answer to GROUP.
type GroupInfo struct {
	Name        string
	Count       int
	First, Last int
}

// Group selects a group.
func (c *Conn) Group(name string) (GroupInfo, error) {
	code, line, err := c.cmd("GROUP " + name)
	if err != nil {
		return GroupInfo{}, err
	}
	switch code {
	case 211:
	case 411:
		return GroupInfo{}, ErrNoGroup
	default:
		return GroupInfo{}, &ProtocolError{code, line}
	}
	f := strings.Fields(line)
	if len(f) < 5 {
		return GroupInfo{}, &ProtocolError{code, line}
	}
	g := GroupInfo{Name: f[4]}
	g.Count, _ = strconv.Atoi(f[1])
	g.First, _ = strconv.Atoi(f[2])
	g.Last, _ = strconv.Atoi(f[3])
	c.group = name
	return g, nil
}

// Active lists the groups that match pattern (a wildmat such as "alt.binaries.*"; ""
// = all) with their article ranges (LIST ACTIVE). Count is the size of the range.
func (c *Conn) Active(ctx context.Context, pattern string) (out []GroupInfo, err error) {
	defer c.abortOnDone(ctx, &err)()
	q := "LIST ACTIVE"
	if pattern != "" {
		q += " " + pattern
	}
	c.nc.SetDeadline(time.Now().Add(4 * c.timeout))
	defer c.nc.SetDeadline(time.Time{})
	if err := c.send(q); err != nil {
		return nil, err
	}
	code, line, err := c.status()
	if err != nil {
		return nil, err
	}
	if code != 215 {
		return nil, &ProtocolError{code, line}
	}
	add := func(l []byte) error {
		f := strings.Fields(string(l)) // name high low status
		if len(f) < 3 {
			return nil
		}
		hi, err1 := strconv.Atoi(f[1])
		lo, err2 := strconv.Atoi(f[2])
		if err1 != nil || err2 != nil {
			return nil
		}
		g := GroupInfo{Name: f[0], First: lo, Last: hi}
		if hi >= lo {
			g.Count = hi - lo + 1
		}
		out = append(out, g)
		return nil
	}
	if strings.Contains(line, "[COMPRESS=GZIP]") {
		err = c.readCompressed(add)
	} else {
		err = c.readPlain(add)
	}
	return out, err
}

// CurrentGroup is the group selected last ("" = none).
func (c *Conn) CurrentGroup() string { return c.group }

// Date asks the server for its time (also a cheap check that the connection works).
func (c *Conn) Date() (time.Time, error) {
	code, line, err := c.cmd("DATE")
	if err != nil {
		return time.Time{}, err
	}
	if code != 111 || len(line) < 18 {
		return time.Time{}, &ProtocolError{code, line}
	}
	return time.Parse("20060102150405", line[4:18])
}

// Body returns the body of article number n in the current group (lines without their
// line ends, dots unstuffed), at most max bytes; ok false when the article does not exist.
func (c *Conn) Body(ctx context.Context, n, max int) (lines [][]byte, ok bool, err error) {
	defer c.abortOnDone(ctx, &err)()
	c.nc.SetDeadline(time.Now().Add(4 * c.timeout))
	defer c.nc.SetDeadline(time.Time{})
	if err := c.send("BODY " + strconv.Itoa(n)); err != nil {
		return nil, false, err
	}
	code, line, err := c.status()
	if err != nil {
		return nil, false, err
	}
	switch code {
	case 222:
	case 423, 430:
		return nil, false, nil
	default:
		return nil, false, &ProtocolError{code, line}
	}
	size := 0
	read := func(l []byte) error {
		size += len(l) + 2
		if size > max {
			return errTooLong
		}
		lines = append(lines, append([]byte(nil), l...))
		return nil
	}
	if strings.Contains(line, "[COMPRESS=GZIP]") {
		err = c.readCompressed(read)
	} else {
		err = c.readPlain(read)
	}
	if err != nil {
		return nil, false, err
	}
	return lines, true, nil
}

// errTooLong: an article longer than asked for (read to its end all the same)
var errTooLong = errors.New("nntp: article longer than asked for")

// Stat reports whether article number n exists in the current group.
func (c *Conn) Stat(n int) (bool, error) {
	code, line, err := c.cmd("STAT " + strconv.Itoa(n))
	if err != nil {
		return false, err
	}
	switch code {
	case 223:
		return true, nil
	case 423, 430:
		return false, nil
	}
	return false, &ProtocolError{code, line}
}
