package server

import (
	"context"
	"slices"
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
	// cpu is how busy its logical CPUs were, read with hs; nil when the OS or
	// the first reading gives none.
	cpu *protocol.HostCpuUsage
	at  time.Time
}

// hostCPUKeptBeside is how much older than a runner's latest HostStats its
// latest HostCpuUsage may be and still be listed: three missed ones, as for a
// stale reading (cli.HostStatsStaleAfter).
const hostCPUKeptBeside = 90 * time.Second

// Set records a reading taken at at; cpu nil is none.
func (s *ServerHostStats) Set(hs protocol.HostStats, cpu *protocol.HostCpuUsage, at time.Time) {
	s.mu.Lock()
	s.hs, s.cpu, s.at = &hs, cpu, at
	s.mu.Unlock()
}

// Get is the latest reading and when it was taken; false before the first.
func (s *ServerHostStats) Get() (protocol.HostStats, *protocol.HostCpuUsage, time.Time, bool) {
	if s == nil {
		return protocol.HostStats{}, nil, time.Time{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hs == nil {
		return protocol.HostStats{}, nil, time.Time{}, false
	}
	return *s.hs, s.cpu, s.at, true
}

// Run reads the machine now and every interval until ctx ends. diskPath is
// the directory whose filesystem is reported: the data dir, where the WAL and
// the records grow.
func (s *ServerHostStats) Run(ctx context.Context, diskPath string, interval time.Duration) {
	sampler := hoststats.NewCPUSampler()
	read := func() {
		var cpu *protocol.HostCpuUsage
		if u, ok := sampler.Usage(); ok {
			cpu = &u
		}
		s.Set(hoststats.Sample([]string{diskPath}), cpu, time.Now())
	}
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
	hs, cpu, at, ok := s.Get()
	if !ok {
		return
	}
	body.SetServerHostStatsPresent(true)
	body.SetServerHostStats(hs)
	body.SetServerHostStatsAgeMs(ageMs(now, at))
	if cpu != nil {
		body.SetServerHostCpuUsagePresent(true)
		body.SetServerHostCpuUsage(*cpu)
	}
	body.SetServerMachineKindPresent(true)
	body.SetServerMachineKind(hoststats.Machine())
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

// SetHostCPUUsage records how busy the logical CPUs of a runner's machine were,
// received at at. Reports whether it was recorded: id is a registered runner
// and u is a usage (1..MaxCPUs CPUs, each 0..100).
func (r *Registry) SetHostCPUUsage(id objproto.ConnectionID, u protocol.HostCpuUsage, at time.Time) bool {
	if len(u.Percent) == 0 || len(u.Percent) > hoststats.MaxCPUs {
		return false
	}
	for _, p := range u.Percent {
		if p > 100 {
			return false
		}
	}
	// The decoded list may share the received packet's memory.
	u.Percent = slices.Clone(u.Percent)
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.runners[id]
	if !ok {
		return false
	}
	e.HostCPU, e.HostCPUAt = &u, at
	return true
}

// SetDirectSocket records that a runner takes part in direct attempts, and the
// address it observes at. Reports whether id is a registered runner.
func (r *Registry) SetDirectSocket(id objproto.ConnectionID, observer string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.runners[id]
	if !ok {
		return false
	}
	e.DirectSocket, e.Observer = true, observer
	return true
}

// SetHostMachine records what kind of machine a runner said it runs on.
// Reports whether id is a registered runner.
func (r *Registry) SetHostMachine(id objproto.ConnectionID, k protocol.MachineKind) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.runners[id]
	if !ok {
		return false
	}
	e.Machine = &k
	return true
}
