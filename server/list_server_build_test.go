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
	aHex := h.Tasks.Create("r", "A", protocol.TaskKind_Oneshot, protocol.ClientKind_Agent,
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
