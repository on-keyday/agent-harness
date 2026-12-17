package server

import (
	"context"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/hoststats"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// serverHostStatsInterval is how often the server reads its own machine: the
// interval a runner reports at (runner.HostStatsInterval), so the server's
// row ages like a runner's.
const serverHostStatsInterval = 30 * time.Second

// ServerHostStats is the server's latest reading of its own machine (issue
// 9907147f), shown with the runners. In memory only.
type ServerHostStats struct {
	mu sync.Mutex
	hs *protocol.HostStats
	at time.Time
}

// Set records a reading taken at at.
func (s *ServerHostStats) Set(hs protocol.HostStats, at time.Time) {
	s.mu.Lock()
	s.hs, s.at = &hs, at
	s.mu.Unlock()
}

// Get is the latest reading and when it was taken; false before the first.
func (s *ServerHostStats) Get() (protocol.HostStats, time.Time, bool) {
	if s == nil {
		return protocol.HostStats{}, time.Time{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hs == nil {
		return protocol.HostStats{}, time.Time{}, false
	}
	return *s.hs, s.at, true
}

// Run reads the machine now and every interval until ctx ends. diskPath is
// the directory whose filesystem is reported: the data dir, where the WAL and
// the records grow.
func (s *ServerHostStats) Run(ctx context.Context, diskPath string, interval time.Duration) {
	read := func() { s.Set(hoststats.Sample([]string{diskPath}), time.Now()) }
	read()
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			read()
		}
	}
}

// ageMs is now - at in whole milliseconds, never negative.
func ageMs(now, at time.Time) uint64 {
	d := now.Sub(at)
	if d < 0 {
		return 0
	}
	return uint64(d / time.Millisecond)
}

// setServerHostStats puts the server's reading on a listing body that shows
// runners.
func setServerHostStats(body *protocol.ListResultBody, s *ServerHostStats, now time.Time) {
	hs, at, ok := s.Get()
	if !ok {
		return
	}
	body.SetServerHostStatsPresent(true)
	body.SetServerHostStats(hs)
	body.SetServerHostStatsAgeMs(ageMs(now, at))
}

// SetHostStats records a runner's reading, received at at. Reports whether
// id is a registered runner. The reading lives on the entry, so it goes when
// the connection does.
func (r *Registry) SetHostStats(id objproto.ConnectionID, hs protocol.HostStats, at time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.runners[id]
	if !ok {
		return false
	}
	e.HostStats, e.HostStatsAt = &hs, at
	return true
}
