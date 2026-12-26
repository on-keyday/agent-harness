package server

import (
	"fmt"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// The server's own build goes on the listing with the runners, under the same
// runner_view gate as its host reading and maintenance: the server row's
// rev=, as a runner row's comes from RunnerInfo.build.
func TestListCarriesTheServerBuildWithTheRunners(t *testing.T) {
	h := newTestHandler(t)
	h.ServerRevision, h.ServerDirty = "0123456789abcdef0123456789abcdef01234567", true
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
		c := &fakeConn{id: objproto.MustParseConnectionID(fmt.Sprintf("ws:127.0.0.1:%d-1", 9970+port)), nextSendStreamID: 10}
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
	b := listAs(true)
	if !b.ServerBuildPresent() || b.ServerBuild() == nil {
		t.Fatal("operator: no server build on the listing")
	}
	if got := b.ServerBuild(); string(got.Revision) != h.ServerRevision || !got.Dirty() {
		t.Fatalf("server build: %q dirty=%v", got.Revision, got.Dirty())
	}
	// Not stamped with its order: the listing says so, it does not omit it.
	if o := b.ServerBuildOrder(); !b.BuildOrdersPresent() || o == nil || o.Stamped() {
		t.Fatalf("a server with no order: present=%t order=%+v", b.BuildOrdersPresent(), o)
	}
	h.ServerOrder = testBuildOrder(3974, true)
	b = listAs(true)
	if o := b.ServerBuildOrder(); o == nil || !o.Stamped() || o.CommitCount != 3974 || !o.OnTrunk() || o.CommitTime != 1789019639 {
		t.Fatalf("server build order: %+v", o)
	}
	if b := listAs(false); b.BuildOrdersPresent() {
		t.Fatal("no runner_view: the build orders listed")
	}
	if b := listAs(false); b.ServerBuildPresent() {
		t.Fatal("no runner_view: the server's build listed")
	}
	h.Tasks.mu.Lock()
	h.Tasks.tasks[aHex].Capabilities |= protocol.Capability_RunnerView
	h.Tasks.mu.Unlock()
	if b := listAs(false); !b.ServerBuildPresent() {
		t.Fatal("runner_view: the server's build withheld")
	}
}

// Each runner row's order is listed beside it, in the rows' order: the one
// its hello carried, not stamped for a runner whose hello carried none. And a
// list naming one task, which carries no runners, carries no orders.
func TestListCarriesEachRunnersBuildOrder(t *testing.T) {
	h := newTestHandler(t)
	h.ServerOrder = testBuildOrder(100, true)
	orderOf := map[string]*protocol.BuildOrder{}
	add := func(name string, o *protocol.BuildOrder) {
		h.Registry.Add(&RunnerEntry{ID: tcid(name), Identity: testRunnerID(name), Hostname: name, AllowedRoots: []string{"/r"}, MaxTasks: 1,
			ActiveTasks: map[string]struct{}{}, Conn: newOpenableConn(t),
			Build: testRunnerBuild("0123456789abcdef0123456789abcdef01234567", false), BuildOrder: o})
		orderOf[name] = o
	}
	behind, off := testBuildOrder(97, true), testBuildOrder(104, false)
	add("behind", &behind)
	add("old", nil)
	add("side", &off)

	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_List}}
	req.SetList(defaultListQuery())
	c := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9990-1"), nextSendStreamID: 10}
	recordOperator(h, c.ConnectionID())
	h.Handle(c, encodeTaskControlRequest(t, req))
	if len(c.sendStreams) != 1 {
		t.Fatalf("expected 1 send stream, got %d", len(c.sendStreams))
	}
	b := decodeListBody(t, c.sendStreams[0].bytes)
	orders := b.RunnerBuildOrders()
	if !b.BuildOrdersPresent() || orders == nil || len(*orders) != len(b.Runners) || len(b.Runners) != 3 {
		t.Fatalf("orders %+v for %d runners", orders, len(b.Runners))
	}
	for i, r := range b.Runners {
		want, got := orderOf[string(r.Hostname)], (*orders)[i]
		switch {
		case want == nil && got.Stamped():
			t.Errorf("%s: a runner with no order listed %+v", r.Hostname, got)
		case want != nil && (got.Stamped() != want.Stamped() || got.CommitCount != want.CommitCount || got.OnTrunk() != want.OnTrunk()):
			t.Errorf("%s: order %+v, want %+v", r.Hostname, got, *want)
		}
	}

	q := defaultListQuery()
	q.TaskId.Id[0] = 0x77
	req.SetList(q)
	c2 := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9991-1"), nextSendStreamID: 10}
	recordOperator(h, c2.ConnectionID())
	h.Handle(c2, encodeTaskControlRequest(t, req))
	if len(c2.sendStreams) != 1 {
		t.Fatalf("expected 1 send stream, got %d", len(c2.sendStreams))
	}
	if b := decodeListBody(t, c2.sendStreams[0].bytes); b.BuildOrdersPresent() || len(b.Runners) != 0 {
		t.Fatalf("a list naming one task: orders present=%t, %d runners", b.BuildOrdersPresent(), len(b.Runners))
	}
}
