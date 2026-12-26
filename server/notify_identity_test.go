package server

import (
	"testing"

	"github.com/on-keyday/agent-harness/agentboard"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/trsf"
)

// The request carries no identity at all, so the only way a test can show the
// server is not trusting the client is to give the server facts the old env
// path could not have known: the registry's hostname for the assigned runner
// and the task's recorded repo.
func TestHandleNotify_IdentityFromPrincipalNotClient(t *testing.T) {
	h := newTestHandler(t)
	rid := protocol.RunnerID{Id: [16]byte{0x5A}}
	h.Registry.Add(&RunnerEntry{
		ID:       objproto.MustParseConnectionID("ws:127.0.0.1:9701-1"),
		Identity: rid,
		Hostname: "runner-host",
	})
	tidHex := h.Tasks.Create("/repo/a", "p", protocol.TaskKind_Interactive,
		protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_Notify, Scope: authority.Scope{}},

		"")

	h.Tasks.Assign(tidHex, rid, RunnerHost{}, "/wt", nil, true)
	tid := hexToTaskID(t, tidHex)

	b := agentboardForTest(t)
	st := b.Attach(rid, tid, "forged-host", "claude")
	h.BoardConnState = func(objproto.ConnectionID) *agentboard.ConnState { return st }

	var got []protocol.NotifyEvent
	var source string
	h.OnNotify = func(src string, ev protocol.NotifyEvent) protocol.NotifyEvent {
		got, source = append(got, ev), src
		return ev
	}

	agent := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9702-1")}
	h.recordIdentity(agent.ConnectionID(), h.connGenOf(agent.ConnectionID()), gate.TaskIdentity(tid, [32]byte{}))
	sendNotify(t, h, agent)

	if len(got) != 1 {
		t.Fatalf("OnNotify calls = %d, want 1", len(got))
	}
	ev := got[0]
	if ev.Origin != protocol.NotifyOrigin_Worker {
		t.Fatalf("origin = %v, want worker", ev.Origin)
	}
	w := ev.Worker()
	if w == nil {
		t.Fatal("worker = nil, want the principal's identity")
	}
	if string(w.TaskId) != tidHex {
		t.Errorf("task_id = %q, want %q", w.TaskId, tidHex)
	}
	if string(w.RunnerId) != rid.Hex() {
		t.Errorf("runner_id = %q, want %q", w.RunnerId, rid.Hex())
	}
	if string(w.Hostname) != "runner-host" {
		t.Errorf("hostname = %q, want the registry's, not the agent hello's", w.Hostname)
	}
	if string(w.Repo) != "/repo/a" {
		t.Errorf("repo = %q, want the task's recorded repo", w.Repo)
	}

	if source != tidHex {
		t.Errorf("source = %q, want the sending task %q", source, tidHex)
	}

	// An operator connection has no principal: external, no worker block.
	got = nil
	op := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9703-1")}
	recordOperator(h, op.ConnectionID())
	h.BoardConnState = func(objproto.ConnectionID) *agentboard.ConnState { return nil }
	sendNotify(t, h, op)
	if source != "" {
		t.Errorf("the operator's notification has source %q, want none", source)
	}
	if len(got) != 1 || got[0].Origin != protocol.NotifyOrigin_External || got[0].Worker() != nil {
		t.Fatalf("operator notify = %+v, want one external event with no worker", got)
	}
}

func sendNotify(t *testing.T, h *TaskHandler, conn *fakeConn) {
	t.Helper()
	before := len(conn.Sent())
	conn.recvByID = map[trsf.StreamID]trsf.ReceiveStream{1: &fakeRecv{data: notifyBodyBytes(t, "t", "x")}}
	h.Handle(conn, encodeTaskControlRequest(t, notifyRequest(1, 1)))
	waitNotifySent(t, conn, before+1)
}
