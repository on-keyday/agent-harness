package runner

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// HostStatsInterval is how often a runner reports its machine (issue
// 9907147f). The server shows a reading three intervals old as stale
// (cli.HostStatsStaleAfter).
const HostStatsInterval = 30 * time.Second

// HostStatsReporter reads the runner's machine and sends the reading to the
// server: once on every connection as soon as its hello is answered, then
// every interval on whatever connection is current. A reading that cannot be
// sent (no connection) is dropped -- the next one is newer.
type HostStatsReporter struct {
	// Sample reads the machine now.
	Sample func() protocol.HostStats
	// Send reports a reading on the current connection (ErrNoConnection when
	// there is none, or its hello is not answered yet).
	Send func(protocol.HostStats) error
	// SampleCPU and SendCPU are the same for how busy each logical CPU was
	// (hoststats.CPUSampler), sent after each reading; SampleCPU false sends
	// nothing. Both nil: not reported.
	SampleCPU func() (protocol.HostCpuUsage, bool)
	SendCPU   func(protocol.HostCpuUsage) error
	// SendMachine reports what kind of machine this is (hoststats.Machine), on
	// each new connection only: it does not change. nil: not reported.
	SendMachine func() error
	Logger      *slog.Logger

	mu       sync.Mutex
	lastFail string // the last send error logged, so a down link logs once
}

// Run reports every interval until ctx ends.
func (h *HostStatsReporter) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			h.Report()
		}
	}
}

// OnConnected runs once the server answered a connection's hello: the server
// keeps no reading across a reconnect, so the new connection gets one now
// rather than up to an interval later.
func (h *HostStatsReporter) OnConnected() {
	h.Report()
	if h.SendMachine != nil {
		if err := h.SendMachine(); err != nil && h.Logger != nil {
			h.Logger.Debug("machine kind not sent", "err", err)
		}
	}
}

// Report takes one reading and sends it.
func (h *HostStatsReporter) Report() {
	err := h.Send(h.Sample())
	if h.SampleCPU != nil {
		// Read with no connection too: a usage is measured since the read
		// before, and the one after a reconnect should not span the outage.
		if u, ok := h.SampleCPU(); ok && err == nil {
			err = h.SendCPU(u)
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err == nil {
		h.lastFail = ""
		return
	}
	if msg := err.Error(); msg != h.lastFail {
		h.lastFail = msg
		if h.Logger != nil {
			h.Logger.Debug("host stats not sent", "err", err)
		}
	}
}

// SendHostStats is the reporter's Send over the registry's current
// connection. Like SendRunnerConfig it waits for the hello's answer: a
// message of the runner's own before it would reach the server ahead of the
// authentication (roots-reload review C1). The temp dir goes only to a server
// that said it reads it (reads_host_tmp): an older one decodes a HostStats
// without those fields, and would misread one that has them. Always one
// datagram: a HostStats is at most 71 bytes.
func (r *TaskRegistry) SendHostStats(hs protocol.HostStats) error {
	r.mu.Lock()
	sender := r.sender
	ready := sender != nil && sender == r.answered
	readsTmp := r.readsHostTmp
	r.mu.Unlock()
	if !ready {
		return ErrNoConnection
	}
	if !readsTmp {
		hs.SetTmpPresent(false)
		hs.SetTmpRam(false)
	}
	var m protocol.RunnerMessage
	m.Kind = protocol.RunnerMessageType_HostStats
	m.SetHostStats(hs)
	data, err := m.Append([]byte{byte(appwire.AppKind_RunnerControl)})
	if err != nil {
		return err
	}
	// On the sender checked above, not whatever is current by now: a
	// reconnect in between would put this on a connection whose hello is not
	// answered yet.
	return sendControlOn(sender, data)
}

// SendHostCPUUsage is the reporter's SendCPU over the registry's current
// connection. Not asked first whether the server reads it: one from before it
// drops the message and keeps the connection. Always one datagram: at most
// hoststats.MaxCPUs CPUs, one byte each.
func (r *TaskRegistry) SendHostCPUUsage(u protocol.HostCpuUsage) error {
	var m protocol.RunnerMessage
	m.Kind = protocol.RunnerMessageType_HostCpuUsage
	m.SetHostCpuUsage(u)
	return r.sendAnswered(&m)
}

// SendHostMachine reports what kind of machine the runner runs on, over the
// registry's current connection. Not asked first whether the server reads it,
// as for SendHostCPUUsage.
func (r *TaskRegistry) SendHostMachine(k protocol.MachineKind) error {
	var m protocol.RunnerMessage
	m.Kind = protocol.RunnerMessageType_HostMachine
	m.SetHostMachine(protocol.HostMachine{Kind: k})
	return r.sendAnswered(&m)
}

// sendAnswered sends m on the current connection, ErrNoConnection when there
// is none or its hello is not answered yet.
func (r *TaskRegistry) sendAnswered(m *protocol.RunnerMessage) error {
	data, err := m.Append([]byte{byte(appwire.AppKind_RunnerControl)})
	if err != nil {
		return err
	}
	sender, ready := r.answeredSender()
	if !ready {
		return ErrNoConnection
	}
	return sendControlOn(sender, data)
}
