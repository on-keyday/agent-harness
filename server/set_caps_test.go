package server

import (
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

func sendSetCaps(t *testing.T, h *TaskHandler, conn *fakeConn, req protocol.SetCapsRequest) protocol.SetCapsResponse {
	t.Helper()
	tc := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_SetCaps, RequestId: 1}}
	tc.SetSetCaps(req)
	h.Handle(conn, encodeTaskControlRequest(t, tc))
	resp := lastTaskControlResponse(t, conn)
	got := resp.SetCaps()
	if got == nil {
		t.Fatalf("no set_caps response (kind %v)", resp.Kind)
	}
	return *got
}

// A task caller may re-grant only its own descendants (delegated-regrant R1);
// any other target answers not_found (R4), and nothing changes. The free
// rewrite stays the operator's: a bit authorising it would grant itself all.
func TestSetCapsTaskCallerOutsideItsSubtreeIsNotFound(t *testing.T) {
	h, _, c, _, u := scopeFixture(t)
	conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9900-1")}
	h.recordIdentity(conn.ConnectionID(), h.connGenOf(conn.ConnectionID()), gate.TaskIdentity(hexToTaskID(t, c), [32]byte{}))

	req := protocol.SetCapsRequest{TaskId: hexToTaskID(t, u), Caps: protocol.Capability_All}
	req.SetCapsPresent(true)
	got := sendSetCaps(t, h, conn, req)
	if got.Status != protocol.SetCapsStatus_NotFound {
		t.Fatalf("status = %v, want not_found", got.Status)
	}
	if e, _ := h.Tasks.Get(u); e.Capabilities == protocol.Capability_All {
		t.Fatal("a confined caller raised another task's caps")
	}
}

// Enforcement re-reads the store per request, so the new authority is in force
// on the target's next RPC with nothing restarted.
func TestSetCapsIsLive(t *testing.T) {
	h, _, c, _, _ := scopeFixture(t)
	opConn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9901-1")}
	victimCID := bindPrincipal(t, h, c)

	if !hasCap(pOf(h, victimCID).Held().Caps(), protocol.Capability_Cancel) {
		t.Fatal("fixture precondition: the task should start with cancel")
	}
	req := protocol.SetCapsRequest{TaskId: hexToTaskID(t, c), Caps: protocol.Capability_None}
	req.SetCapsPresent(true)
	recordOperator(h, opConn.ConnectionID())
	if got := sendSetCaps(t, h, opConn, req); got.Status != protocol.SetCapsStatus_Ok {
		t.Fatalf("status = %v, want ok", got.Status)
	}
	if hasCap(pOf(h, victimCID).Held().Caps(), protocol.Capability_Cancel) {
		t.Fatal("the revoked cap is still in force on the next lookup")
	}
}

// Attenuation happens at spawn, so a revoked parent keeps reaching through a
// child it created while still wide. --cascade re-imposes the invariant.
func TestSetCapsCascadeClampsDescendants(t *testing.T) {
	h, _, c, g, _ := scopeFixture(t)
	opConn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9902-1")}

	// Without cascade the grandchild keeps what it was given.
	req := protocol.SetCapsRequest{TaskId: hexToTaskID(t, c), Caps: protocol.Capability_FileRead}
	req.SetCapsPresent(true)
	recordOperator(h, opConn.ConnectionID())
	got := sendSetCaps(t, h, opConn, req)
	if len(got.Affected) != 1 {
		t.Fatalf("affected = %d, want 1 without cascade", len(got.Affected))
	}
	if ge, _ := h.Tasks.Get(g); !hasCap(ge.Capabilities, protocol.Capability_Cancel) {
		t.Fatal("the descendant was clamped without --cascade")
	}

	// With cascade it is AND'd down and the base is clamped.
	req = protocol.SetCapsRequest{
		TaskId: hexToTaskID(t, c),
		Caps:   protocol.Capability_FileRead,
		Scope:  authority.Scope{Base: protocol.ScopeBase_None}.ToWire(),
	}
	req.SetCapsPresent(true)
	req.SetScopePresent(true)
	req.SetCascade(true)
	got = sendSetCaps(t, h, opConn, req)
	if got.Status != protocol.SetCapsStatus_Ok {
		t.Fatalf("status = %v, want ok", got.Status)
	}
	if len(got.Affected) != 2 {
		t.Fatalf("affected = %d, want the target plus its descendant", len(got.Affected))
	}
	ge, _ := h.Tasks.Get(g)
	if hasCap(ge.Capabilities, protocol.Capability_Cancel) {
		t.Error("the descendant kept a cap the parent no longer holds")
	}
	if ge.Scope.Base != protocol.ScopeBase_None {
		t.Errorf("descendant base = %v, want it clamped to none", ge.Scope.Base)
	}
}

// A narrowing must reach in-flight work; a widening must not.
func TestSetCapsDropsConnsOnlyWhenNarrowing(t *testing.T) {
	h, _, c, _, _ := scopeFixture(t)
	opConn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9903-1")}
	var dropped []string
	h.DropConnsForPrincipal = func(id string) int { dropped = append(dropped, id); return 2 }

	// Start narrow so the next call is unambiguously a widening.
	h.Tasks.SetCaps(gate.TestPermit[gate.Regrant]("", 0), c, GrantUpdate{Caps: true, Scope: false, To: authority.Grant{Caps: protocol.Capability_FileRead, Scope: authority.Scope{}}}, AuthorityWrite{}) //nolint:errcheck

	widen := protocol.SetCapsRequest{TaskId: hexToTaskID(t, c), Caps: protocol.Capability_All}
	widen.SetCapsPresent(true)
	recordOperator(h, opConn.ConnectionID())
	if got := sendSetCaps(t, h, opConn, widen); got.ConnsClosed != 0 {
		t.Errorf("conns_closed = %d on a pure widening, want 0", got.ConnsClosed)
	}
	if len(dropped) != 0 {
		t.Fatalf("dropped %v on a widening", dropped)
	}

	narrow := protocol.SetCapsRequest{TaskId: hexToTaskID(t, c), Caps: protocol.Capability_None}
	narrow.SetCapsPresent(true)
	got := sendSetCaps(t, h, opConn, narrow)
	if got.ConnsClosed != 2 || len(dropped) != 1 || dropped[0] != c {
		t.Fatalf("narrowing: conns_closed=%d dropped=%v, want 2 and [%s]", got.ConnsClosed, dropped, c)
	}

	// --keep-conns opts out.
	dropped = nil
	keep := protocol.SetCapsRequest{TaskId: hexToTaskID(t, c), Caps: protocol.Capability_None,
		Scope: authority.Scope{Base: protocol.ScopeBase_None}.ToWire()}
	keep.SetScopePresent(true)
	keep.SetKeepConns(true)
	if got := sendSetCaps(t, h, opConn, keep); got.ConnsClosed != 0 || len(dropped) != 0 {
		t.Fatalf("--keep-conns still dropped: closed=%d dropped=%v", got.ConnsClosed, dropped)
	}
}

// A descendant's base scope serves every bit it holds that its own overrides do
// not name, so a parent narrowed for ONE bit narrows the descendant's base for
// that bit. The cascade used to compare bases only and left the descendant's
// cancel as wide as before.
func TestSetCapsCascadeHonoursTheParentsOverride(t *testing.T) {
	h, _, c, g, _ := scopeFixture(t)
	opConn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9905-1")}

	req := protocol.SetCapsRequest{TaskId: hexToTaskID(t, c)}
	sc := authority.Scope{Base: protocol.ScopeBase_Global,
		Overrides: []authority.ScopeOverride{{Caps: protocol.Capability_Cancel, Base: protocol.ScopeBase_None}}}
	req.Scope = sc.ToWire()
	req.Overrides = sc.OverridesToWire()
	req.OverridesLen = uint8(len(req.Overrides))
	req.SetScopePresent(true)
	req.SetCascade(true)
	recordOperator(h, opConn.ConnectionID())
	if got := sendSetCaps(t, h, opConn, req); got.Status != protocol.SetCapsStatus_Ok {
		t.Fatalf("status = %v, want ok", got.Status)
	}
	ge, _ := h.Tasks.Get(g)
	if base, _, _ := ge.Scope.ForCap(protocol.Capability_Cancel); base != protocol.ScopeBase_None {
		t.Errorf("descendant's cancel scope = %v, want none like its parent's", base)
	}
	// Only cancel: the descendant's other bits keep the subtree they had.
	if base, _, _ := ge.Scope.ForCap(protocol.Capability_FileRead); base != protocol.ScopeBase_Subtree {
		t.Errorf("descendant's file_read scope = %v, want subtree, untouched by a cancel-only narrowing", base)
	}
	if err := authority.Validate(ge.Scope); err != nil {
		t.Errorf("descendant's scope is not legal: %v", err)
	}
}

// A cascade keeps the override of a bit the descendant exercises without
// holding it: dropping exec_view's override from an exec_control holder would
// hand its view attaches the wider base scope.
func TestSetCapsCascadeKeepsOverridesOfExercisedBits(t *testing.T) {
	h, _, c, g, _ := scopeFixture(t)
	opConn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9907-1")}
	h.Tasks.SetCaps(gate.TestPermit[gate.Regrant]("", 0), g, GrantUpdate{Caps: true, Scope: true, To: authority.Grant{Caps: protocol.Capability_ExecControl, Scope: authority.Scope{Base: protocol.ScopeBase_Subtree,
		Overrides: []authority.ScopeOverride{{Caps: protocol.Capability_ExecView, Base: protocol.ScopeBase_None}}}}},
		AuthorityWrite{})

	req := protocol.SetCapsRequest{TaskId: hexToTaskID(t, c), Scope: authority.Scope{Base: protocol.ScopeBase_Subtree}.ToWire()}
	req.SetScopePresent(true)
	req.SetCascade(true)
	recordOperator(h, opConn.ConnectionID())
	if got := sendSetCaps(t, h, opConn, req); got.Status != protocol.SetCapsStatus_Ok {
		t.Fatalf("status = %v, want ok", got.Status)
	}
	ge, _ := h.Tasks.Get(g)
	if base, _, _ := ge.Scope.ForCap(protocol.Capability_ExecView); base != protocol.ScopeBase_None {
		t.Errorf("exec_view = %v, want none kept: the descendant view-attaches through it", base)
	}
}

// A cascade keeps what is still inside the parent's reach. It used to keep only
// the parent's own id and its explicit ids, so it dropped a descendant's id for
// a task inside the parent's subtree.
func TestSetCapsCascadeKeepsIDsInsideTheParentsReach(t *testing.T) {
	h, p, c, g, u := scopeFixture(t)
	opConn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9906-1")}
	h.Tasks.SetCaps(gate.TestPermit[gate.Regrant]("", 0), p, GrantUpdate{Caps: false, Scope: true, To: authority.Grant{Caps: 0, Scope: authority.Scope{Base: protocol.ScopeBase_Subtree, VisIDs: []string{u}}}}, AuthorityWrite{})                      //nolint:errcheck
	h.Tasks.SetCaps(gate.TestPermit[gate.Regrant]("", 0), c, GrantUpdate{Caps: false, Scope: true, To: authority.Grant{Caps: 0, Scope: authority.Scope{Base: protocol.ScopeBase_None, IDs: []string{g, u}, VisIDs: []string{g, u}}}}, AuthorityWrite{}) //nolint:errcheck

	req := protocol.SetCapsRequest{TaskId: hexToTaskID(t, p),
		Scope: authority.Scope{Base: protocol.ScopeBase_Subtree, VisIDs: []string{u}}.ToWire()}
	req.SetScopePresent(true)
	req.SetCascade(true)
	recordOperator(h, opConn.ConnectionID())
	if got := sendSetCaps(t, h, opConn, req); got.Status != protocol.SetCapsStatus_Ok {
		t.Fatalf("status = %v, want ok", got.Status)
	}
	ce, _ := h.Tasks.Get(c)
	if len(ce.Scope.IDs) != 1 || ce.Scope.IDs[0] != g {
		t.Errorf("action ids = %v, want [%s]: g is in the parent's subtree, u is only visible to it", ce.Scope.IDs, g)
	}
	if len(ce.Scope.VisIDs) != 2 {
		t.Errorf("view-only ids = %v, want both kept: the parent sees g and u", ce.Scope.VisIDs)
	}
}

func TestSetCapsMissingTask(t *testing.T) {
	h, _, _, _, _ := scopeFixture(t)
	opConn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9904-1")}
	req := protocol.SetCapsRequest{Caps: protocol.Capability_All}
	req.SetCapsPresent(true)
	if got := sendSetCaps(t, h, opConn, req); got.Status != protocol.SetCapsStatus_NotFound {
		t.Fatalf("status = %v, want not_found", got.Status)
	}
}
