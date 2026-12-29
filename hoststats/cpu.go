package hoststats

import (
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// MaxCPUs is the most logical CPUs a HostCpuUsage names: one byte each in a
// message that must be one datagram. A machine with more reports none.
const MaxCPUs = 1024

// minCPUInterval is the shortest time one usage is measured over. A runner is
// read on every connection as well as every 30 s; an average over the few
// milliseconds between two such reads would say nothing.
const minCPUInterval = 5 * time.Second

// cpuTimes is one logical CPU's cumulative counters since boot, in the OS's
// own unit.
type cpuTimes struct {
	id          int // the OS's number for it
	busy, total uint64
}

// CPUSampler turns the cumulative counters into the usage between two reads,
// so it holds the read before. Safe for concurrent use.
type CPUSampler struct {
	read func() ([]cpuTimes, bool) // nil where the OS has no such counters
	now  func() time.Time

	mu     sync.Mutex
	prev   []cpuTimes
	prevAt time.Time
	last   protocol.HostCpuUsage
	lastOK bool
}

// NewCPUSampler reads the counters once, so that Usage has something to
// compare with minCPUInterval from now.
func NewCPUSampler() *CPUSampler { return newCPUSampler(current.cpu, time.Now) }

func newCPUSampler(read func() ([]cpuTimes, bool), now func() time.Time) *CPUSampler {
	s := &CPUSampler{read: read, now: now}
	s.Usage()
	return s
}

// Usage is how busy each logical CPU was since the read before. Asked again
// within minCPUInterval of that read it repeats the last answer. False: no
// answer yet, or none this OS or this machine can give -- never all zeros,
// which is an idle machine.
func (s *CPUSampler) Usage() (protocol.HostCpuUsage, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.read == nil {
		return protocol.HostCpuUsage{}, false
	}
	at := s.now()
	elapsed := at.Sub(s.prevAt)
	if s.prev != nil && elapsed < minCPUInterval {
		return s.last, s.lastOK
	}
	cur, ok := s.read()
	if !ok {
		cur = nil
	}
	pct, ok := cpuPercents(s.prev, cur)
	s.last, s.lastOK = protocol.HostCpuUsage{}, ok
	if ok {
		s.last.IntervalMs = uint32(min(elapsed/time.Millisecond, 1<<32-1))
		s.last.SetPercent(pct)
	}
	s.prev, s.prevAt = cur, at
	return s.last, s.lastOK
}

// cpuPercents is the busy share of each CPU between two reads, rounded to a
// whole percent. False when the two do not name the same CPUs (one went
// online or offline in between), when there are none or more than MaxCPUs, or
// when a CPU's counters did not advance: a kernel that lists CPUs without
// counting (gVisor's /proc/stat is all zeros) has not said they are idle.
func cpuPercents(prev, cur []cpuTimes) ([]uint8, bool) {
	if len(cur) == 0 || len(cur) > MaxCPUs || len(prev) != len(cur) {
		return nil, false
	}
	out := make([]uint8, len(cur))
	for i, c := range cur {
		p := prev[i]
		if p.id != c.id || c.total <= p.total {
			return nil, false
		}
		total := c.total - p.total
		// Linux's iowait may go backwards, which moves busy by as much either
		// way: hold the share inside 0..100.
		var busy uint64
		if c.busy > p.busy {
			busy = min(c.busy-p.busy, total)
		}
		out[i] = uint8(float64(busy)*100/float64(total) + 0.5)
	}
	return out, true
}
