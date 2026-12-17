package runner

import (
	"errors"
	"testing"

	"github.com/on-keyday/agent-harness/appwire"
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
	b, err := full.EncodeCopy(nil)
	if err != nil || len(b) != 55 {
		t.Fatalf("a full HostStats is %d bytes (err %v), the send path's comment says 55", len(b), err)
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
