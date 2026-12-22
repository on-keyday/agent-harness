package gate

import (
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

var noKey [32]byte

func TestOperatorHoldsEverythingAndGrantsUnbounded(t *testing.T) {
	f, _, _, _, u := family()
	p := Resolve(f, OperatorIdentity())
	if !p.IsOperator() || !p.Holds() || p.Actor() != (protocol.TaskID{}) {
		t.Fatalf("operator: IsOperator=%v Holds=%v Actor=%v", p.IsOperator(), p.Holds(), p.Actor())
	}
	if p.Held().Caps() != protocol.Capability_All {
		t.Errorf("operator holds %v, want all", p.Held().Caps())
	}
	if all, _ := p.ActionSet(protocol.Capability_Cancel); !all {
		t.Error("operator's action set is not everything")
	}
	if !p.Visible(hexOf(u)) || !p.Authorize(protocol.Capability_Cancel, hexOf(u)) {
		t.Error("operator cannot see or act on a stranger")
	}
	if p.Granter(p.Held()) != nil {
		t.Error("operator's granter is bounded")
	}
}

// The zero Identity is no identity: it is not the operator and holds nothing
// (spec D3) — the encoding I6 and I7 leaked through.
func TestNoIdentityHoldsNothing(t *testing.T) {
	f, _, c, _, _ := family()
	for name, id := range map[string]Identity{
		"zero":         {},
		"zero task id": TaskIdentity(protocol.TaskID{}, noKey),
	} {
		if id != (Identity{}) {
			t.Fatalf("%s: %+v is not the zero identity", name, id)
		}
		p := Resolve(f, id)
		if p.IsOperator() || p.Holds() || p.Held().Caps() != protocol.Capability_None {
			t.Errorf("%s: IsOperator=%v Holds=%v Held=%v", name, p.IsOperator(), p.Holds(), p.Held().Caps())
		}
		if all, allowed := p.ActionSet(protocol.Capability_Cancel); all || len(allowed) != 0 {
			t.Errorf("%s: action set all=%v %v", name, all, allowed)
		}
		if p.Visible(hexOf(c)) {
			t.Errorf("%s: sees a task", name)
		}
		if all, allowed, parent := p.ListVisible(); all || len(allowed) != 0 || parent != "" {
			t.Errorf("%s: ListVisible = %v %v %q", name, all, allowed, parent)
		}
		if g := p.Granter(p.Held()); g == nil {
			t.Errorf("%s: an unbounded (operator) granter", name)
		}
	}
}

// A task whose record holds nothing (pruned, or a credential that is not live
// or whose key was replaced) holds nothing, itself included — not the default
// scope a missing record once fell back to (I7). It keeps its id for
// attribution.
func TestTaskThatHoldsNothingReachesNothing(t *testing.T) {
	f, _, c, _, _ := family()
	k := [32]byte{9}
	t1 := f.tasks[hexOf(c)]
	t1.key = k
	f.tasks[hexOf(c)] = t1
	for name, id := range map[string]Identity{
		"wrong key": TaskIdentity(c, [32]byte{8}),
		"no key":    TaskIdentity(c, noKey),
	} {
		p := Resolve(f, id)
		if p.Holds() || p.IsOperator() || p.Actor() != c || p.Held().Caps() != protocol.Capability_None {
			t.Errorf("%s: Holds=%v IsOperator=%v Actor=%v Held=%v", name, p.Holds(), p.IsOperator(), p.Actor(), p.Held().Caps())
		}
		if p.Visible(hexOf(c)) {
			t.Errorf("%s: sees itself", name)
		}
	}
	if p := Resolve(f, TaskIdentity(c, k)); !p.Holds() || !p.Visible(hexOf(c)) {
		t.Error("the proved key does not hold")
	}
}

func TestActionSetHonoursBaseAndIDs(t *testing.T) {
	f, par, c, g, u := family()
	p := Resolve(f, TaskIdentity(c, noKey))
	set := func() (bool, map[string]bool) { return p.ActionSet(protocol.Capability_Cancel) }

	if all, a := set(); all || !a[hexOf(c)] || !a[hexOf(g)] || a[hexOf(par)] || a[hexOf(u)] {
		t.Errorf("subtree: %v %v, want {c,g}", all, a)
	}
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_None, IDs: []string{hexOf(u)}})
	if all, a := set(); all || !a[hexOf(c)] || !a[hexOf(u)] || a[hexOf(g)] {
		t.Errorf("none+ids: %v %v, want {c,u}", all, a)
	}
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_Global})
	if all, a := set(); !all || a != nil {
		t.Errorf("global: %v %v, want true/nil", all, a)
	}
}

// The visibility rank widens what may be seen, never what may be done.
func TestVisibilityRankDoesNotWidenAction(t *testing.T) {
	f, _, c, _, u := family()
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_Subtree, VisBasePresent: true, VisBase: protocol.ScopeBase_Global})
	p := Resolve(f, TaskIdentity(c, noKey))
	if all, _ := p.VisibleSet(); !all {
		t.Error("vis_base=global did not widen visibility")
	}
	if p.Authorize(protocol.Capability_Cancel, hexOf(u)) || p.InScope(protocol.Capability_Cancel, hexOf(u)) {
		t.Error("the visibility rank leaked into an action")
	}
	if !p.InScope(protocol.Capability_None, hexOf(u)) {
		t.Error("InScope with no bit is the visibility set")
	}
}

func TestSelfIsVisibleUnderExcludeSelf(t *testing.T) {
	f, _, c, _, _ := family()
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_Subtree, ExcludeSelf: true})
	p := Resolve(f, TaskIdentity(c, noKey))
	if p.InScope(protocol.Capability_Cancel, hexOf(c)) {
		t.Error("exclude_self left self in the action set")
	}
	if !p.Visible(hexOf(c)) {
		t.Error("exclude_self hid self from sight")
	}
}

func TestAuthorizeNeedsBitAndScope(t *testing.T) {
	f, _, c, _, _ := family()
	tk := f.tasks[hexOf(c)]
	tk.rec.Grant.Caps = protocol.Capability_FileRead
	f.tasks[hexOf(c)] = tk
	p := Resolve(f, TaskIdentity(c, noKey))
	if p.Authorize(protocol.Capability_Cancel, hexOf(c)) {
		t.Error("authorized without the bit")
	}
	if !p.Authorize(protocol.Capability_FileRead, hexOf(c)) {
		t.Error("refused the held bit on self")
	}
	if !p.Has(protocol.Capability_FileRead) || p.Has(protocol.Capability_FileRead|protocol.Capability_Cancel) ||
		!p.HasAny(protocol.Capability_FileRead|protocol.Capability_Cancel) {
		t.Error("Has / HasAny")
	}
}

// A conditioned bit reaches nothing through the condition-blind sets; only an
// object-aware check passes it (grant conditions C7).
func TestConditionedBitPassesOnlyObjectAwareChecks(t *testing.T) {
	f, _, c, _, _ := family()
	cond, err := authority.NewCondition(protocol.ConditionKind_PortRange, nil, []authority.PortSpan{{Lo: 8000, Hi: 8010}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{{
		Caps: protocol.Capability_ForwardLocal, Base: protocol.ScopeBase_Subtree, Cond: cond}}})
	p := Resolve(f, TaskIdentity(c, noKey))
	fl, self := protocol.Capability_ForwardLocal, hexOf(c)
	if all, a := p.ActionSet(fl); all || len(a) != 0 || p.InScope(fl, self) {
		t.Error("a conditioned bit reached a target through the condition-blind set")
	}
	if !p.InScopeIgnoringCondition(fl, self) {
		t.Error("InScopeIgnoringCondition refused self")
	}
	in := authority.HostPortObject("", 8005)
	out := authority.HostPortObject("", 9000)
	if !p.AuthorizeObject(fl, self, in) || p.AuthorizeObject(fl, self, out) {
		t.Error("AuthorizeObject does not apply the condition")
	}
	if _, _, got := p.ConditionedActionSet(fl, f.Children()); got != cond {
		t.Error("ConditionedActionSet lost the condition")
	}
}

// One hop up, only for the direct creator, never into the action set.
func TestListVisibleParentHop(t *testing.T) {
	f, par, c, g, _ := family()
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_None})
	p := Resolve(f, TaskIdentity(c, noKey))
	all, allowed, parent := p.ListVisible()
	if all || parent != hexOf(par) || allowed[hexOf(par)] {
		t.Errorf("scope=none: all=%v parent=%q allowed=%v", all, parent, allowed)
	}
	if p.Authorize(protocol.Capability_Cancel, hexOf(par)) {
		t.Error("the parent hop made the parent actionable")
	}
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_None, IDs: []string{hexOf(par)}})
	if _, allowed, parent := p.ListVisible(); parent != "" || !allowed[hexOf(par)] {
		t.Errorf("named parent: parent=%q, want it in allowed instead", parent)
	}
	if _, _, parent := Resolve(f, TaskIdentity(par, noKey)).ListVisible(); parent != "" {
		t.Errorf("a root task has a parent hop %q", parent)
	}
	if _, _, parent := Resolve(f, TaskIdentity(g, noKey)).ListVisible(); parent != hexOf(c) {
		t.Errorf("g's creator is outside g's subtree, so it is the hop: got %q", parent)
	}
}

func TestResumeTargetAllowedThroughAHeldBitsOwnScope(t *testing.T) {
	f, _, c, _, u := family()
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{
		{Caps: protocol.Capability_ResumeExact, Base: protocol.ScopeBase_None, IDs: []string{hexOf(u)}},
	}})
	tk := f.tasks[hexOf(c)]
	tk.rec.Grant.Caps = protocol.Capability_Resume
	f.tasks[hexOf(c)] = tk
	p := Resolve(f, TaskIdentity(c, noKey))
	if p.ResumeTargetAllowed(true, hexOf(u)) {
		t.Error("an unheld bit's scope (resume_exact) admitted the target")
	}
	tk.rec.Grant.Caps = protocol.Capability_ResumeExact
	f.tasks[hexOf(c)] = tk
	if !p.ResumeTargetAllowed(true, hexOf(u)) {
		t.Error("the held resume_exact's own scope did not admit its named id")
	}
}

func TestControlSeatAndResize(t *testing.T) {
	f, _, c, g, _ := family()
	p := Resolve(f, TaskIdentity(c, noKey))
	if !p.ControlSeatAllowed("") || !p.ControlSeatAllowed(hexOf(g)) {
		t.Error("subtree scope: seat refused")
	}
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_None})
	if p.ControlSeatAllowed("") {
		t.Error("scope=none covers no new child, yet a fresh open got the seat")
	}
	if !Resolve(f, OperatorIdentity()).ControlSeatAllowed("") {
		t.Error("operator refused the seat")
	}
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{
		{Caps: authority.ResizeCap, Base: protocol.ScopeBase_None}}})
	if p.ResizeAllowed(hexOf(g)) || !p.ResizeAllowed(hexOf(c)) {
		t.Error("resize does not follow its own bit's scope")
	}
}

// Narrow only takes bits away: a caller can act with less than it holds,
// never more.
func TestHeldNarrowOnlyNarrows(t *testing.T) {
	f, _, c, _, _ := family()
	withCaps(f, c, protocol.Capability_Cancel|protocol.Capability_FileRead)
	held := Resolve(f, TaskIdentity(c, noKey)).Held()
	if got := held.Narrow(protocol.Capability_Cancel).Caps(); got != protocol.Capability_Cancel {
		t.Errorf("narrowed to cancel: %v", got)
	}
	if got := held.Narrow(protocol.Capability_All).Caps(); got != protocol.Capability_Cancel|protocol.Capability_FileRead {
		t.Errorf("narrowing to all widened to %v", got)
	}
}

// forward ls describes a forward through the bit of its direction, with the
// registration's host and port inside that bit's condition: the destination
// of a -L, the bind address of a -R ("" compared as 127.0.0.1).
func TestForwardListedAppliesTheHostAndPortCondition(t *testing.T) {
	cond, err := authority.NewHostPortCondition([]authority.HostPorts{
		{Host: "db.internal", Spans: []authority.PortSpan{{Lo: 5432, Hi: 5432}}},
		{Host: "127.0.0.1", Spans: []authority.PortSpan{{Lo: 9000, Hi: 9000}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Only the two direction bits: forward_tap lists a forward by itself.
	both := protocol.Capability_ForwardLocal | protocol.Capability_ForwardRemote
	scope := authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{{
		Caps: both, Base: protocol.ScopeBase_Subtree, Cond: cond}}}
	f := newFakeFacts()
	c := f.add(2, protocol.TaskID{}, authority.Grant{Caps: both, Scope: scope})
	tapper := f.add(3, protocol.TaskID{}, authority.Grant{Caps: both | protocol.Capability_ForwardTap, Scope: scope})
	p := Resolve(f, TaskIdentity(c, noKey))
	self := hexOf(c)
	if tp := Resolve(f, TaskIdentity(tapper, noKey)); !tp.ForwardListed(ForwardFacts{TaskHex: hexOf(tapper),
		Direction: protocol.PortForwardDirection_Local, TargetHost: "other.internal", TargetPort: 5432}) {
		t.Error("forward_tap over the task does not list a forward outside the direction bit's condition")
	}
	local, remote := protocol.PortForwardDirection_Local, protocol.PortForwardDirection_Remote
	for _, tc := range []struct {
		name string
		f    ForwardFacts
		want bool
	}{
		{"-L to the host and port", ForwardFacts{TaskHex: self, Direction: local, TargetHost: "db.internal", TargetPort: 5432}, true},
		{"-L to another host on the port", ForwardFacts{TaskHex: self, Direction: local, TargetHost: "other.internal", TargetPort: 5432}, false},
		{"-L to the host on the other pair's port", ForwardFacts{TaskHex: self, Direction: local, TargetHost: "db.internal", TargetPort: 9000}, false},
		{"-R on the default bind", ForwardFacts{TaskHex: self, Direction: remote, TargetHost: "db.internal", TargetPort: 5432, BindPort: 9000}, true},
		{"-R on every interface", ForwardFacts{TaskHex: self, Direction: remote, TargetHost: "db.internal", TargetPort: 5432, BindAddr: "0.0.0.0", BindPort: 9000}, false},
		// The -R's own target is not what its condition bounds.
		{"-R on the bind, target elsewhere", ForwardFacts{TaskHex: self, Direction: remote, TargetHost: "other.internal", TargetPort: 1, BindAddr: "127.0.0.1", BindPort: 9000}, true},
	} {
		if got := p.ForwardListed(tc.f); got != tc.want {
			t.Errorf("%s: listed = %v, want %v", tc.name, got, tc.want)
		}
	}
}
