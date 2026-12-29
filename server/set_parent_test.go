package server

import (
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

func sendSetParent(t *testing.T, h *TaskHandler, conn *fakeConn, req protocol.SetParentRequest) protocol.SetParentResponse {
	t.Helper()
	tc := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_SetParent, RequestId: 1}}
	tc.SetSetParent(req)
	h.Handle(conn, encodeTaskControlRequest(t, tc))
	resp := lastTaskControlResponse(t, conn)
	got := resp.SetParent()
	if got == nil {
		t.Fatalf("no set_parent response (kind %v)", resp.Kind)
	}
	return *got
}

// A task without the reparent bit is refused by the central gate before the
// handler runs, whatever it names.
func TestSetParentWithoutTheBitIsDenied(t *testing.T) {
	h, _, c, _, u := scopeFixture(t)
	setCaps := func(hex string, caps protocol.Capability) {
		if _, ok := h.Tasks.SetCaps(gate.TestPermit[gate.Regrant]("", 0), hex, GrantUpdate{Caps: true, To: authority.Grant{Caps: caps}}, AuthorityWrite{}); !ok {
			t.Fatal("SetCaps: task not found")
		}
	}
	setCaps(c, protocol.Capability_All&^protocol.Capability_Reparent)
	conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9910-1")}
	h.recordIdentity(conn.ConnectionID(), h.connGenOf(conn.ConnectionID()), gate.TaskIdentity(hexToTaskID(t, c), [32]byte{}))
	tc := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_SetParent, RequestId: 1}}
	tc.SetSetParent(protocol.SetParentRequest{TaskId: hexToTaskID(t, u), ParentId: hexToTaskID(t, c)})
	h.Handle(conn, encodeTaskControlRequest(t, tc))
	if resp := lastTaskControlResponse(t, conn); resp.Kind != protocol.TaskControlKind_PermissionDenied {
		t.Fatalf("kind = %v, want permission_denied", resp.Kind)
	}
}

// A task holding the bit moves a strict descendant under itself or another
// descendant, and nothing outside its subtree.
func TestSetParentByTask(t *testing.T) {
	h, p, c, g, u := scopeFixture(t)
	// p -> c -> g, and u is a stranger. Add d under p, a sibling of c.
	d := h.Tasks.Create("/r", "d", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent),
		hexToTaskID(t, p), "", protocol.RunnerSelector{}, nil,
		authority.Grant{Caps: protocol.Capability_All &^ protocol.Capability_BoardObserve}, "")
	conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9920-1")}
	h.recordIdentity(conn.ConnectionID(), h.connGenOf(conn.ConnectionID()), gate.TaskIdentity(hexToTaskID(t, p), [32]byte{}))
	creatorOf := func(hex string) protocol.TaskID { e, _ := h.Tasks.Get(hex); return e.CreatorTaskID }

	// Adopt the grandchild g under p itself.
	if got := sendSetParent(t, h, conn, protocol.SetParentRequest{TaskId: hexToTaskID(t, g), ParentId: hexToTaskID(t, p)}); got.Status != protocol.SetParentStatus_Ok {
		t.Fatalf("adopt grandchild: %v", got.Status)
	}
	e, _ := h.Tasks.Get(g)
	if creatorOf(g) != hexToTaskID(t, p) || e.ParentChangedBy != hexToTaskID(t, p) || e.ParentChangedAt.IsZero() {
		t.Fatalf("g: creator=%x by=%x at=%v", creatorOf(g).Id, e.ParentChangedBy.Id, e.ParentChangedAt)
	}
	// Move c under its sibling d.
	if got := sendSetParent(t, h, conn, protocol.SetParentRequest{TaskId: hexToTaskID(t, c), ParentId: hexToTaskID(t, d)}); got.Status != protocol.SetParentStatus_Ok {
		t.Fatalf("under sibling: %v", got.Status)
	}
	// Refused: the caller itself, a stranger as target, a stranger as parent, the root.
	for name, req := range map[string]protocol.SetParentRequest{
		"self target":     {TaskId: hexToTaskID(t, p), ParentId: hexToTaskID(t, d)},
		"stranger target": {TaskId: hexToTaskID(t, u), ParentId: hexToTaskID(t, p)},
	} {
		if got := sendSetParent(t, h, conn, req); got.Status != protocol.SetParentStatus_NotFound {
			t.Errorf("%s: %v, want not_found", name, got.Status)
		}
	}
	for name, req := range map[string]protocol.SetParentRequest{
		"stranger parent": {TaskId: hexToTaskID(t, d), ParentId: hexToTaskID(t, u)},
		"root":            {TaskId: hexToTaskID(t, d)},
	} {
		if got := sendSetParent(t, h, conn, req); got.Status != protocol.SetParentStatus_ParentNotFound {
			t.Errorf("%s: %v, want parent_not_found", name, got.Status)
		}
	}
	if creatorOf(u) != (protocol.TaskID{}) || creatorOf(d) != hexToTaskID(t, p) {
		t.Fatal("a refused request moved a link")
	}
	// Swap: c is now under d; swapping c with its parent d is allowed (d is a
	// strict descendant), but swapping d (parent p = the caller) is not.
	swapReq := func(hex string) protocol.SetParentRequest {
		r := protocol.SetParentRequest{TaskId: hexToTaskID(t, hex)}
		r.SetSwap(true)
		return r
	}
	if got := sendSetParent(t, h, conn, swapReq(d)); got.Status != protocol.SetParentStatus_NotFound {
		t.Errorf("swap with the caller as parent: %v, want not_found", got.Status)
	}
	if got := sendSetParent(t, h, conn, swapReq(c)); got.Status != protocol.SetParentStatus_Ok {
		t.Errorf("swap under a descendant: %v, want ok", got.Status)
	}
	if creatorOf(c) != hexToTaskID(t, p) || creatorOf(d) != hexToTaskID(t, c) {
		t.Fatalf("after swap: c.creator=%x d.creator=%x", creatorOf(c).Id, creatorOf(d).Id)
	}
	if ed, _ := h.Tasks.Get(d); ed.ParentChangedBy != hexToTaskID(t, p) {
		t.Fatal("the swap did not record the mover on the former parent")
	}
}

// The operator's move records a zero actor and a time.
func TestSetParentByOperatorRecordsTimeNotActor(t *testing.T) {
	h, _, c, _, _ := scopeFixture(t)
	opConn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9921-1")}
	recordOperator(h, opConn.ConnectionID())
	if got := sendSetParent(t, h, opConn, protocol.SetParentRequest{TaskId: hexToTaskID(t, c)}); got.Status != protocol.SetParentStatus_Ok {
		t.Fatalf("detach: %v", got.Status)
	}
	e, _ := h.Tasks.Get(c)
	if e.ParentChangedBy != (protocol.TaskID{}) || e.ParentChangedAt.IsZero() {
		t.Fatalf("by=%x at=%v", e.ParentChangedBy.Id, e.ParentChangedAt)
	}
}

// authority.DescendantsOf seeds the walk with its own root, so parent==target is inside
// the same predicate as parent∈descendants — both must answer would_cycle.
func TestSetParentRejectsCycles(t *testing.T) {
	h, p, c, g, _ := scopeFixture(t)
	opConn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9911-1")}

	// g is a descendant of c.
	recordOperator(h, opConn.ConnectionID())
	got := sendSetParent(t, h, opConn, protocol.SetParentRequest{
		TaskId: hexToTaskID(t, c), ParentId: hexToTaskID(t, g),
	})
	if got.Status != protocol.SetParentStatus_WouldCycle {
		t.Fatalf("descendant parent: status = %v, want would_cycle", got.Status)
	}
	// self-parent.
	got = sendSetParent(t, h, opConn, protocol.SetParentRequest{
		TaskId: hexToTaskID(t, c), ParentId: hexToTaskID(t, c),
	})
	if got.Status != protocol.SetParentStatus_WouldCycle {
		t.Fatalf("self parent: status = %v, want would_cycle", got.Status)
	}
	if e, _ := h.Tasks.Get(c); e.CreatorTaskID != hexToTaskID(t, p) {
		t.Fatal("a rejected request moved the link anyway")
	}
}

func TestSetParentDetachAndRepoint(t *testing.T) {
	h, p, c, _, u := scopeFixture(t)
	opConn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9912-1")}

	// Detach c to the root.
	recordOperator(h, opConn.ConnectionID())
	got := sendSetParent(t, h, opConn, protocol.SetParentRequest{TaskId: hexToTaskID(t, c)})
	if got.Status != protocol.SetParentStatus_Ok {
		t.Fatalf("detach: status = %v, want ok", got.Status)
	}
	if got.OldParent != hexToTaskID(t, p) || got.NewParent.Id != ([16]byte{}) {
		t.Fatalf("detach echo: old=%x new=%x", got.OldParent.Id, got.NewParent.Id)
	}
	// Re-point u under c.
	got = sendSetParent(t, h, opConn, protocol.SetParentRequest{
		TaskId: hexToTaskID(t, u), ParentId: hexToTaskID(t, c),
	})
	if got.Status != protocol.SetParentStatus_Ok || got.NewParent != hexToTaskID(t, c) {
		t.Fatalf("repoint: status=%v new=%x", got.Status, got.NewParent.Id)
	}
	// Unknown parent.
	var ghost protocol.TaskID
	ghost.Id[0] = 0xEE
	got = sendSetParent(t, h, opConn, protocol.SetParentRequest{
		TaskId: hexToTaskID(t, u), ParentId: ghost,
	})
	if got.Status != protocol.SetParentStatus_ParentNotFound {
		t.Fatalf("ghost parent: status = %v, want parent_not_found", got.Status)
	}
	// Unknown target.
	got = sendSetParent(t, h, opConn, protocol.SetParentRequest{TaskId: ghost})
	if got.Status != protocol.SetParentStatus_NotFound {
		t.Fatalf("ghost target: status = %v, want not_found", got.Status)
	}
}

func TestSetParentSwap(t *testing.T) {
	h, p, c, g, _ := scopeFixture(t)
	opConn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9913-1")}

	// A sibling of g under c must not move.
	sib := h.Tasks.Create("/r", "sib", protocol.TaskKind_Oneshot,
		protocol.CallerOf(protocol.CallerKind_Agent), hexToTaskID(t, c), "", protocol.RunnerSelector{},
		nil, authority.Grant{Caps: protocol.Capability_Cancel, Scope: authority.Scope{}},

		"")

	capsBefore := map[string]protocol.Capability{}
	for _, id := range []string{p, c, g, sib} {
		e, _ := h.Tasks.Get(id)
		capsBefore[id] = e.Capabilities
	}

	// swap with a non-zero parent_id is rejected, not ignored.
	req := protocol.SetParentRequest{TaskId: hexToTaskID(t, g), ParentId: hexToTaskID(t, p)}
	req.SetSwap(true)
	recordOperator(h, opConn.ConnectionID())
	if got := sendSetParent(t, h, opConn, req); got.Status != protocol.SetParentStatus_SwapTakesNoParent {
		t.Fatalf("swap+parent: status = %v, want swap_takes_no_parent", got.Status)
	}

	// swap on an operator-rooted task: nothing to invert.
	req = protocol.SetParentRequest{TaskId: hexToTaskID(t, p)}
	req.SetSwap(true)
	if got := sendSetParent(t, h, opConn, req); got.Status != protocol.SetParentStatus_NoParent {
		t.Fatalf("root swap: status = %v, want no_parent", got.Status)
	}

	// p → c → g: swap(g) puts g under p and c under g.
	req = protocol.SetParentRequest{TaskId: hexToTaskID(t, g)}
	req.SetSwap(true)
	got := sendSetParent(t, h, opConn, req)
	if got.Status != protocol.SetParentStatus_Ok {
		t.Fatalf("swap: status = %v, want ok", got.Status)
	}
	if got.OldParent != hexToTaskID(t, c) || got.NewParent != hexToTaskID(t, p) || got.SwappedId != hexToTaskID(t, c) {
		t.Fatalf("swap echo: old=%x new=%x swapped=%x", got.OldParent.Id, got.NewParent.Id, got.SwappedId.Id)
	}
	if e, _ := h.Tasks.Get(g); e.CreatorTaskID != hexToTaskID(t, p) {
		t.Fatalf("g's parent = %x, want p", e.CreatorTaskID.Id)
	}
	if e, _ := h.Tasks.Get(c); e.CreatorTaskID != hexToTaskID(t, g) {
		t.Fatalf("c's parent = %x, want g", e.CreatorTaskID.Id)
	}
	if e, _ := h.Tasks.Get(sib); e.CreatorTaskID != hexToTaskID(t, c) {
		t.Fatal("sibling moved; must stay under c")
	}
	// No caps changed anywhere.
	for id, want := range capsBefore {
		if e, _ := h.Tasks.Get(id); e.Capabilities != want {
			t.Fatalf("caps of %s changed: %v -> %v", id[:8], want, e.Capabilities)
		}
	}

	// swap(g) again: g is now under p (the root task); c follows g. This is
	// the P=zero shape one level up: swap(p's child) where the parent is
	// operator-rooted.
	req = protocol.SetParentRequest{TaskId: hexToTaskID(t, g)}
	req.SetSwap(true)
	got = sendSetParent(t, h, opConn, req)
	if got.Status != protocol.SetParentStatus_Ok || got.NewParent.Id != ([16]byte{}) {
		t.Fatalf("swap to root: status=%v new=%x, want ok/(root)", got.Status, got.NewParent.Id)
	}
	if e, _ := h.Tasks.Get(g); e.CreatorTaskID.Id != ([16]byte{}) {
		t.Fatal("g should now be operator-rooted")
	}
	if e, _ := h.Tasks.Get(p); e.CreatorTaskID != hexToTaskID(t, g) {
		t.Fatal("p should now be under g")
	}
}

// After a swap the subtree walk follows the new edges: the promoted task sees
// its former parent; the demoted one no longer sees its former child.
func TestSetParentSwapMovesScope(t *testing.T) {
	h, _, c, g, _ := scopeFixture(t)
	opConn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9914-1")}

	req := protocol.SetParentRequest{TaskId: hexToTaskID(t, g)}
	req.SetSwap(true)
	recordOperator(h, opConn.ConnectionID())
	if got := sendSetParent(t, h, opConn, req); got.Status != protocol.SetParentStatus_Ok {
		t.Fatalf("swap: %v", got.Status)
	}

	gCID := bindPrincipal(t, h, g)
	all, allowed := pOf(h, gCID).ActionSet(protocol.Capability_Cancel)
	if all || !allowed[c] {
		t.Fatalf("g's subtree after swap: all=%v allowed[c]=%v, want c inside", all, allowed[c])
	}
	cCID := bindPrincipal(t, h, c)
	all, allowed = pOf(h, cCID).ActionSet(protocol.Capability_Cancel)
	if all || allowed[g] {
		t.Fatalf("c's subtree after swap: all=%v allowed[g]=%v, want g outside", all, allowed[g])
	}
}

// A dangling current-parent link (pruned creator) answers parent_not_found on
// the swap path rather than writing garbage.
func TestSetParentSwapDanglingParent(t *testing.T) {
	h, _, c, _, _ := scopeFixture(t)
	opConn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9915-1")}
	var ghost protocol.TaskID
	ghost.Id[15] = 0xEE
	if _, err := h.Tasks.SetParent(gate.TestPermit[gate.Reparent]("", 0), c, ghost, protocol.TaskID{}); err != nil {
		t.Fatal("fixture: SetParent to a dangling id failed")
	}
	req := protocol.SetParentRequest{TaskId: hexToTaskID(t, c)}
	req.SetSwap(true)
	recordOperator(h, opConn.ConnectionID())
	if got := sendSetParent(t, h, opConn, req); got.Status != protocol.SetParentStatus_ParentNotFound {
		t.Fatalf("status = %v, want parent_not_found", got.Status)
	}
}

// Reparenting does not look at the target's status: a task that has ended
// moves, and swaps with its parent, like a running one. The handler's doc
// comment said "a live task" for a while, which read as a restriction there
// never was; this pins that there is none.
func TestSetParentMovesAnEndedTask(t *testing.T) {
	h, p, c, g, _ := scopeFixture(t)
	// p -> c -> g. End both descendants: g succeeded, c failed.
	h.Tasks.Finish(g, 0, nil)
	h.Tasks.Finish(c, 1, nil)
	for _, id := range []string{g, c} {
		if e, _ := h.Tasks.Get(id); e.Status != protocol.TaskStatus_Succeeded && e.Status != protocol.TaskStatus_Failed {
			t.Fatalf("fixture: %s is %v, want a terminal status", id[:8], e.Status)
		}
	}
	conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9930-1")}
	h.recordIdentity(conn.ConnectionID(), h.connGenOf(conn.ConnectionID()), gate.TaskIdentity(hexToTaskID(t, p), [32]byte{}))
	creatorOf := func(hex string) protocol.TaskID { e, _ := h.Tasks.Get(hex); return e.CreatorTaskID }

	// The ended grandchild is adopted by the caller.
	if got := sendSetParent(t, h, conn, protocol.SetParentRequest{TaskId: hexToTaskID(t, g), ParentId: hexToTaskID(t, p)}); got.Status != protocol.SetParentStatus_Ok {
		t.Fatalf("move an ended task: %v", got.Status)
	}
	if creatorOf(g) != hexToTaskID(t, p) {
		t.Fatalf("g.creator = %x, want p", creatorOf(g).Id)
	}
	// Back under c (also ended), then swap g with its ended parent c.
	if got := sendSetParent(t, h, conn, protocol.SetParentRequest{TaskId: hexToTaskID(t, g), ParentId: hexToTaskID(t, c)}); got.Status != protocol.SetParentStatus_Ok {
		t.Fatalf("move an ended task under an ended parent: %v", got.Status)
	}
	swap := protocol.SetParentRequest{TaskId: hexToTaskID(t, g)}
	swap.SetSwap(true)
	if got := sendSetParent(t, h, conn, swap); got.Status != protocol.SetParentStatus_Ok {
		t.Fatalf("swap an ended task with its ended parent: %v", got.Status)
	}
	if creatorOf(g) != hexToTaskID(t, p) || creatorOf(c) != hexToTaskID(t, g) {
		t.Fatalf("after swap: g.creator=%x c.creator=%x", creatorOf(g).Id, creatorOf(c).Id)
	}
}
