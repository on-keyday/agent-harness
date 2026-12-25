package gate

import (
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

func portRange(t *testing.T, lo, hi uint16) *authority.Condition {
	t.Helper()
	cond, err := authority.NewCondition(protocol.ConditionKind_PortRange, nil, []authority.PortSpan{{Lo: lo, Hi: hi}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return cond
}

func wantVerdict(t *testing.T, name string, got Verdict, kind VerdictKind, report protocol.Capability) {
	t.Helper()
	if got.Kind != kind || got.Report != report {
		t.Errorf("%s: verdict %+v, want {%d %v}", name, got, kind, report)
	}
}

// RequireForward reads the bit and its scope with the condition left out, then
// the condition. What the caller sees of tasks changes no answer: each is asked
// under a visibility of none and of every task.
func TestRequireForwardIsTheBitsRange(t *testing.T) {
	f, _, c, g, u := family()
	f.forwards[1] = ForwardFacts{ID: 1, TaskHex: hexOf(u), Direction: protocol.PortForwardDirection_Remote, BindPort: 9000}
	f.forwards[2] = ForwardFacts{ID: 2, TaskHex: hexOf(g), Direction: protocol.PortForwardDirection_Remote, BindPort: 9000}
	p := Resolve(f, TaskIdentity(c, noKey))
	over := func(cond *authority.Condition) []authority.ScopeOverride {
		return []authority.ScopeOverride{{Caps: protocol.Capability_ForwardRemote, Base: protocol.ScopeBase_Subtree, Cond: cond}}
	}
	for _, vis := range []protocol.ScopeBase{protocol.ScopeBase_None, protocol.ScopeBase_Global} {
		scope := func(cond *authority.Condition) authority.Scope {
			return authority.Scope{Base: protocol.ScopeBase_None, VisBase: vis, VisBasePresent: true, Overrides: over(cond)}
		}
		ask := func(what string, id uint64, want VerdictKind) Permit[ForwardDirection] {
			t.Helper()
			pm, v := p.RequireForward(id)
			wantVerdict(t, "visibility "+vis.String()+", "+what, v, want, 0)
			return pm
		}

		withCaps(f, c, protocol.Capability_Cancel)
		f.setScope(c, scope(nil))
		if p.Visible(hexOf(u)) != (vis == protocol.ScopeBase_Global) || p.Visible(hexOf(g)) != (vis == protocol.ScopeBase_Global) {
			t.Fatalf("test setup: visibility %v does not decide what the caller sees", vis)
		}
		ask("bit missing", 2, NotFound)

		withCaps(f, c, protocol.Capability_ForwardRemote)
		ask("out of range", 1, NotFound)
		ask("unknown id", 99, NotFound)
		if pm := ask("in range", 2, Allowed); !pm.Covers(hexOf(g), 2) || pm.Covers(hexOf(g), 1) {
			t.Error("the permit does not cover exactly forward 2 of g")
		}

		// The condition is told apart only inside the range.
		f.setScope(c, scope(portRange(t, 8000, 8010)))
		ask("in range, port outside the condition", 2, OutsideCondition)
		ask("out of range, port outside the condition", 1, NotFound)
	}
}

func TestRequireExecAnswersNotFoundForEveryRefusal(t *testing.T) {
	f, _, c, g, u := family()
	f.execs[1] = ExecFacts{ID: 1, TaskHex: hexOf(u)}
	f.execs[2] = ExecFacts{ID: 2, TaskHex: hexOf(g)}
	f.execs[3] = ExecFacts{ID: 3, TaskHex: hexOf(g), HasAction: true, Action: [16]byte{5}}
	p := Resolve(f, TaskIdentity(c, noKey))
	withCaps(f, c, protocol.Capability_Cancel)
	for _, id := range []uint64{1, 2, 99} {
		if _, v := p.RequireExec(id); v.Kind != NotFound {
			t.Errorf("exec %d without exec_run: %+v", id, v)
		}
	}
	withCaps(f, c, protocol.Capability_ExecRun)
	if _, v := p.RequireExec(1); v.Kind != NotFound {
		t.Errorf("exec of a stranger: %+v", v)
	}
	if pm, v := p.RequireExec(2); v.Kind != Allowed || !pm.Covers(hexOf(g), 2) {
		t.Errorf("exec in reach: %+v", v)
	}
	// An ActionSet-conditioned exec_run stops only the actions it may run,
	// and never a raw argv.
	cond, err := authority.NewCondition(protocol.ConditionKind_ActionSet, [][16]byte{{5}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{{
		Caps: protocol.Capability_ExecRun, Base: protocol.ScopeBase_Subtree, Cond: cond}}})
	if _, v := p.RequireExec(3); v.Kind != Allowed {
		t.Errorf("an action in the set: %+v", v)
	}
	if _, v := p.RequireExec(2); v.Kind != NotFound {
		t.Errorf("a raw argv under an ActionSet condition: %+v", v)
	}
}

// An exec is stopped through the bit of the place it runs in (exec-place spec
// P1): exec_run does not stop one on the host, exec_host does not stop one in
// the task's own environment, and each refusal is NotFound.
func TestRequireExecChecksTheBitOfTheExecsPlace(t *testing.T) {
	f, _, c, g, _ := family()
	f.execs[1] = ExecFacts{ID: 1, TaskHex: hexOf(g)}
	f.execs[2] = ExecFacts{ID: 2, TaskHex: hexOf(g), Host: true}
	p := Resolve(f, TaskIdentity(c, noKey))
	for _, tc := range []struct {
		held        protocol.Capability
		allowed, no uint64
	}{
		{protocol.Capability_ExecRun, 1, 2},
		{protocol.Capability_ExecHost, 2, 1},
	} {
		withCaps(f, c, tc.held)
		if pm, v := p.RequireExec(tc.allowed); v.Kind != Allowed || !pm.Covers(hexOf(g), tc.allowed) {
			t.Errorf("%v holder, exec %d in its place: %+v", tc.held, tc.allowed, v)
		}
		if _, v := p.RequireExec(tc.no); v.Kind != NotFound {
			t.Errorf("%v holder, exec %d in the other place: %+v", tc.held, tc.no, v)
		}
	}
	// A condition on exec_host bounds the host execs alone: the action it
	// names is stopped there, a raw argv on the host is not.
	cond, err := authority.NewCondition(protocol.ConditionKind_ActionSet, [][16]byte{{5}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.execs[3] = ExecFacts{ID: 3, TaskHex: hexOf(g), Host: true, HasAction: true, Action: [16]byte{5}}
	withCaps(f, c, protocol.Capability_ExecRun|protocol.Capability_ExecHost)
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{{
		Caps: protocol.Capability_ExecHost, Base: protocol.ScopeBase_Subtree, Cond: cond}}})
	if _, v := p.RequireExec(3); v.Kind != Allowed {
		t.Errorf("the named action on the host: %+v", v)
	}
	if _, v := p.RequireExec(2); v.Kind != NotFound {
		t.Errorf("a raw argv on the host under an ActionSet condition: %+v", v)
	}
	if _, v := p.RequireExec(1); v.Kind != Allowed {
		t.Errorf("the unconditioned exec_run beside it: %+v", v)
	}
}

// RequireRetention keeps RecordKeep's order: reach before the record is
// looked at, so an out-of-reach caller learns nothing about it.
func TestRequireRetentionOrder(t *testing.T) {
	f, _, c, g, u := family()
	keep := Permit[RecordKeepClause]{ok: true} // RequireClause's "" form
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RecordKeep}}
	req.SetRecordKeep(protocol.RecordKeepRequest{})
	p := Resolve(f, TaskIdentity(c, noKey))
	withCaps(f, c, protocol.Capability_RecordPersist)

	_, v := p.RequireRetention(keep, req, hexOf(u), 1, true, 0)
	wantVerdict(t, "out of reach", v, NotFound, 0)
	if f.retReads != 0 {
		t.Fatalf("the record was looked at for an out-of-reach task (%d reads)", f.retReads)
	}
	_, v = p.RequireRetention(keep, req, hexOf(g), 1, true, 0)
	wantVerdict(t, "no record", v, NotFound, 0)

	// A record kept an hour: shortening it needs record_delete.
	f.retention[retKey(hexOf(g), 1)] = fakeRetention{ttl: time.Hour}
	_, v = p.RequireRetention(keep, req, hexOf(g), 1, false, time.Minute)
	wantVerdict(t, "earlier expiry without record_delete", v, Denied, protocol.Capability_RecordDelete)
	pm, v := p.RequireRetention(keep, req, hexOf(g), 1, true, 0)
	wantVerdict(t, "to forever", v, Allowed, 0)
	if !pm.Covers(hexOf(g), 1) || pm.Covers(hexOf(g), 2) {
		t.Error("the permit does not cover exactly run 1 of g")
	}
	if _, v := p.RequireRetention(Permit[RecordKeepClause]{}, req, hexOf(g), 1, true, 0); v.Kind != NotFound {
		t.Errorf("without the clause's permit: %+v", v)
	}
}

func TestRequireUnbindReportsBothFacts(t *testing.T) {
	f, _, c, g, u := family()
	p := Resolve(f, TaskIdentity(c, noKey))
	withCaps(f, c, protocol.Capability_Cancel)
	if pm, has, reach := p.RequireUnbind(p.Held(), hexOf(g)); has || !reach || pm.Covers(hexOf(g), 0) {
		t.Errorf("no schedule bit, in reach: has=%t reach=%t", has, reach)
	}
	withCaps(f, c, authority.UnbindCap)
	if pm, has, reach := p.RequireUnbind(p.Held(), hexOf(u)); !has || reach || pm.Covers(hexOf(u), 0) {
		t.Errorf("the bit, out of reach: has=%t reach=%t", has, reach)
	}
	if pm, has, reach := p.RequireUnbind(p.Held(), hexOf(g)); !has || !reach || !pm.Covers(hexOf(g), 0) {
		t.Errorf("the bit, in reach: has=%t reach=%t", has, reach)
	}
	// The held snapshot decides the bit, not the live grant.
	if _, has, _ := p.RequireUnbind(p.Held().Narrow(protocol.Capability_Cancel), hexOf(g)); has {
		t.Error("RequireUnbind read the live grant instead of held")
	}
}

func TestRequireRegrant(t *testing.T) {
	f, par, c, g, u := family()
	op := Resolve(f, OperatorIdentity())
	if pm, ok := op.RequireRegrant(hexOf(u)); !ok || !pm.Covers(hexOf(u), 0) || pm.Covers(hexOf(g), 0) {
		t.Error("operator: a permit for exactly the named target")
	}
	p := Resolve(f, TaskIdentity(c, noKey))
	if _, ok := p.RequireRegrant(hexOf(g)); !ok {
		t.Error("a strict descendant in resume scope: refused")
	}
	for name, id := range map[string]protocol.TaskID{"self": c, "its parent": par, "a stranger": u} {
		if _, ok := p.RequireRegrant(hexOf(id)); ok {
			t.Errorf("%s: admitted", name)
		}
	}
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{{
		Caps: protocol.Capability_Resume, Base: protocol.ScopeBase_None}}})
	if _, ok := p.RequireRegrant(hexOf(g)); ok {
		t.Error("a descendant outside the resume scope: admitted")
	}
}

func TestRequireRekey(t *testing.T) {
	f, par, c, g, u := family()
	if _, ok := Resolve(f, OperatorIdentity()).RequireRekey(hexOf(u)); !ok {
		t.Error("operator refused")
	}
	p := Resolve(f, TaskIdentity(c, noKey))
	if _, ok := p.RequireRekey(hexOf(g)); !ok {
		t.Error("a descendant in scope: refused")
	}
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_Global})
	if _, ok := p.RequireRekey(hexOf(u)); ok {
		t.Error("a stranger reached only through a global scope: admitted (no exception for global)")
	}
	if _, ok := p.RequireRekey(hexOf(par)); ok {
		t.Error("an ancestor: admitted")
	}
	if _, ok := Resolve(f, Identity{}).RequireRekey(hexOf(g)); ok {
		t.Error("no identity: admitted")
	}
}

func TestRequireReparent(t *testing.T) {
	f, par, c, g, u := family()
	all := authority.Grant{Caps: protocol.Capability_All, Scope: authority.Scope{Base: protocol.ScopeBase_Subtree}}
	g2 := f.add(5, c, all) // g's sibling
	gg := f.add(6, g, all) // c's grandchild
	op := Resolve(f, OperatorIdentity())
	for name, tc := range map[string]struct{ target, parent protocol.TaskID }{
		"anywhere": {u, g}, "to the root": {g, protocol.TaskID{}}, "a stranger under a stranger": {g, u},
	} {
		pm, ok := op.RequireReparent(hexOf(tc.target), hexOrNone(tc.parent))
		if !ok || !pm.Covers(hexOf(tc.target), 0) {
			t.Errorf("operator, %s: refused or not covering the target", name)
		}
	}
	p := Resolve(f, TaskIdentity(c, noKey))
	// Both ends inside the caller's subtree: admitted, and the permit names
	// exactly the target.
	for name, tc := range map[string]struct{ target, parent protocol.TaskID }{
		"a grandchild up under itself":     {gg, c},
		"a child under its sibling":        {g, g2},
		"a child under its own grandchild": {g2, gg},
		"a grandchild under another child": {gg, g2},
	} {
		pm, ok := p.RequireReparent(hexOf(tc.target), hexOf(tc.parent))
		if !ok || !pm.Covers(hexOf(tc.target), 0) || pm.Covers(hexOf(u), 0) {
			t.Errorf("%s: refused, or the permit is not for exactly the target", name)
		}
	}
	// A target or a new parent outside the subtree is what the bit may never
	// reach, whatever the other end is.
	for name, tc := range map[string]struct{ target, parent protocol.TaskID }{
		"itself":                     {c, g},
		"its parent":                 {par, g},
		"a stranger":                 {u, c},
		"a descendant to its parent": {g, par},
		"a descendant to a stranger": {g, u},
		"a descendant to the root":   {g, protocol.TaskID{}},
	} {
		if _, ok := p.RequireReparent(hexOf(tc.target), hexOrNone(tc.parent)); ok {
			t.Errorf("%s: admitted", name)
		}
	}
	// The bit's scope bounds the target; the new parent is structural, so a
	// scope that excludes the caller itself still lets it adopt.
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{{
		Caps: protocol.Capability_Reparent, Base: protocol.ScopeBase_Subtree, ExcludeSelf: true}}})
	if _, ok := p.RequireReparent(hexOf(gg), hexOf(c)); !ok {
		t.Error("a descendants scope: adopting under the caller itself refused")
	}
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{{
		Caps: protocol.Capability_Reparent, Base: protocol.ScopeBase_None}}})
	if _, ok := p.RequireReparent(hexOf(gg), hexOf(c)); ok {
		t.Error("a descendant outside the reparent scope: admitted")
	}
	if _, ok := Resolve(f, Identity{}).RequireReparent(hexOf(gg), hexOf(c)); ok {
		t.Error("no identity: admitted")
	}
}

func TestRequireReparentSwap(t *testing.T) {
	f, par, c, g, u := family()
	all := authority.Grant{Caps: protocol.Capability_All, Scope: authority.Scope{Base: protocol.ScopeBase_Subtree}}
	gg := f.add(6, g, all)
	if _, ok := Resolve(f, OperatorIdentity()).RequireReparentSwap(hexOf(u)); !ok {
		t.Error("operator refused")
	}
	p := Resolve(f, TaskIdentity(c, noKey))
	// gg's parent g is a strict descendant of c: gg takes g's place under c.
	if pm, ok := p.RequireReparentSwap(hexOf(gg)); !ok || !pm.Covers(hexOf(gg), 0) {
		t.Error("a grandchild swapped with its parent: refused")
	}
	// g's parent is c itself: the swap would carry g above c, out of its subtree.
	if _, ok := p.RequireReparentSwap(hexOf(g)); ok {
		t.Error("a child swapped with the caller itself: admitted")
	}
	for name, id := range map[string]protocol.TaskID{"itself": c, "its parent": par, "a stranger": u} {
		if _, ok := p.RequireReparentSwap(hexOf(id)); ok {
			t.Errorf("%s: admitted", name)
		}
	}
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{{
		Caps: protocol.Capability_Reparent, Base: protocol.ScopeBase_None}}})
	if _, ok := p.RequireReparentSwap(hexOf(gg)); ok {
		t.Error("a descendant outside the reparent scope: admitted")
	}
}

// hexOrNone is the hex of a task id, "" for the zero id (the operator root).
func hexOrNone(id protocol.TaskID) string {
	if id.Id == ([16]byte{}) {
		return ""
	}
	return hexOf(id)
}

// callOn admits req through a one-route router and returns the Call its
// handler got (nil when the Router refused).
func callOn(f Facts, rt Route[*recConn], kind protocol.TaskControlKind, id Identity, req *protocol.TaskControlRequest) *Call[*recConn] {
	var got *Call[*recConn]
	rt.Handle = func(c *Call[*recConn]) { got = c }
	serve(f, testRoutes{kind: rt}, id, req)
	return got
}

func TestRequireObjectAppliesTheCondition(t *testing.T) {
	f, _, c, _, _ := family()
	withCaps(f, c, protocol.Capability_ForwardLocal)
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{{
		Caps: protocol.Capability_ForwardLocal, Base: protocol.ScopeBase_Subtree, Cond: portRange(t, 8000, 8010)}}})
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_OpenPortForward}}
	req.SetOpenPortForward(protocol.OpenPortForwardRequest{TaskId: c})
	call := callOn(f, forwardRoute(&handled{}, ConditionedTarget), protocol.TaskControlKind_OpenPortForward, TaskIdentity(c, noKey), req)
	if call == nil {
		t.Fatal("the router refused a conditioned bit in reach")
	}
	if _, v := call.RequireObject(call.TargetPermit(), protocol.TaskControlKind_OpenPortForward, protocol.Capability_ForwardLocal, ForwardObject("127.0.0.1", 9000)); v.Kind != OutsideCondition {
		t.Errorf("port outside: %+v", v)
	}
	if _, v := call.RequireUnconditioned(call.TargetPermit(), protocol.TaskControlKind_OpenPortForward, protocol.Capability_ForwardLocal); v.Kind != OutsideCondition {
		t.Errorf("no object through a conditioned bit: %+v", v)
	}
	pm, v := call.RequireObject(call.TargetPermit(), protocol.TaskControlKind_OpenPortForward, protocol.Capability_ForwardLocal, ForwardObject("127.0.0.1", 8005))
	fwd := uint64(protocol.TaskControlKind_OpenPortForward)
	if v.Kind != Allowed || !pm.Covers(hexOf(c), fwd) || pm.Covers("other", fwd) ||
		pm.Covers(hexOf(c), uint64(protocol.TaskControlKind_OpenExecRun)) {
		t.Errorf("port inside: %+v; the permit must cover the task for its kind alone", v)
	}
	if !call.TargetPermit().Covers(hexOf(c), uint64(protocol.TaskControlKind_OpenPortForward)) ||
		call.TargetPermit().Covers("other", uint64(protocol.TaskControlKind_OpenPortForward)) ||
		call.TargetPermit().Covers(hexOf(c), uint64(protocol.TaskControlKind_SessionMode)) {
		t.Error("TargetPermit does not cover exactly the admitted task for the admitting kind")
	}
	// Another kind's admission admits nothing to an object check.
	if _, v := call.RequireObject(call.TargetPermit(), protocol.TaskControlKind_RegisterPortForward, protocol.Capability_ForwardLocal, ForwardObject("127.0.0.1", 8005)); v.Kind == Allowed {
		t.Error("an OpenPortForward admission admitted a RegisterPortForward object")
	}
	// I-1 of the review after Task 6: the bit is the admitted kind's, not the
	// caller's choice, and a target must come from an admission.
	if _, v := Resolve(f, TaskIdentity(c, noKey)).RequireUnconditioned(TestPermit[Admitted]("", 0), protocol.TaskControlKind_OpenExecRun, protocol.Capability_ExecRun); v.Kind == Allowed {
		t.Error("RequireUnconditioned admitted a target no admission named")
	}
	// The bit is checked here too: one the caller does not hold is refused by
	// name on a target the admission did name (exec-place spec P1).
	if _, v := call.RequireUnconditioned(call.TargetPermit(), protocol.TaskControlKind_OpenPortForward, protocol.Capability_ExecHost); v.Kind != Denied {
		t.Errorf("a bit the caller does not hold: %+v", v)
	}
}

func TestRequireClause(t *testing.T) {
	f, _, c, g, u := family()
	on := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RecordSwitch}}
	var rs protocol.RecordSwitchRequest
	rs.SetOn(true)
	on.SetRecordSwitch(rs)
	rt := Route[*recConn]{Target: Lookup(), Deferred: []authority.ClauseID{authority.ClauseRecordSwitch}}
	withCaps(f, c, protocol.Capability_Cancel)
	call := callOn(f, rt, protocol.TaskControlKind_RecordSwitch, TaskIdentity(c, noKey), on)
	if call == nil {
		t.Fatal("the router checked a deferred clause")
	}
	_, v := RequireClause[RecordSwitchClause](call, hexOf(g))
	wantVerdict(t, "bit missing", v, Denied, protocol.Capability_RecordPersist)

	withCaps(f, c, protocol.Capability_RecordPersist)
	_, v = RequireClause[RecordSwitchClause](call, hexOf(u))
	wantVerdict(t, "out of scope", v, NotFound, 0)
	pm, v := RequireClause[RecordSwitchClause](call, hexOf(g))
	wantVerdict(t, "in scope", v, Allowed, 0)
	if !pm.Covers(hexOf(g), 0) || pm.Covers(hexOf(u), 0) {
		t.Error("the permit does not cover exactly g")
	}
	if pm, v := RequireClause[RecordSwitchClause](call, ""); v.Kind != Allowed || pm.Covers(hexOf(g), 0) || pm.Covers("any", 0) {
		t.Errorf("no target: %+v; the permit must cover no target", v)
	}
	// A clause the request does not need is a caller bug: refused.
	if _, v := RequireClause[RecordKeepClause](call, ""); v.Kind != NotFound {
		t.Errorf("a clause the request does not carry: %+v", v)
	}
}

// A re-key reaches its credential through credential_issue's OWN scope (the
// central bit of CredentialRekey): narrowing that bit alone refuses it, as
// scope_percap_completeness_test used to pin from the server source.
func TestRequireRekeyResolvesThroughCredentialIssuesScope(t *testing.T) {
	f, _, c, g, _ := family()
	p := Resolve(f, TaskIdentity(c, noKey))
	if _, ok := p.RequireRekey(hexOf(g)); !ok {
		t.Fatal("a descendant in subtree scope: refused")
	}
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{{
		Caps: protocol.Capability_CredentialIssue, Base: protocol.ScopeBase_None}}})
	if _, ok := p.RequireRekey(hexOf(g)); ok {
		t.Fatal("credential_issue narrowed to none still reaches a descendant")
	}
}

// B-d: a fresh open's seat is checked for a new child, then bound to the task
// created; it binds only a task in the seat bit's scope, and only from a
// new-child seat.
func TestControlSeatBindsOnlyTheNewChild(t *testing.T) {
	f, _, c, g, u := family() // c's scope is its subtree; g is c's child
	p := Resolve(f, TaskIdentity(c, noKey))
	held := p.Held()
	seat, ok := p.RequireControlSeat(held, "")
	if !ok || seat.Covers(hexOf(g), 0) {
		t.Fatalf("a new-child seat: ok=%t, and it must name no task before the bind", ok)
	}
	bound, ok := p.BindNewChild(seat, hexOf(g))
	if !ok || !bound.Covers(hexOf(g), 0) || bound.Covers(hexOf(u), 0) {
		t.Fatal("binding the seat to a task in scope: refused, or it covers another task")
	}
	if _, ok := p.BindNewChild(seat, hexOf(u)); ok {
		t.Fatal("bound a new-child seat to a task outside the seat bit's scope")
	}
	resumeSeat, _ := p.RequireControlSeat(held, hexOf(g))
	if _, ok := p.BindNewChild(resumeSeat, hexOf(g)); ok {
		t.Fatal("re-bound a resume's seat")
	}
	if _, ok := p.RequireControlSeat(held.Narrow(protocol.Capability_Cancel), ""); ok {
		t.Fatal("a seat without the control bit in held")
	}
}
