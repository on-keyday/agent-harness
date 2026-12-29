package runner

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/hoststats"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A reading goes only on a connection whose hello the server answered (the
// server closes a connection that speaks before its authentication), framed
// as a runner control message, and decodes to what was sampled.
func TestSendHostStatsWaitsForHelloAndFrames(t *testing.T) {
	var hs protocol.HostStats
	hs.CpuCount = 6
	hs.SetMemPresent(true)
	hs.SetMemTotal(100)
	hs.SetMemAvailable(7)

	reg := NewTaskRegistry()
	if err := reg.SendHostStats(hs); !errors.Is(err, ErrNoConnection) {
		t.Fatalf("no connection: %v", err)
	}
	ms := &mockSender{}
	reg.setSender(ms)
	if err := reg.SendHostStats(hs); !errors.Is(err, ErrNoConnection) || len(ms.sent) != 0 {
		t.Fatalf("before the hello's answer: err %v, sent %d", err, len(ms.sent))
	}
	reg.markHelloSeen(ms)
	if err := reg.SendHostStats(hs); err != nil || len(ms.sent) != 1 {
		t.Fatalf("after the answer: err %v, sent %d", err, len(ms.sent))
	}
	if ms.sent[0][0] != byte(appwire.AppKind_RunnerControl) {
		t.Fatalf("framing byte %#x", ms.sent[0][0])
	}
	var m protocol.RunnerMessage
	if err := m.DecodeExact(ms.sent[0][1:]); err != nil || m.Kind != protocol.RunnerMessageType_HostStats {
		t.Fatalf("decode: kind %v err %v", m.Kind, err)
	}
	got := m.HostStats()
	if got == nil || got.CpuCount != 6 || !got.MemPresent() || *got.MemAvailable() != 7 || got.LoadPresent() {
		t.Fatalf("decoded %+v", got)
	}
	// The largest reading still fits the smallest control datagram budget.
	var full protocol.HostStats
	full.SetLoadPresent(true)
	full.SetMemPresent(true)
	full.SetDiskPresent(true)
	full.SetUptimePresent(true)
	full.SetLoad1Milli(1)
	full.SetLoad5Milli(1)
	full.SetLoad15Milli(1)
	full.SetMemTotal(1)
	full.SetMemAvailable(1)
	full.SetDiskTotal(1)
	full.SetDiskFree(1)
	full.SetUptimeS(1)
	full.SetTmpPresent(true)
	full.SetTmpTotal(1)
	full.SetTmpFree(1)
	b, err := full.EncodeCopy(nil)
	if err != nil || len(b) != 71 {
		t.Fatalf("a full HostStats is %d bytes (err %v), the send path's comment says 71", len(b), err)
	}
}

// The temp dir goes only to a server that answered reads_host_tmp: an older
// server's decoder knows no tmp fields, and a HostStats is embedded mid-way
// in the RunnerInfo it relays.
func TestSendHostStatsTmpOnlyToAServerThatReadsIt(t *testing.T) {
	var hs protocol.HostStats
	hs.CpuCount = 2
	hs.SetTmpPresent(true)
	hs.SetTmpRam(true)
	hs.SetTmpTotal(1500)
	hs.SetTmpFree(300)
	sent := func(reg *TaskRegistry, ms *mockSender) *protocol.HostStats {
		t.Helper()
		if err := reg.SendHostStats(hs); err != nil || len(ms.sent) == 0 {
			t.Fatalf("send: err %v, sent %d", err, len(ms.sent))
		}
		var m protocol.RunnerMessage
		if err := m.DecodeExact(ms.sent[len(ms.sent)-1][1:]); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return m.HostStats()
	}

	reg := NewTaskRegistry()
	ms := &mockSender{}
	reg.setSender(ms)
	reg.markHelloSeen(ms)
	if got := sent(reg, ms); got.TmpPresent() || got.TmpRam() || got.TmpTotal() != nil {
		t.Fatalf("toward a server that did not say it reads tmp: %+v", got)
	}
	reg.setServerReadsHostTmp(ms)
	if got := sent(reg, ms); !got.TmpPresent() || !got.TmpRam() || *got.TmpTotal() != 1500 || *got.TmpFree() != 300 {
		t.Fatalf("toward a server that reads tmp: %+v", got)
	}
	// A new connection starts unknown again.
	ms2 := &mockSender{}
	reg.setSender(ms2)
	reg.markHelloSeen(ms2)
	if got := sent(reg, ms2); got.TmpPresent() {
		t.Fatalf("after a reconnect, before the new answer said so: %+v", got)
	}
}

// The reporter sends on OnConnected (a new connection gets a reading at once)
// and on each Report; a failed send is dropped, not queued.
func TestHostStatsReporter(t *testing.T) {
	var sent []protocol.HostStats
	fail := true
	r := &HostStatsReporter{
		Sample: func() protocol.HostStats { return protocol.HostStats{CpuCount: uint16(len(sent) + 1)} },
		Send: func(hs protocol.HostStats) error {
			if fail {
				return ErrNoConnection
			}
			sent = append(sent, hs)
			return nil
		},
	}
	r.Report()
	if len(sent) != 0 {
		t.Fatal("sent while failing")
	}
	fail = false
	r.OnConnected()
	r.Report()
	if len(sent) != 2 {
		t.Fatalf("sent %d, want 2 (no backlog of the failed one)", len(sent))
	}
}

// The CPU usage waits for the hello's answer like every message of the
// runner's own, and at MaxCPUs is still one datagram over the smallest link.
func TestSendHostCPUUsage(t *testing.T) {
	var u protocol.HostCpuUsage
	u.IntervalMs = 30_000
	u.SetPercent(make([]uint8, hoststats.MaxCPUs))
	u.Percent[7] = 42
	reg := NewTaskRegistry()
	ms := &mockSender{}
	reg.setSender(ms)
	if err := reg.SendHostCPUUsage(u); err != ErrNoConnection || len(ms.sent) != 0 {
		t.Fatalf("before the hello's answer: err %v, sent %d", err, len(ms.sent))
	}
	reg.markHelloSeen(ms)
	if err := reg.SendHostCPUUsage(u); err != nil || len(ms.sent) != 1 {
		t.Fatalf("err %v, sent %d", err, len(ms.sent))
	}
	if n := len(ms.sent[0]); n > 1100 {
		t.Errorf("%d CPUs are %d bytes: past the one datagram a control message has", hoststats.MaxCPUs, n)
	}
	var m protocol.RunnerMessage
	if err := m.DecodeExact(ms.sent[0][1:]); err != nil {
		t.Fatal(err)
	}
	if got := m.HostCpuUsage(); got == nil || got.IntervalMs != 30_000 || len(got.Percent) != hoststats.MaxCPUs || got.Percent[7] != 42 {
		t.Fatalf("on the wire: %+v", got)
	}
}

// The usage goes after the reading, is not sent when there is none, and is
// read even while nothing can be sent.
func TestHostStatsReporterCPU(t *testing.T) {
	var order []string
	var sendErr error
	have, sampled := false, 0
	r := &HostStatsReporter{
		Sample: func() protocol.HostStats { return protocol.HostStats{} },
		Send: func(protocol.HostStats) error {
			if sendErr == nil {
				order = append(order, "stats")
			}
			return sendErr
		},
		SampleCPU: func() (protocol.HostCpuUsage, bool) { sampled++; return protocol.HostCpuUsage{}, have },
		SendCPU:   func(protocol.HostCpuUsage) error { order = append(order, "cpu"); return nil },
	}
	r.Report()
	have = true
	r.Report()
	sendErr = ErrNoConnection
	r.Report()
	if got := strings.Join(order, " "); got != "stats stats cpu" || sampled != 3 {
		t.Fatalf("sent %q, sampled %d times", got, sampled)
	}
}

// The machine's kind waits for the hello's answer, and goes once on each
// connection, after the reading: not with every report.
func TestSendHostMachine(t *testing.T) {
	reg := NewTaskRegistry()
	ms := &mockSender{}
	reg.setSender(ms)
	if err := reg.SendHostMachine(protocol.MachineKind_Kvm); err != ErrNoConnection || len(ms.sent) != 0 {
		t.Fatalf("before the hello's answer: err %v, sent %d", err, len(ms.sent))
	}
	reg.markHelloSeen(ms)
	r := &HostStatsReporter{
		Sample:      func() protocol.HostStats { return protocol.HostStats{} },
		Send:        reg.SendHostStats,
		SendMachine: func() error { return reg.SendHostMachine(protocol.MachineKind_Kvm) },
	}
	r.OnConnected()
	r.Report()
	r.OnConnected()
	var got []protocol.RunnerMessageType
	for _, b := range ms.sent {
		var m protocol.RunnerMessage
		if err := m.DecodeExact(b[1:]); err != nil {
			t.Fatal(err)
		}
		if hm := m.HostMachine(); hm != nil && hm.Kind != protocol.MachineKind_Kvm {
			t.Fatalf("kind %v", hm.Kind)
		}
		got = append(got, m.Kind)
	}
	stats, machine := protocol.RunnerMessageType_HostStats, protocol.RunnerMessageType_HostMachine
	if want := []protocol.RunnerMessageType{stats, machine, stats, stats, machine}; !slices.Equal(got, want) {
		t.Fatalf("sent %v, want %v", got, want)
	}
}
