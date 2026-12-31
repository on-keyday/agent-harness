package server

import (
	"fmt"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// Each task-bearing route reads the task its request names: a route that read
// another field would have the gate scope one task while the handler acts on
// another.
func TestRouteTargetsReadTheNamedTask(t *testing.T) {
	x := protocol.TaskID{Id: [16]byte{0xab, 0xcd}}
	routes := newTestHandler(t).routes()
	for _, k := range taskBearingKinds {
		req := withBody(t, &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: k}}, x)
		got, ok := routes[k].Target.TaskOf(req)
		if !ok || got != x {
			t.Errorf("%v: route reads %x (ok=%v), want the body's task %x", k, got.Id[:2], ok, x.Id[:2])
		}
	}
	// And no other route names a task: the gate would scope it.
	bearing := map[protocol.TaskControlKind]bool{}
	for _, k := range taskBearingKinds {
		bearing[k] = true
	}
	for k, rt := range routes {
		if bearing[k] {
			continue
		}
		req := withBody(t, &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: k}}, x)
		if _, ok := rt.Target.TaskOf(req); ok {
			t.Errorf("%v names a task, but is not in taskBearingKinds (gate_pins_test.go)", k)
		}
	}
}

// A credential connection that proved a key the credential no longer has holds
// nothing at every kind the router serves.
func TestReplacedCredentialKeyHoldsNothingThroughRouter(t *testing.T) {
	h := newTestHandler(t)
	_, oldPub := newCredentialKey(t)
	id, tid := issueCredential(t, h.Tasks, authority.Grant{Caps: protocol.Capability_All &^ CredentialMaskedCaps,
		Scope: authority.Scope{Base: protocol.ScopeBase_Global}}, oldPub, time.Now().Add(time.Hour))
	other := h.Tasks.Create("/r", "o", protocol.TaskKind_Interactive, protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All}, "claude")
	conn := recordCredentialConn(t, h, tid, oldPub, 9861)
	conn.autoSendStreams = true

	ask := func(req *protocol.TaskControlRequest) protocol.TaskControlResponse {
		h.Handle(conn, encodeTaskControlRequest(t, req))
		return lastTaskControlResponse(t, conn)
	}
	cancel := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_Cancel, RequestId: 1}}
	cancel.SetCancel(protocol.CancelTask{TaskId: hexToTaskID(t, other)})
	if r := ask(cancel); r.Cancel() == nil || r.Cancel().Status != protocol.CancelResult_Ok {
		t.Fatalf("before the re-key: %+v, want the credential's cancel to be served", r)
	}

	_, newPub := newCredentialKey(t)
	if _, err := h.Tasks.RekeyCredential(gate.TestPermit[gate.Rekey]("", 0), id, newPub, time.Now().Add(time.Hour), nil, AuthorityWrite{}); err != nil {
		t.Fatal(err)
	}
	cancel.Header.RequestId = 2
	if r := ask(cancel); r.PermissionDenied() == nil || r.PermissionDenied().RequiredCap != protocol.Capability_Cancel {
		t.Errorf("cancel after the re-key: %+v, want permission_denied cancel", r)
	}
	who := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_Whoami, RequestId: 3}}
	who.SetWhoami(protocol.WhoAmIRequest{})
	if r := ask(who); r.Whoami() == nil || r.Whoami().Capabilities != protocol.Capability_None {
		t.Errorf("whoami after the re-key: %+v, want no capabilities", r)
	}
	ls := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_List, RequestId: 4}}
	ls.SetList(defaultListQuery())
	n := len(conn.sendStreams)
	h.Handle(conn, encodeTaskControlRequest(t, ls))
	if len(conn.sendStreams) != n+1 {
		t.Fatalf("ls after the re-key: %d new streams, want 1", len(conn.sendStreams)-n)
	}
	if body := decodeListBody(t, conn.sendStreams[n].bytes); len(body.Tasks) != 0 || body.RunnersLen != 0 {
		t.Errorf("ls after the re-key shows %d tasks, %d runners; want none", len(body.Tasks), body.RunnersLen)
	}
}

// Every kind a client may send has a route; a kind without one is dropped as
// unhandled, which is the failure a new kind would otherwise ship with.
func TestEveryRequestKindHasARoute(t *testing.T) {
	routed := map[protocol.TaskControlKind]bool{}
	for _, k := range newTestHandler(t).gateRouter().Kinds() {
		routed[k] = true
	}
	for k := protocol.TaskControlKind(0); k <= lastRequestKind; k++ {
		if k.String() == fmt.Sprintf("TaskControlKind(%d)", int(k)) {
			continue // a gap in the enum
		}
		class := authority.RequestNeed(&protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: k}}).Class
		if class == authority.NeedRetired || k == protocol.TaskControlKind_PermissionDenied {
			if routed[k] {
				t.Errorf("%v is routed, but nothing a client sends decodes to it", k)
			}
			continue
		}
		if !routed[k] {
			t.Errorf("%v has no route: add it to routes.go, with the target it names", k)
		}
	}
}

// lastRequestKind is the highest kind the enum defines (direct_outcome); if the
// enum grows past it the loop above stops short and covers nothing new.
const lastRequestKind = protocol.TaskControlKind_DirectOutcome

func TestLastRequestKindIsStillTheLastKind(t *testing.T) {
	next := protocol.TaskControlKind(int(lastRequestKind) + 1)
	if next.String() != fmt.Sprintf("TaskControlKind(%d)", int(next)) {
		t.Fatalf("a kind was appended after %v (%v) — raise lastRequestKind "+
			"(authority's TestEveryKindIsClassified guards its own bound, lastKind)", lastRequestKind, next)
	}
}
