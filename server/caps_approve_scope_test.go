package server

import (
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	trsf "github.com/on-keyday/objtrsf/trsf"
)

// caps approve --scope-for / --grant-condition (issue 759a4d6c): an approval
// carries, on a stream, overrides narrowing the bits it grants; they are added
// to the task's scope in the same caps set.

const capsScopeStream = 9

func scopeOverride(caps protocol.Capability, base protocol.ScopeBase, excludeSelf bool, ids ...string) protocol.ScopeOverride {
	o := protocol.ScopeOverride{Caps: caps, Base: base}
	o.SetExcludeSelf(excludeSelf)
	var tids []protocol.TaskID
	for _, id := range ids {
		tids = append(tids, taskIDFromHex(id))
	}
	o.SetIds(tids)
	return o
}

func approveScopeBody(ovs []protocol.ScopeOverride, conds ...protocol.GrantCondition) *protocol.CapsApproveScope {
	var b protocol.CapsApproveScope
	b.SetOverrides(ovs)
	b.GrantConditions.SetConditions(conds)
	return &b
}

// capsReqDecideScoped sends a caps_request_decide whose scope_stream_id names
// body (nil: no stream).
func capsReqDecideScoped(t *testing.T, e *issueEnv, conn *fakeConn, task string, caps protocol.Capability, approve bool,
	action protocol.CapsRequestAction, body *protocol.CapsApproveScope) protocol.CapsRequestResponse {
	t.Helper()
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_CapsRequestDecide, RequestId: 42}}
	d := protocol.CapsRequestDecideRequest{TaskId: taskIDFromHex(task), Caps: caps, Action: action}
	d.SetApprove(approve)
	streams := map[trsf.StreamID]trsf.ReceiveStream{}
	if body != nil {
		d.ScopeStreamId = capsScopeStream
		streams[capsScopeStream] = &fakeRecv{data: body.MustAppend(nil)}
	}
	req.SetCapsRequestDecide(d)
	before := len(conn.Sent())
	e.h.Handle(gcConn{fakeConn: conn, streams: streams}, encodeTaskControlRequest(t, req))
	deadline := time.Now().Add(3 * time.Second)
	for len(conn.Sent()) == before {
		if time.Now().After(deadline) {
			t.Fatal("caps_request_decide: no response")
		}
		time.Sleep(time.Millisecond)
	}
	resp := lastTaskControlResponse(t, conn)
	r := resp.CapsRequestDecide()
	if r == nil {
		t.Fatalf("answered %v", resp.Kind)
	}
	return *r
}

func taskScope(t *testing.T, e *issueEnv, id string) authority.Scope {
	t.Helper()
	te, ok := e.h.Tasks.Get(id)
	if !ok {
		t.Fatalf("no task %s", id)
	}
	return te.Scope
}

// The operator approves two bits, one at a time, each with its own override:
// the bits are added, each override joins the scope, the base and the first
// override stay.
func TestCapsApproveScopeForAddsOverrides(t *testing.T) {
	e := newCapsReqEnv(t)
	conn, id := e.agent(t, protocol.Capability_Notify, "")
	_, peer := e.agent(t, 0, "")
	capsReqFile(t, e, conn, protocol.Capability_ExecCowrite|protocol.Capability_FileRead, "")
	op := e.operator()

	r := capsReqDecideScoped(t, e, op, id, protocol.Capability_ExecCowrite, true, protocol.CapsRequestAction_Decide,
		approveScopeBody([]protocol.ScopeOverride{scopeOverride(protocol.Capability_ExecCowrite, protocol.ScopeBase_None, false, peer)}))
	if r.Status != protocol.CapsRequestStatus_Ok || r.Bits != protocol.Capability_ExecCowrite {
		t.Fatalf("approve with scope: %v %#x %s", r.Status, uint64(r.Bits), r.Message)
	}
	if got := capsOf(t, e, id); got != protocol.Capability_Notify|protocol.Capability_ExecCowrite {
		t.Fatalf("caps = %s", authority.CapsLabel(got))
	}
	sc := taskScope(t, e, id)
	if sc.Base != protocol.ScopeBase_Subtree || len(sc.Overrides) != 1 {
		t.Fatalf("scope after = %s", sc)
	}
	if base, _, ids := sc.ForCap(protocol.Capability_ExecCowrite); base != protocol.ScopeBase_None || len(ids) != 1 || ids[0] != peer {
		t.Fatalf("exec_cowrite resolves to %v %v", base, ids)
	}
	if base, _, _ := sc.ForCap(protocol.Capability_Notify); base != protocol.ScopeBase_Subtree {
		t.Fatalf("a held bit's scope changed: %v", base)
	}

	r = capsReqDecideScoped(t, e, op, id, protocol.Capability_FileRead, true, protocol.CapsRequestAction_Decide,
		approveScopeBody([]protocol.ScopeOverride{scopeOverride(protocol.Capability_FileRead, protocol.ScopeBase_Subtree, true)}))
	if r.Status != protocol.CapsRequestStatus_Ok {
		t.Fatalf("second approve: %v %s", r.Status, r.Message)
	}
	sc = taskScope(t, e, id)
	if len(sc.Overrides) != 2 {
		t.Fatalf("overrides = %s, want the first kept and the second added", sc)
	}
	if base, excl, _ := sc.ForCap(protocol.Capability_FileRead); base != protocol.ScopeBase_Subtree || !excl {
		t.Fatalf("file_read resolves to %v exclude_self=%v, want descendants", base, excl)
	}
	if e.h.CapsRequests.Pending(id) != 0 {
		t.Fatal("an approved bit is still pending")
	}
}

// A grant condition rides with its override, as on caps set.
func TestCapsApproveScopeForWithGrantCondition(t *testing.T) {
	e := newCapsReqEnv(t)
	conn, id := e.agent(t, 0, "")
	capsReqFile(t, e, conn, protocol.Capability_ForwardLocal, "")
	o := scopeOverride(protocol.Capability_ForwardLocal, protocol.ScopeBase_Subtree, false)
	o.SetConditioned(true)
	var pr protocol.PortRangeCondition
	pr.SetSpans([]protocol.PortSpan{{Lo: 8080, Hi: 8080}})
	cond := protocol.GrantCondition{Caps: protocol.Capability_ForwardLocal, Kind: protocol.ConditionKind_PortRange}
	cond.SetPortRange(pr)
	r := capsReqDecideScoped(t, e, e.operator(), id, 0, true, protocol.CapsRequestAction_Decide, approveScopeBody([]protocol.ScopeOverride{o}, cond))
	if r.Status != protocol.CapsRequestStatus_Ok {
		t.Fatalf("approve with a condition: %v %s", r.Status, r.Message)
	}
	c := taskScope(t, e, id).CondFor(protocol.Capability_ForwardLocal)
	if c == nil || c.Label() != "ports:8080" {
		t.Fatalf("condition = %v", c)
	}
}

// A regranter approves with a scope inside its bound: the same path as the
// operator, through grantFor.
func TestCapsApproveScopeForByARegranter(t *testing.T) {
	e := newCapsReqEnv(t)
	parentConn, parent := e.agent(t, protocol.Capability_Resume|protocol.Capability_Spawn|protocol.Capability_Notify, "")
	childConn, child := e.agent(t, 0, parent)
	capsReqFile(t, e, childConn, protocol.Capability_Notify, "")
	r := capsReqDecideScoped(t, e, parentConn, child, 0, true, protocol.CapsRequestAction_Decide,
		approveScopeBody([]protocol.ScopeOverride{scopeOverride(protocol.Capability_Notify, protocol.ScopeBase_None, false)}))
	if r.Status != protocol.CapsRequestStatus_Ok {
		t.Fatalf("regranter approve with scope: %v %s", r.Status, r.Message)
	}
	if base, _, _ := taskScope(t, e, child).ForCap(protocol.Capability_Notify); base != protocol.ScopeBase_None {
		t.Fatalf("notify resolves to %v", base)
	}
}

// Every refusal writes nothing and leaves the entry pending; each sits beside
// the positive control above.
func TestCapsApproveScopeRefusals(t *testing.T) {
	e := newCapsReqEnv(t)
	conn, id := e.agent(t, 0, "")
	capsReqFile(t, e, conn, protocol.Capability_ExecCowrite|protocol.Capability_Notify, "")
	op := e.operator()
	unchanged := func(what string) {
		t.Helper()
		if got := capsOf(t, e, id); got != 0 {
			t.Fatalf("%s: caps became %s", what, authority.CapsLabel(got))
		}
		if len(taskScope(t, e, id).Overrides) != 0 {
			t.Fatalf("%s: the scope was written", what)
		}
		if e.h.CapsRequests.Pending(id) != protocol.Capability_ExecCowrite|protocol.Capability_Notify {
			t.Fatalf("%s: an entry is no longer pending", what)
		}
	}
	cowrite := []protocol.ScopeOverride{scopeOverride(protocol.Capability_ExecCowrite, protocol.ScopeBase_None, false)}

	// An override naming a bit this approval does not grant.
	r := capsReqDecideScoped(t, e, op, id, protocol.Capability_Notify, true, protocol.CapsRequestAction_Decide, approveScopeBody(cowrite))
	if r.Status != protocol.CapsRequestStatus_BadScope || !strings.Contains(string(r.Message), "exec_cowrite") {
		t.Fatalf("override outside the decided bits: %v %q", r.Status, r.Message)
	}
	unchanged("outside the decided bits")

	// A scope on a rejection, a forget and a withdraw.
	for _, c := range []struct {
		name    string
		approve bool
		action  protocol.CapsRequestAction
	}{{"reject", false, protocol.CapsRequestAction_Decide}, {"forget", false, protocol.CapsRequestAction_Forget},
		{"withdraw", false, protocol.CapsRequestAction_Withdraw}, {"forget with approve set", true, protocol.CapsRequestAction_Forget}} {
		if r := capsReqDecideScoped(t, e, op, id, 0, c.approve, c.action, approveScopeBody(cowrite)); r.Status != protocol.CapsRequestStatus_BadScope {
			t.Fatalf("%s with a scope: %v %s", c.name, r.Status, r.Message)
		}
		unchanged(c.name)
	}

	// A condition with no override.
	var pr protocol.PortRangeCondition
	pr.SetSpans([]protocol.PortSpan{{Lo: 1, Hi: 2}})
	cond := protocol.GrantCondition{Caps: protocol.Capability_ExecCowrite, Kind: protocol.ConditionKind_PortRange}
	cond.SetPortRange(pr)
	if r := capsReqDecideScoped(t, e, op, id, 0, true, protocol.CapsRequestAction_Decide, approveScopeBody(nil, cond)); r.Status != protocol.CapsRequestStatus_BadScope {
		t.Fatalf("a condition with no override: %v %s", r.Status, r.Message)
	}
	unchanged("a condition alone")

	// An override with an empty mask.
	empty := []protocol.ScopeOverride{scopeOverride(0, protocol.ScopeBase_None, false)}
	if r := capsReqDecideScoped(t, e, op, id, 0, true, protocol.CapsRequestAction_Decide, approveScopeBody(empty)); r.Status != protocol.CapsRequestStatus_BadScope {
		t.Fatalf("an empty mask: %v %s", r.Status, r.Message)
	}
	unchanged("an empty mask")

	// Over the stream's bound: refused, not cut.
	big := scopeOverride(protocol.Capability_ExecCowrite, protocol.ScopeBase_None, false)
	ids := make([]protocol.TaskID, protocol.CapsApproveScopeMax/16+1)
	for i := range ids {
		ids[i].Id[0], ids[i].Id[1] = byte(i), byte(i>>8)
	}
	big.SetIds(ids)
	if r := capsReqDecideScoped(t, e, op, id, 0, true, protocol.CapsRequestAction_Decide, approveScopeBody([]protocol.ScopeOverride{big})); r.Status != protocol.CapsRequestStatus_BadScope ||
		!strings.Contains(string(r.Message), "exceeds") {
		t.Fatalf("an oversized scope: %v %s", r.Status, r.Message)
	}
	unchanged("oversized")
}

// An approval's override may not meet one the task already has: masks stay
// disjoint, and rewriting the task's own rule is caps set's.
func TestCapsApproveScopeMeetsTheTasksOwnOverride(t *testing.T) {
	e := newCapsReqEnv(t)
	own := authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{
		{Caps: protocol.Capability_ExecCowrite | protocol.Capability_ExecControl, Base: protocol.ScopeBase_None}}}
	conn, id := e.agentScoped(t, 0, own, "")
	capsReqFile(t, e, conn, protocol.Capability_ExecCowrite|protocol.Capability_Notify, "")
	op := e.operator()
	r := capsReqDecideScoped(t, e, op, id, protocol.Capability_ExecCowrite, true, protocol.CapsRequestAction_Decide,
		approveScopeBody([]protocol.ScopeOverride{scopeOverride(protocol.Capability_ExecCowrite, protocol.ScopeBase_Global, false)}))
	if r.Status != protocol.CapsRequestStatus_SetCapsRefused || r.SetCapsStatus != protocol.SetCapsStatus_InvalidScope ||
		!strings.Contains(string(r.Message), "already narrows exec_cowrite") {
		t.Fatalf("meeting the task's override: %v/%v %q", r.Status, r.SetCapsStatus, r.Message)
	}
	if capsOf(t, e, id) != 0 {
		t.Fatal("a refused approval granted a bit")
	}
	// Control: another bit, and the task's own override is kept beside it.
	r = capsReqDecideScoped(t, e, op, id, protocol.Capability_Notify, true, protocol.CapsRequestAction_Decide,
		approveScopeBody([]protocol.ScopeOverride{scopeOverride(protocol.Capability_Notify, protocol.ScopeBase_None, false)}))
	if r.Status != protocol.CapsRequestStatus_Ok {
		t.Fatalf("another bit: %v %s", r.Status, r.Message)
	}
	if sc := taskScope(t, e, id); len(sc.Overrides) != 2 {
		t.Fatalf("scope = %s, want the task's override kept and notify's added", sc)
	}
}

// A refused request's scope stream is discarded with it (the router's
// discardThen reads payloadStreamsOf).
func TestCapsRequestStreamsAreNamed(t *testing.T) {
	d := protocol.CapsRequestDecideRequest{ScopeStreamId: 5}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_CapsRequestDecide}}
	req.SetCapsRequestDecide(d)
	if got := payloadStreamsOf(req); len(got) != 1 || got[0] != 5 {
		t.Fatalf("decide: %v", got)
	}
	f := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_CapsRequest}}
	f.SetCapsRequest(protocol.CapsRequestRequest{ReasonStreamId: 6})
	if got := payloadStreamsOf(f); len(got) != 1 || got[0] != 6 {
		t.Fatalf("request: %v", got)
	}
}

// An override may not narrow a bit the task already exercises: holding
// exec_cowrite exercises exec_view, so an approval of exec_view with a range
// would narrow its view attaches (and close its connections). Refused; the
// plain approval of the same bit still goes through.
func TestCapsApproveScopeRefusesAnExercisedBit(t *testing.T) {
	e := newCapsReqEnv(t)
	conn, id := e.agent(t, protocol.Capability_ExecCowrite, "")
	capsReqFile(t, e, conn, protocol.Capability_ExecView, "")
	op := e.operator()
	r := capsReqDecideScoped(t, e, op, id, protocol.Capability_ExecView, true, protocol.CapsRequestAction_Decide,
		approveScopeBody([]protocol.ScopeOverride{scopeOverride(protocol.Capability_ExecView, protocol.ScopeBase_None, false)}))
	if r.Status != protocol.CapsRequestStatus_SetCapsRefused || !strings.Contains(string(r.Message), "already holds exec_view") {
		t.Fatalf("narrowing an exercised bit: %v %q", r.Status, r.Message)
	}
	if len(taskScope(t, e, id).Overrides) != 0 || capsOf(t, e, id) != protocol.Capability_ExecCowrite {
		t.Fatal("a refused approval wrote")
	}
	if r := capsReqDecideScoped(t, e, op, id, protocol.Capability_ExecView, true, protocol.CapsRequestAction_Decide, nil); r.Status != protocol.CapsRequestStatus_Ok {
		t.Fatalf("the plain approval: %v %s", r.Status, r.Message)
	}
}
