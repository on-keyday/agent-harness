package server

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/hoststats"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

func testHostStats(load1 uint32, memAvail uint64) protocol.HostStats {
	var hs protocol.HostStats
	hs.CpuCount = 8
	hs.SetLoadPresent(true)
	hs.SetLoad1Milli(load1)
	hs.SetLoad5Milli(1)
	hs.SetLoad15Milli(1)
	hs.SetMemPresent(true)
	hs.SetMemTotal(16 << 30)
	hs.SetMemAvailable(memAvail)
	return hs
}

func testCPUUsage(per ...uint8) *protocol.HostCpuUsage {
	u := &protocol.HostCpuUsage{IntervalMs: 30_000}
	u.SetPercent(per)
	return u
}

func listsCPUUsage(e RunnerEntry, now time.Time) bool {
	info := toRunnerInfoAt(e, now)
	return info.HostCpuUsagePresent()
}

func cpuUsageMsg(per ...uint8) *protocol.RunnerMessage {
	m := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_HostCpuUsage}
	m.SetHostCpuUsage(*testCPUUsage(per...))
	return m
}

// A runner's CPU usage is listed beside its reading, survives the encoding of
// a row, and goes when the runner stops sending it while the readings go on.
// One that is no usage, and a stranger's, are dropped.
func TestHostCPUUsageOnRunnerRow(t *testing.T) {
	r := newReloadRig(t, []string{"/a"}, 2)
	at := time.Unix(1_800_000_000, 0)
	r.rh.Now = func() time.Time { return at }
	before := r.changes
	if e := r.send(t, cpuUsageMsg(1, 2)); listsCPUUsage(e, at) {
		t.Fatal("a usage listed with no reading to date it")
	}
	r.send(t, hostStatsMsg(testHostStats(1500, 2<<30)))
	e := r.send(t, cpuUsageMsg(0, 100))
	if r.changes != before {
		t.Error("a usage ran OnChange: it changes nothing schedulable")
	}
	info := toRunnerInfoAt(e, at)
	b, err := info.Append(nil)
	if err != nil {
		t.Fatal(err)
	}
	var back protocol.RunnerInfo
	if err := back.DecodeExact(b); err != nil {
		t.Fatal(err)
	}
	if u := back.HostCpuUsage(); u == nil || u.IntervalMs != 30_000 || !slices.Equal(u.Percent, []uint8{0, 100}) {
		t.Fatalf("row usage %+v", u)
	}

	for _, bad := range [][]uint8{{}, {101}, make([]uint8, hoststats.MaxCPUs+1)} {
		if e := r.send(t, cpuUsageMsg(bad...)); !slices.Equal(e.HostCPU.Percent, []uint8{0, 100}) {
			t.Fatalf("%d CPUs that are no usage were recorded", len(bad))
		}
	}
	stranger := &fakeConn{id: buildTestCID("ws:127.0.0.1:8539-93")}
	r.rh.Handle(stranger, encodeRunnerMessage(t, cpuUsageMsg(50)))
	if _, ok := r.h.Registry.Get(stranger.id); ok {
		t.Fatal("a usage from an unregistered connection registered something")
	}

	for _, c := range []struct {
		later time.Duration
		want  bool
	}{{hostCPUKeptBeside, true}, {hostCPUKeptBeside + time.Second, false}} {
		r.rh.Now = func() time.Time { return at.Add(c.later) }
		if e := r.send(t, hostStatsMsg(testHostStats(1, 1))); listsCPUUsage(e, at) != c.want {
			t.Errorf("a reading %v after the last usage: usage listed %v, want %v", c.later, !c.want, c.want)
		}
	}
}

func hostStatsMsg(hs protocol.HostStats) *protocol.RunnerMessage {
	m := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_HostStats}
	m.SetHostStats(hs)
	return m
}

// A registered runner's reading lands on its registry entry, stamped with the
// server's receive time, and rides its listing row with an age measured on
// the server's clock. It changes nothing schedulable: no OnChange.
func TestHostStatsStoredOnRunnerRow(t *testing.T) {
	r := newReloadRig(t, []string{"/a"}, 2)
	at := time.Unix(1_800_000_000, 0)
	r.rh.Now = func() time.Time { return at }
	before := r.changes
	e := r.send(t, hostStatsMsg(testHostStats(1500, 2<<30)))
	if e.HostStats == nil || !e.HostStatsAt.Equal(at) {
		t.Fatalf("entry reading %+v at %v, want one at %v", e.HostStats, e.HostStatsAt, at)
	}
	if r.changes != before {
		t.Errorf("a reading ran OnChange (%d -> %d): it changes nothing schedulable", before, r.changes)
	}
	info := toRunnerInfoAt(e, at.Add(95*time.Second))
	if !info.HostStatsPresent() || info.HostStats() == nil || *info.HostStats().Load1Milli() != 1500 {
		t.Fatalf("row reading: present=%v %+v", info.HostStatsPresent(), info.HostStats())
	}
	if age := info.HostStatsAgeMs(); age == nil || *age != 95_000 {
		t.Fatalf("row age %v, want 95000 ms on the server's clock", age)
	}
	// A newer reading replaces it whole.
	r.rh.Now = func() time.Time { return at.Add(30 * time.Second) }
	if e := r.send(t, hostStatsMsg(testHostStats(9000, 1<<30))); *e.HostStats.Load1Milli() != 9000 || !e.HostStatsAt.Equal(at.Add(30*time.Second)) {
		t.Fatalf("second reading not in place: %+v at %v", e.HostStats, e.HostStatsAt)
	}
}

// Negative control for the route: a connection that registered no runner
// names no runner, so its reading is dropped -- it reaches no entry and does
// not create one.
func TestHostStatsFromUnregisteredConnectionDropped(t *testing.T) {
	r := newReloadRig(t, []string{"/a"}, 2)
	stranger := &fakeConn{id: buildTestCID("ws:127.0.0.1:8539-92")}
	r.rh.Handle(stranger, encodeRunnerMessage(t, hostStatsMsg(testHostStats(1, 1))))
	if _, ok := r.h.Registry.Get(stranger.id); ok {
		t.Fatal("a reading from an unregistered connection registered something")
	}
	if e, _ := r.h.Registry.Get(r.conn.id); e.HostStats != nil {
		t.Fatal("a stranger's reading landed on the registered runner")
	}
}

// A runner that has sent nothing lists no reading: absent, not zero.
func TestRunnerWithoutHostStatsListsNone(t *testing.T) {
	r := newReloadRig(t, []string{"/a"}, 2)
	e, _ := r.h.Registry.Get(r.conn.id)
	if info := toRunnerInfo(e); info.HostStatsPresent() || info.HostStats() != nil || info.HostStatsAgeMs() != nil {
		t.Fatalf("a runner with no reading lists one: %+v", info.HostStats())
	}
}

// The server's own reading goes to whoever is shown the runners (runner_view)
// and to nobody else; a server that has none yet lists none.
func TestListCarriesServerHostStatsWithTheRunners(t *testing.T) {
	h := newTestHandler(t)
	aHex := h.Tasks.Create("r", "A", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_Spawn, Scope: authority.Scope{}},
		"")
	aTID := hexToTaskID(t, aHex)
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_List}}
	req.SetList(defaultListQuery())
	port := 0
	listAs := func(asOperator bool) protocol.ListResultBody {
		t.Helper()
		port++
		c := &fakeConn{id: objproto.MustParseConnectionID(fmt.Sprintf("ws:127.0.0.1:%d-1", 9860+port)), nextSendStreamID: 10}
		if asOperator {
			recordOperator(h, c.ConnectionID())
		} else {
			h.recordIdentity(c.ConnectionID(), h.connGenOf(c.ConnectionID()), gate.TaskIdentity(aTID, [32]byte{}))
		}
		h.Handle(c, encodeTaskControlRequest(t, req))
		if len(c.sendStreams) != 1 {
			t.Fatalf("expected 1 send stream, got %d", len(c.sendStreams))
		}
		return decodeListBody(t, c.sendStreams[0].bytes)
	}

	// No reading yet (nil store, then an empty one): none listed.
	if b := listAs(true); b.ServerHostStatsPresent() {
		t.Fatal("a server with no ServerHostStats listed a reading")
	}
	h.ServerHostStats = &ServerHostStats{}
	if b := listAs(true); b.ServerHostStatsPresent() {
		t.Fatal("a server that has read nothing yet listed a reading")
	}

	h.ServerHostStats.Set(testHostStats(700, 8<<30), testCPUUsage(5, 95), time.Now().Add(-10*time.Second))
	b := listAs(true)
	if !b.ServerHostStatsPresent() || b.ServerHostStats() == nil || *b.ServerHostStats().Load1Milli() != 700 {
		t.Fatalf("operator: server reading present=%v %+v", b.ServerHostStatsPresent(), b.ServerHostStats())
	}
	if u := b.ServerHostCpuUsage(); !b.ServerHostCpuUsagePresent() || u == nil || !slices.Equal(u.Percent, []uint8{5, 95}) {
		t.Fatalf("operator: server CPU usage %+v", u)
	}
	if k := b.ServerMachineKind(); !b.ServerMachineKindPresent() || k == nil || *k != hoststats.Machine() {
		t.Fatalf("operator: server machine kind %v", k)
	}
	if age := b.ServerHostStatsAgeMs(); age == nil || *age < 10_000 || *age > 60_000 {
		t.Fatalf("operator: server reading age %v, want about 10 s", age)
	}
	// Negative control: a task without runner_view is withheld the runners,
	// and the server's reading with them.
	if b := listAs(false); !b.RunnersWithheld() || b.ServerHostStatsPresent() || b.ServerHostCpuUsagePresent() || b.ServerMachineKindPresent() {
		t.Fatalf("no runner_view: withheld=%v server reading=%v", b.RunnersWithheld(), b.ServerHostStatsPresent())
	}
	h.Tasks.mu.Lock()
	h.Tasks.tasks[aHex].Capabilities |= protocol.Capability_RunnerView
	h.Tasks.mu.Unlock()
	if b := listAs(false); b.RunnersWithheld() || !b.ServerHostStatsPresent() {
		t.Fatalf("runner_view: withheld=%v server reading=%v", b.RunnersWithheld(), b.ServerHostStatsPresent())
	}
}

// The registry's setter answers for an unknown connection and leaves no entry.
func TestRegistrySetHostStatsUnknown(t *testing.T) {
	r := NewRegistry()
	if r.SetHostStats(buildTestCID("ws:127.0.0.1:1-1"), protocol.HostStats{}, time.Now()) {
		t.Fatal("SetHostStats reported an unknown connection as known")
	}
}

// The kind of machine a runner said it runs on is listed on its row, across the
// row's encoding; a stranger's is dropped and a runner that sent none has none.
func TestHostMachineOnRunnerRow(t *testing.T) {
	r := newReloadRig(t, []string{"/a"}, 2)
	msg := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_HostMachine}
	msg.SetHostMachine(protocol.HostMachine{Kind: protocol.MachineKind_Kvm})

	stranger := &fakeConn{id: buildTestCID("ws:127.0.0.1:8539-94")}
	r.rh.Handle(stranger, encodeRunnerMessage(t, msg))
	if _, ok := r.h.Registry.Get(stranger.id); ok {
		t.Fatal("a kind from an unregistered connection registered something")
	}
	e, _ := r.h.Registry.Get(r.conn.id)
	if info := toRunnerInfo(e); info.MachineKindPresent() {
		t.Fatal("a runner that sent no kind lists one")
	}

	before := r.changes
	info := toRunnerInfo(r.send(t, msg))
	if r.changes != before {
		t.Error("a kind ran OnChange: it changes nothing schedulable")
	}
	b, err := info.Append(nil)
	if err != nil {
		t.Fatal(err)
	}
	var back protocol.RunnerInfo
	if err := back.DecodeExact(b); err != nil {
		t.Fatal(err)
	}
	if k := back.MachineKind(); k == nil || *k != protocol.MachineKind_Kvm {
		t.Fatalf("row kind %v", k)
	}
}
