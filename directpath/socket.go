// Package directpath is what the client and the runner do alike for the direct
// route: hold the udp socket it uses, find out how that socket can be reached,
// and check pairs of addresses until one answers
// (docs/superpowers/specs/2026-12-31-direct-route-nat-traversal-design.md §2).
package directpath

import (
	"errors"
	"log/slog"
	"net/netip"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/peer"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/transport"
)

// IdleTimeout is how long the socket stays open with no attempt and no
// connection on it.
const IdleTimeout = 10 * time.Minute

// Socket is one process's (a runner's: one session's) udp socket for the direct
// route. It is opened by the first Acquire and again after an idle close.
type Socket struct {
	// Mode is client for an end that only dials, mutual for one that is dialed.
	Mode   objproto.EndpointMode
	Logger *slog.Logger
	// OnOpen, when set, runs on each socket opened, before anything is received
	// on it that an attempt expects.
	OnOpen func(*transport.UDPSocket)
	// Idle replaces IdleTimeout in tests.
	Idle time.Duration

	mu     sync.Mutex
	cur    *transport.UDPSocket
	users  int
	last   time.Time // when it was last in use
	closed bool
}

var errSocketClosed = errors.New("direct route: this end is shutting down")

// Acquire returns the open socket and keeps it open until release is called,
// and after that while a connection is on it.
func (s *Socket) Acquire() (sock *transport.UDPSocket, release func(), err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, nil, errSocketClosed
	}
	if s.cur == nil {
		log := s.Logger
		if log == nil {
			log = slog.Default()
		}
		u, err := transport.OpenUDPSocket(log, netip.AddrPort{}, s.Mode)
		if err != nil {
			return nil, nil, err
		}
		if s.OnOpen != nil {
			s.OnOpen(u)
		}
		peer.StartEndpointMaintenance(u)
		s.cur = u
		go s.closeWhenIdle(u)
	}
	s.users++
	var once sync.Once
	return s.cur, func() {
		once.Do(func() {
			s.mu.Lock()
			s.users--
			s.last = time.Now()
			s.mu.Unlock()
		})
	}, nil
}

func (s *Socket) closeWhenIdle(u *transport.UDPSocket) {
	idle := s.Idle
	if idle == 0 {
		idle = IdleTimeout
	}
	t := time.NewTicker(idle / 10)
	defer t.Stop()
	for {
		select {
		case <-u.Done():
			return
		case <-t.C:
		}
		inUse := len(u.ListActiveConnections()) > 0
		s.mu.Lock()
		if inUse || s.users > 0 {
			s.last = time.Now()
		}
		if time.Since(s.last) < idle {
			s.mu.Unlock()
			continue
		}
		s.cur = nil
		s.mu.Unlock()
		u.Close() //nolint:errcheck
		return
	}
}

// Close ends every connection on the socket and lets none be opened again.
func (s *Socket) Close() {
	s.mu.Lock()
	u := s.cur
	s.cur, s.closed = nil, true
	s.mu.Unlock()
	if u != nil {
		u.Close() //nolint:errcheck
	}
}
