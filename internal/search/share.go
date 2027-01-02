package search

import (
	"sync"
	"time"
)

// variables only so that tests can shorten them (ported from the fork's share.go)
var (
	// shareSampleAfter: a scan that still has unsent ranges after this time lets the
	// scans behind it read their samples
	shareSampleAfter = 3 * time.Second
	shareNextAfter   = time.Second // the next scan starts this long after the last one at the earliest
	shareGate        = 25 * time.Millisecond
)

// parallelGroups: FindRequest.ParallelGroups for every search (set in a bench build only,
// until it is measured live)
var parallelGroups = false

const sampleChunks = 100 // a window of at most this many chunks is its own sample

// ConnShare divides the connections between scans of several groups that run at the same
// time. Nothing has to be judged slow for that:
//
//   - connections the first scan has no work for go to the next one. A small group the
//     server hardly answers has all its ranges out at once and then only waits
//   - a scan that still has ranges to send after shareSampleAfter gives up to half of its
//     connections to the samples of the next one (the coarse probe grid, or a small window)
//   - the scan that found the post comes first from then on
type ConnShare struct {
	mu        sync.Mutex
	total     int
	lanes     []*ShareLane
	more      bool // further scans are waiting to be started
	lastStart time.Time
}

// ShareLane is one scan's place in a ConnShare, in the order they were added.
type ShareLane struct {
	share   *ConnShare
	busy    int // requests out, answers read out after the end included
	started time.Time
	pending bool // has ranges not sent yet
	sample  int  // samples not sent yet
	hit     bool
	ended   bool
	refused time.Time // the last request the share refused (another scan's turn)
}

// NewConnShare divides total connections.
func NewConnShare(total int) *ConnShare { return &ConnShare{total: max(total, 1)} }

// Lane adds a scan behind the ones added before.
func (s *ConnShare) Lane() *ShareLane {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := &ShareLane{share: s, started: time.Now(), pending: true}
	s.lanes = append(s.lanes, l)
	s.lastStart = l.started
	return l
}

// SetMore tells whether further scans wait to be started.
func (s *ConnShare) SetMore(more bool) {
	s.mu.Lock()
	s.more = more
	s.mu.Unlock()
}

// Spare reports whether another scan would get connections now.
func (s *ConnShare) Spare() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.lastStart) < shareNextAfter {
		return false
	}
	for _, l := range s.lanes {
		if l.hit {
			return false // its connections, and the others can be searched in the post's time only
		}
		if l.ended || !l.pending {
			continue
		}
		if time.Since(l.started) < shareSampleAfter {
			return false
		}
	}
	return true
}

// End takes the scan out; connections still reading its answers stay counted.
func (l *ShareLane) End() {
	l.share.mu.Lock()
	l.ended, l.pending, l.sample, l.hit = true, false, 0, false
	l.share.mu.Unlock()
}

// Hit reports whether the scan found articles of the post.
func (l *ShareLane) Hit() bool {
	l.share.mu.Lock()
	defer l.share.mu.Unlock()
	return l.hit
}

func (l *ShareLane) setHit() {
	l.share.mu.Lock()
	l.hit = !l.ended
	l.share.mu.Unlock()
}

// acquire takes a connection for one request if it is this scan's turn.
func (l *ShareLane) acquire(pending bool, sample int) bool {
	s := l.share
	s.mu.Lock()
	defer s.mu.Unlock()
	if !l.ended {
		l.pending, l.sample = pending, sample
	}
	busy := 0
	for _, o := range s.lanes {
		busy += o.busy
	}
	if busy >= s.total || !l.turn(s.total-busy) {
		l.refused = time.Now()
		return false
	}
	l.refused = time.Time{}
	l.busy++
	return true
}

// waiting: the scan is held back by the share right now, while other scans read (not a
// stall of its own).
func (l *ShareLane) waiting() bool {
	s := l.share
	s.mu.Lock()
	defer s.mu.Unlock()
	if l.refused.IsZero() || time.Since(l.refused) > time.Second {
		return false
	}
	for _, o := range s.lanes {
		if o != l && o.busy > 0 {
			return true
		}
	}
	return false
}

func (l *ShareLane) release() {
	l.share.mu.Lock()
	l.busy--
	l.share.mu.Unlock()
}

// before: l gets connections ahead of o. Holds share.mu.
func (l *ShareLane) before(o *ShareLane) bool {
	if l.hit != o.hit {
		return l.hit
	}
	for _, x := range l.share.lanes {
		if x == l || x == o {
			return x == l
		}
	}
	return false
}

// sampling: l reads its samples although the scan o before it still has work. Holds share.mu.
func (l *ShareLane) sampling(o *ShareLane) bool {
	return l.sample > 0 && !o.hit && l.busy < l.share.total/2 && time.Since(o.started) >= shareSampleAfter
}

// turn: see ConnShare. Holds share.mu.
func (l *ShareLane) turn(free int) bool {
	s := l.share
	half := s.total / 2
	behind := s.more // another scan could use connections
	for _, o := range s.lanes {
		if o == l || o.ended {
			continue
		}
		if o.before(l) {
			if o.pending && !l.sampling(o) {
				return false
			}
			if free <= s.total/8 { // left for its copies and retries
				return false
			}
			continue
		}
		behind = behind || o.pending
		if l.pending && o.pending && o.sample > 0 && !l.hit && time.Since(l.started) >= shareSampleAfter &&
			l.busy >= s.total-min(half, o.busy+o.sample) {
			return false // its samples first
		}
	}
	// at its end a scan only sends copies of silent requests: not with every connection
	return l.pending || !behind || l.busy < max(half, 1)
}
