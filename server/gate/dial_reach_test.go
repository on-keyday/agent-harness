package gate

import (
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// runner_admin's reach over dial records carries its condition instead of
// failing closed on it (runner_admin by scope spec, R1, R3, R9).

func TestDialReachOperatorUnrestricted(t *testing.T) {
	f, _, _, _, _ := family()
	d := Resolve(f, OperatorIdentity()).DialReach()
	if !d.Unrestricted() || !d.Covers(nil) || d.Conditioned() {
		t.Error("the operator's dial reach is not unrestricted")
	}
}

func TestDialReachSubtreeCoversOwnBindingsOnly(t *testing.T) {
	f, _, c, g, u := family()
	d := Resolve(f, TaskIdentity(c, noKey)).DialReach()
	switch {
	case !d.Covers([]protocol.TaskID{g}):
		t.Error("a binding inside the subtree is not covered")
	case d.Covers(nil):
		t.Error("an unbound key is covered by a subtree reach")
	case d.Covers([]protocol.TaskID{u}):
		t.Error("a binding outside the subtree is covered")
	case d.Unrestricted():
		t.Error("a subtree reach is unrestricted")
	case !d.Admits(authority.Object{Kind: protocol.ConditionKind_HostPortSet, Host: "any.example", Port: 1}):
		t.Error("an unconditioned reach does not admit every object")
	}
}

func TestDialReachConditionedGlobal(t *testing.T) {
	f, _, c, _, _ := family()
	cond, err := authority.NewCondition(protocol.ConditionKind_HostSet, nil, []authority.PortSpan{{Lo: 8540, Hi: 8541}}, []string{".example.com"})
	if err != nil {
		t.Fatal(err)
	}
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_Global, Overrides: []authority.ScopeOverride{{
		Caps: protocol.Capability_RunnerAdmin, Base: protocol.ScopeBase_Global, Cond: cond}}})
	d := Resolve(f, TaskIdentity(c, noKey)).DialReach()
	in := authority.Object{Kind: protocol.ConditionKind_HostPortSet, Host: "vm1.example.com", Port: 8540}
	out := authority.Object{Kind: protocol.ConditionKind_HostPortSet, Host: "vm1.other.com", Port: 8540}
	switch {
	case !d.Covers(nil):
		t.Error("a global conditioned reach does not cover an unbound key")
	case !d.Conditioned() || d.Unrestricted():
		t.Error("a conditioned reach reads as unconditioned")
	case !d.Admits(in) || d.Admits(out):
		t.Error("Admits does not apply the condition")
	}
}

func TestDialReachNonHolderCoversNothing(t *testing.T) {
	f, _, c, _, _ := family()
	ct := f.tasks[hexOf(c)]
	ct.rec.Grant.Caps = protocol.Capability_None
	f.tasks[hexOf(c)] = ct
	d := Resolve(f, TaskIdentity(c, noKey)).DialReach()
	if d.Covers(nil) || d.Covers([]protocol.TaskID{c}) || d.Unrestricted() {
		t.Error("a principal without runner_admin has a dial reach")
	}
}
