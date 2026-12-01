package gate

import (
	"reflect"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

func TestReadZeroValuesReadNothing(t *testing.T) {
	_, _, c, _, _ := family()
	var v VisibleSet
	if v.All() || v.Has(hexOf(c)) || v.Has("") {
		t.Error("the zero VisibleSet contains a task")
	}
	if (ParentRead{}).Task() != "" {
		t.Error("the zero ParentRead names a task")
	}
	if id, ok := ReadTarget(Permit[Admitted]{}); ok || id != "" {
		t.Errorf("the zero permit reads %q", id)
	}
	// A test permit for every target names no task to read.
	if id, ok := ReadTarget(TestPermit[Admitted]("", 0)); ok || id != "" {
		t.Errorf("an every-target test permit reads %q", id)
	}
	if id, ok := ReadTarget(TestPermit[Rekey](hexOf(c), 0)); !ok || id != hexOf(c) {
		t.Errorf("a test permit for c reads %q %v", id, ok)
	}
}

func TestVisibilityMatchesVisibleSet(t *testing.T) {
	f, par, c, g, u := family()
	p := Resolve(f, TaskIdentity(c, noKey))
	v := p.Visibility()
	if v.All() {
		t.Fatal("a subtree scope reads as every task")
	}
	for _, id := range []protocol.TaskID{par, c, g, u} {
		if v.Has(hexOf(id)) != p.Visible(hexOf(id)) {
			t.Errorf("Visibility().Has(%s) = %v, Visible = %v", hexOf(id), v.Has(hexOf(id)), p.Visible(hexOf(id)))
		}
	}
	if v.Has(hexOf(u)) || v.Has(hexOf(par)) {
		t.Error("an unrelated task or the creator is in a subtree set")
	}
	if !Resolve(f, OperatorIdentity()).Visibility().All() {
		t.Error("the operator's set is not every task")
	}
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_None, VisBase: protocol.ScopeBase_Global, VisBasePresent: true})
	if !p.Visibility().All() {
		t.Error("a global visibility rank is not every task")
	}
}

// A pruned task, or a credential whose connection proved a replaced key,
// holds nothing: it sees nothing and has no parent hop.
func TestReadsOfAPrincipalThatHoldsNothing(t *testing.T) {
	f, _, c, _, _ := family()
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_None})
	rekeyed := Resolve(f, TaskIdentity(c, [32]byte{9}))
	dead := f.tasks[hexOf(c)]
	dead.dead = true
	f.tasks[hexOf(c)] = dead
	pruned := Resolve(f, TaskIdentity(c, noKey))
	for name, p := range map[string]Principal{"re-keyed": rekeyed, "pruned": pruned, "no identity": Resolve(f, Identity{})} {
		if v := p.Visibility(); v.All() || v.Has(hexOf(c)) {
			t.Errorf("%s: sees itself or everything", name)
		}
		if r, ok := p.RedactedParent(); ok || r.Task() != "" {
			t.Errorf("%s: parent hop %q", name, r.Task())
		}
	}
}

func TestRedactedParentIsTheOneHopOutsideTheSet(t *testing.T) {
	f, par, c, g, _ := family()
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_None})
	p := Resolve(f, TaskIdentity(c, noKey))
	r, ok := p.RedactedParent()
	if !ok || r.Task() != hexOf(par) {
		t.Fatalf("scope=none: parent hop %q %v, want %s", r.Task(), ok, hexOf(par))
	}
	if p.Visibility().Has(hexOf(par)) {
		t.Error("the parent hop joined the visible set")
	}
	// A creator the scope names is visible, so it is a full row, not a hop.
	f.setScope(c, authority.Scope{Base: protocol.ScopeBase_None, IDs: []string{hexOf(par)}})
	if r, ok := p.RedactedParent(); ok {
		t.Errorf("visible creator: parent hop %q", r.Task())
	}
	if !p.Visibility().Has(hexOf(par)) {
		t.Error("a creator the scope names is not visible")
	}
	// Exactly one hop: g's hop is c, never c's creator.
	if r, _ := Resolve(f, TaskIdentity(g, noKey)).RedactedParent(); r.Task() != hexOf(c) {
		t.Errorf("g's parent hop is %q, want c", r.Task())
	}
	if _, ok := Resolve(f, OperatorIdentity()).RedactedParent(); ok {
		t.Error("the operator has a parent hop")
	}
}

// A ParentRead is not a Permit and carries nothing but the id: no effect,
// which takes a Permit, can be handed one, and it has no method that could
// mint one. Which server functions take it is the server guard's to check.
func TestParentReadIsNoPermit(t *testing.T) {
	rt := reflect.TypeOf(ParentRead{})
	if rt.NumField() != 1 || rt.NumMethod() != 1 || rt.Method(0).Name != "Task" {
		t.Errorf("ParentRead carries more than one id: %d fields, %d methods", rt.NumField(), rt.NumMethod())
	}
	var r any = ParentRead{task: "x"}
	if _, ok := r.(interface{ Covers(string, uint64) bool }); ok {
		t.Error("ParentRead satisfies a permit's Covers")
	}
}
