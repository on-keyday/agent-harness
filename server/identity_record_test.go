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
	d := &Dispatcher{OnTaskControl: h.Handle, RecordClientIdentity: h.RecordClientIdentity,
		Registry: h.Registry, Tasks: h.Tasks}

	conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9830-1"), nextSendStreamID: 10}
	if !pskDispatchIdentity(d, conn, buildOperatorClientHello(nil, nil), [32]byte{}) {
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

// Test wiring without an OnAgentHello used to record an agent hello with no
// task as a connection with no principal, which read as the operator.
func TestAgentHelloWithoutTaskRecordsNoIdentity(t *testing.T) {
	for name, hello := range map[string]func() *protocol.ClientHello{
		"no agent info": func() *protocol.ClientHello { return &protocol.ClientHello{Kind: protocol.ClientKind_Agent} },
		"zero task id": func() *protocol.ClientHello {
			hl := &protocol.ClientHello{Kind: protocol.ClientKind_Agent}
			hl.SetAgentInfo(protocol.AgentInfo{})
			return hl
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHandler(t)
			target := h.Tasks.Create("repo", "t", protocol.TaskKind_Oneshot, protocol.ClientKind_Cli, protocol.TaskID{}, "",
				protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All}, "")
			conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9831-1")}
			if st := h.RecordClientIdentity(conn.ConnectionID(), conn, hello()); st != protocol.ClientHelloStatus_Ok {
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
		})
	}
}

// Every client kind but agent records the operator: the handshake required
// the operator PSK binder for it (today's rule, spec F11).
func TestNonAgentClientKindsRecordOperator(t *testing.T) {
	for _, k := range []protocol.ClientKind{protocol.ClientKind_Cli, protocol.ClientKind_Tui, protocol.ClientKind_Webui,
		protocol.ClientKind_DataPlane, protocol.ClientKind_Unspecified} {
		h := newTestHandler(t)
		cid := objproto.MustParseConnectionID("ws:127.0.0.1:9832-1")
		if st := h.RecordClientIdentity(cid, &fakeConn{id: cid}, &protocol.ClientHello{Kind: k}); st != protocol.ClientHelloStatus_Ok {
			t.Fatalf("%v: status %v", k, st)
		}
		if !h.identityOf(cid).IsOperator() {
			t.Errorf("%v did not record the operator", k)
		}
	}
}

// B5: a connection with no recorded identity holds nothing.
func TestUnrecordedConnectionHoldsNothing(t *testing.T) {
	h := newTestHandler(t)
	target := h.Tasks.Create("repo", "t", protocol.TaskKind_Oneshot, protocol.ClientKind_Cli, protocol.TaskID{}, "",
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

// A connection's identity is the one its handshake recorded: a later hello
// on it does not replace it. An agent connection that sends a second hello as
// an operator kind stays its task (it used to keep its principal), and holds
// what that task holds, not every bit.
func TestALaterHelloDoesNotReplaceTheIdentity(t *testing.T) {
	h := newTestHandler(t)
	weak := h.Tasks.Create("repo", "w", protocol.TaskKind_Oneshot, protocol.ClientKind_Agent, protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_None}, "")
	conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9834-1")}
	recordTask(t, h, conn.ConnectionID(), weak)
	hello := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_ClientHello, RequestId: 1}}
	hello.SetClientHello(protocol.ClientHello{Kind: protocol.ClientKind_Cli})
	h.Handle(conn, encodeTaskControlRequest(t, hello))
	if id := h.identityOf(conn.ConnectionID()); id.IsOperator() || id.Task() != hexToTaskID(t, weak) {
		t.Fatalf("after a second hello the connection is %+v, want still the task", id)
	}
	if caps := principal(t, h, conn.ConnectionID()).Held().Caps(); caps != protocol.Capability_None {
		t.Fatalf("after a second hello the connection holds %v, want none", caps)
	}
}

// B5 at the kinds decided by who is calling: the operator's path is the
// operator's, and a connection with no identity is not the operator.
func TestUnrecordedConnectionIsNotTheOperatorForIdentityKinds(t *testing.T) {
	h := newTestHandler(t)
	victim := h.Tasks.Create("repo", "v", protocol.TaskKind_Oneshot, protocol.ClientKind_Cli, protocol.TaskID{}, "",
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
	if r := lastTaskControlResponse(t, conn); r.SetParent() == nil || r.SetParent().Status != protocol.SetParentStatus_NotOperator {
		t.Errorf("set_parent from no identity: %+v, want not_operator", r)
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
	weak := h.Tasks.Create("repo", "w", protocol.TaskKind_Oneshot, protocol.ClientKind_Agent, protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_None}, "")
	conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9838-7")}
	if st := h.RecordClientIdentity(conn.ConnectionID(), conn, &protocol.ClientHello{Kind: protocol.ClientKind_Cli}); st != protocol.ClientHelloStatus_Ok {
		t.Fatal(st)
	}
	h.ForgetIdentity(conn.ConnectionID()) // the operator connection ends
	if id := h.identityOf(conn.ConnectionID()); id != (gate.Identity{}) {
		t.Fatalf("after the connection ended its id still names %+v", id)
	}
	var agent protocol.ClientHello
	agent.Kind = protocol.ClientKind_Agent
	agent.SetAgentInfo(protocol.AgentInfo{TaskId: hexToTaskID(t, weak)})
	if st := h.RecordClientIdentity(conn.ConnectionID(), conn, &agent); st != protocol.ClientHelloStatus_Ok {
		t.Fatal(st)
	}
	if id := h.identityOf(conn.ConnectionID()); id.IsOperator() || id.Task() != hexToTaskID(t, weak) {
		t.Fatalf("the agent on a reused id is %+v, want its task", id)
	}
	// Even if a teardown were missed, a handshake records who it proved.
	if st := h.RecordClientIdentity(conn.ConnectionID(), conn, &protocol.ClientHello{Kind: protocol.ClientKind_Cli}); st != protocol.ClientHelloStatus_Ok {
		t.Fatal(st)
	}
	if st := h.RecordClientIdentity(conn.ConnectionID(), conn, &agent); st != protocol.ClientHelloStatus_Ok {
		t.Fatal(st)
	}
	if id := h.identityOf(conn.ConnectionID()); id.IsOperator() {
		t.Fatal("a handshake on an id with a stale operator identity kept the operator")
	}
}
