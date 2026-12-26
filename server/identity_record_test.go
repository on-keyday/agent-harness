package server

import (
	"time"

	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// An operator connection that completed the handshake is served as the
// operator by the very next request: the identity is recorded before any
// request is dispatched, so "no identity holds nothing" never reaches it.
func TestOperatorHandshakeServesAsOperator(t *testing.T) {
	h := newTestHandler(t)
	runner := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:8539-71")}
	h.Registry.Add(&RunnerEntry{ID: runner.id, Hostname: "host-a", MaxTasks: 1,
		ActiveTasks: map[string]struct{}{}, Conn: runner})
	d := &Dispatcher{OnTaskControl: h.Handle, RecordOperatorIdentity: h.RecordOperatorIdentity, RecordAgentIdentity: h.RecordAgentIdentity,
		Registry: h.Registry, Tasks: h.Tasks}

	conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9830-1"), nextSendStreamID: 10}
	if !pskDispatchIdentity(d, conn, buildOperatorReq(nil, nil), [32]byte{}) {
		t.Fatal("the operator hello was not recorded")
	}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_List}}
	req.SetList(defaultListQuery())
	h.Handle(conn, encodeTaskControlRequest(t, req))
	if len(conn.sendStreams) != 1 {
		t.Fatalf("expected the list body on one send stream, got %d", len(conn.sendStreams))
	}
	if body := decodeListBody(t, conn.sendStreams[0].bytes); body.RunnersLen != 1 {
		t.Fatalf("operator ls shows %d runners, want 1", body.RunnersLen)
	}
}

// Test wiring without an OnAgentHello used to record an agent with no task as
// a connection with no principal, which read as the operator.
func TestAgentHandshakeWithoutTaskRecordsNoIdentity(t *testing.T) {
	h := newTestHandler(t)
	target := h.Tasks.Create("repo", "t", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All}, "")
	conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9831-1")}
	if st := h.RecordAgentIdentity(conn.ConnectionID(), conn, &protocol.AgentAuth{}); st != protocol.ClientHelloStatus_Ok {
		t.Fatalf("status %v", st)
	}
	if id := h.identityOf(conn.ConnectionID()); id != (gate.Identity{}) {
		t.Fatalf("identity %+v, want none", id)
	}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_Cancel, RequestId: 1}}
	req.SetCancel(protocol.CancelTask{TaskId: hexToTaskID(t, target)})
	h.Handle(conn, encodeTaskControlRequest(t, req))
	resp := lastTaskControlResponse(t, conn)
	if pd := resp.PermissionDenied(); pd == nil || pd.RequiredCap != protocol.Capability_Cancel {
		t.Fatalf("cancel from no identity: %+v, want permission_denied cancel", resp)
	}
}

// The handshake says two things of a connection: who it acts for, which the
// role proved, and the program at its other end, which it only claims. Both
// are recorded for each role, and the program changes nothing about the first.
func TestHandshakeRecordsCallerAndSurface(t *testing.T) {
	for _, surface := range []protocol.ClientSurface{protocol.ClientSurface_Unspecified, protocol.ClientSurface_Cli, protocol.ClientSurface_Tui, protocol.ClientSurface_Webui} {
		h := newTestHandler(t)
		op := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9832-1")}
		h.RecordOperatorIdentity(op.id, op, surface)
		if got := h.lookupCaller(op.id); got != protocol.OperatorOn(surface) || !h.identityOf(op.id).IsOperator() {
			t.Errorf("%v: operator recorded as %+v, identity %+v", surface, got, h.identityOf(op.id))
		}

		task := h.Tasks.Create("repo", "w", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent), protocol.TaskID{}, "",
			protocol.RunnerSelector{}, nil, authority.Grant{}, "")
		ag := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9832-2")}
		if st := h.RecordAgentIdentity(ag.id, ag, &protocol.AgentAuth{Surface: surface, Info: protocol.AgentInfo{TaskId: hexToTaskID(t, task)}}); st != protocol.ClientHelloStatus_Ok {
			t.Fatal(st)
		}
		if got := h.lookupCaller(ag.id); got != (protocol.Caller{Kind: protocol.CallerKind_Agent, Surface: surface}) ||
			h.identityOf(ag.id).Task() != hexToTaskID(t, task) {
			t.Errorf("%v: agent recorded as %+v, identity %+v", surface, got, h.identityOf(ag.id))
		}

		_, pub := newCredentialKey(t)
		_, tid := issueCredential(t, h.Tasks, authority.Grant{}, pub, time.Now().Add(time.Hour))
		cr := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9832-3")}
		if st := h.RecordCredentialIdentity(cr.id, cr, tid, surface, pub); st != protocol.ClientHelloStatus_Ok {
			t.Fatal(st)
		}
		if got := h.lookupCaller(cr.id); got != (protocol.Caller{Kind: protocol.CallerKind_Credential, Surface: surface}) ||
			h.identityOf(cr.id).Task() != tid {
			t.Errorf("%v: credential recorded as %+v, identity %+v", surface, got, h.identityOf(cr.id))
		}
	}
}

// B5: a connection with no recorded identity holds nothing.
func TestUnrecordedConnectionHoldsNothing(t *testing.T) {
	h := newTestHandler(t)
	target := h.Tasks.Create("repo", "t", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All}, "")
	conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9833-1")}

	who := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_Whoami, RequestId: 1}}
	who.SetWhoami(protocol.WhoAmIRequest{})
	h.Handle(conn, encodeTaskControlRequest(t, who))
	wr := lastTaskControlResponse(t, conn)
	if w := wr.Whoami(); w == nil || w.Capabilities != protocol.Capability_None {
		t.Fatalf("whoami from no identity: %+v, want no capabilities", w)
	}

	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_Cancel, RequestId: 2}}
	req.SetCancel(protocol.CancelTask{TaskId: hexToTaskID(t, target)})
	h.Handle(conn, encodeTaskControlRequest(t, req))
	cr := lastTaskControlResponse(t, conn)
	if pd := cr.PermissionDenied(); pd == nil || pd.RequiredCap != protocol.Capability_Cancel {
		t.Fatalf("cancel from no identity: %+v, want permission_denied cancel", cr)
	}
}

// B5 at the kinds decided by who is calling: the operator's path is the
// operator's, and a connection with no identity is not the operator.
func TestUnrecordedConnectionIsNotTheOperatorForIdentityKinds(t *testing.T) {
	h := newTestHandler(t)
	victim := h.Tasks.Create("repo", "v", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_None}, "")
	conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9835-1")}
	vid := hexToTaskID(t, victim)

	sc := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_SetCaps, RequestId: 1}}
	body := protocol.SetCapsRequest{TaskId: vid, Caps: protocol.Capability_All}
	body.SetCapsPresent(true)
	sc.SetSetCaps(body)
	h.Handle(conn, encodeTaskControlRequest(t, sc))
	if r, ok := awaitResponse(t, conn); !ok || r.SetCaps() == nil || r.SetCaps().Status != protocol.SetCapsStatus_NotFound {
		t.Errorf("set_caps from no identity: %+v, want not_found", r)
	}
	if rec, _ := h.Tasks.Get(victim); rec.Capabilities != protocol.Capability_None {
		t.Errorf("set_caps from no identity wrote %v", rec.Capabilities)
	}

	sp := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_SetParent, RequestId: 2}}
	sp.SetSetParent(protocol.SetParentRequest{TaskId: vid})
	h.Handle(conn, encodeTaskControlRequest(t, sp))
	if r := lastTaskControlResponse(t, conn); r.Kind != protocol.TaskControlKind_PermissionDenied {
		t.Errorf("set_parent from no identity: %+v, want permission_denied", r)
	}

	tr := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_TaskRename, RequestId: 3}}
	rn := protocol.TaskRenameRequest{TaskId: vid}
	rn.SetName([]byte("x"))
	tr.SetTaskRename(rn)
	h.Handle(conn, encodeTaskControlRequest(t, tr))
	if r := lastTaskControlResponse(t, conn); r.TaskRename() == nil || r.TaskRename().Status != protocol.TaskRenameStatus_NotFound {
		t.Errorf("rename from no identity: %+v, want not_found", r)
	}
}

// B5 at schedules: a schedule with no target is the operator's, and a
// connection with no identity is not the operator (it reached them as one).
func TestUnrecordedConnectionCannotSeeTheOperatorsSchedules(t *testing.T) {
	e := newSchedEnv(t)
	sc := e.seed(t, 1, protocol.ScheduleTaskState_Unbound, "", "")
	conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9836-1"), autoSendStreams: true}
	if r := e.call(t, conn, protocol.TaskControlKind_ScheduleShow, sc.ID); r.Status != protocol.ScheduleStatus_NoSuchSchedule {
		t.Errorf("show from no identity: %v, want no_such_schedule", r.Status)
	}
	if r := e.call(t, schedOpConn(e.h), protocol.TaskControlKind_ScheduleShow, sc.ID); r.Status != protocol.ScheduleStatus_Ok {
		t.Errorf("show from the operator: %v, want ok", r.Status)
	}
}

// B5 at the connection list: its source reads a zero viewer as the operator,
// and a connection with no identity is not one.
func TestUnrecordedConnectionListsNoConnections(t *testing.T) {
	s := makeTestServer(t)
	addActiveConn(s, "ws:127.0.0.1:9837-1", time.Now())
	fc := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9837-99"), nextSendStreamID: 7}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_ListConns}}
	req.SetListConns(protocol.ConnListQuery{})
	s.taskHandler.Handle(fc, encodeTaskControlRequest(t, req))
	if len(fc.sendStreams) != 1 {
		t.Fatalf("expected the list body on one stream, got %d", len(fc.sendStreams))
	}
	var body protocol.ConnListResultBody
	if err := body.DecodeExact(fc.sendStreams[0].bytes); err != nil {
		t.Fatal(err)
	}
	if body.ConnsLen != 0 {
		t.Fatalf("no identity listed %d connections, want none", body.ConnsLen)
	}
}

// A connection id names (transport, peer address, a 16-bit id the peer
// picks), so a later connection can carry the id of one that ended. Its
// handshake records who IT is: an agent handshaking on the id an operator
// connection used is its task, not the operator.
func TestAReusedConnectionIDDoesNotInheritAnIdentity(t *testing.T) {
	h := newTestHandler(t)
	weak := h.Tasks.Create("repo", "w", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_None}, "")
	conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9838-7")}
	h.RecordOperatorIdentity(conn.ConnectionID(), conn, protocol.ClientSurface_Cli)
	h.ForgetIdentity(conn.ConnectionID()) // the operator connection ends
	if id := h.identityOf(conn.ConnectionID()); id != (gate.Identity{}) {
		t.Fatalf("after the connection ended its id still names %+v", id)
	}
	agent := protocol.AgentAuth{Info: protocol.AgentInfo{TaskId: hexToTaskID(t, weak)}}
	if st := h.RecordAgentIdentity(conn.ConnectionID(), conn, &agent); st != protocol.ClientHelloStatus_Ok {
		t.Fatal(st)
	}
	if id := h.identityOf(conn.ConnectionID()); id.IsOperator() || id.Task() != hexToTaskID(t, weak) {
		t.Fatalf("the agent on a reused id is %+v, want its task", id)
	}
	// Even if a teardown were missed, a handshake records who it proved.
	h.RecordOperatorIdentity(conn.ConnectionID(), conn, protocol.ClientSurface_Cli)
	if st := h.RecordAgentIdentity(conn.ConnectionID(), conn, &agent); st != protocol.ClientHelloStatus_Ok {
		t.Fatal(st)
	}
	if id := h.identityOf(conn.ConnectionID()); id.IsOperator() {
		t.Fatal("a handshake on an id with a stale operator identity kept the operator")
	}
}
