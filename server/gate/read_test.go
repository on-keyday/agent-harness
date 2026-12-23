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

// notify_view's own scope picks the notifications: not the caller's
// visibility, not another bit's scope.
func TestNotifyViewShowsItsScope(t *testing.T) {
	f, par, c, g, u := family()
	view := func() NotifyView { return Resolve(f, TaskIdentity(c, noKey)).NotifyView() }
	set := func(caps protocol.Capability, s authority.Scope) {
		e := f.tasks[hexOf(c)]
		e.rec.Grant.Caps = caps
		f.tasks[hexOf(c)] = e
		f.setScope(c, s)
	}
	expect := func(name string, v NotifyView, held bool, shown ...string) {
		t.Helper()
		if v.Held() != held {
			t.Errorf("%s: Held = %v, want %v", name, v.Held(), held)
		}
		want := map[string]bool{}
		for _, id := range shown {
			want[id] = true
		}
		for _, id := range []string{"", hexOf(par), hexOf(c), hexOf(g), hexOf(u)} {
			if v.Shows(id) != want[id] {
				t.Errorf("%s: Shows(%q) = %v, want %v", name, id, v.Shows(id), want[id])
			}
		}
	}
	nv := protocol.Capability_NotifyView
	subtree := authority.Scope{Base: protocol.ScopeBase_Subtree}
	global := authority.Scope{Base: protocol.ScopeBase_Global}
	every := []string{"", hexOf(par), hexOf(c), hexOf(g), hexOf(u)}

	expect("zero", NotifyView{}, false)
	set(nv, subtree)
	expect("subtree", view(), true, hexOf(c), hexOf(g))
	set(nv, global)
	expect("global", view(), true, every...)
	set(protocol.Capability_All&^nv, global)
	expect("every other bit, global", view(), false)
	set(nv, authority.Scope{Base: protocol.ScopeBase_None})
	expect("none", view(), true, hexOf(c))
	set(nv, authority.Scope{Base: protocol.ScopeBase_Subtree, VisBase: protocol.ScopeBase_Global, VisBasePresent: true})
	expect("subtree seeing everything", view(), true, hexOf(c), hexOf(g))
	set(nv, authority.Scope{Base: protocol.ScopeBase_Global, Overrides: []authority.ScopeOverride{{Caps: nv, Base: protocol.ScopeBase_None, IDs: []string{hexOf(u)}}}})
	expect("global, narrowed for notify_view", view(), true, hexOf(c), hexOf(u))
	expect("operator", Resolve(f, OperatorIdentity()).NotifyView(), true, every...)
	expect("no identity", Resolve(f, Identity{}).NotifyView(), false)
}

// regrantedFacts answers the first reading of a record with before and every
// later one with after: a re-grant landing between two readings.
type regrantedFacts struct {
	*fakeFacts
	before, after Record
	reads         int
}

func (f *regrantedFacts) LiveRecord(protocol.TaskID, [32]byte) (Record, bool) {
	f.reads++
	if f.reads == 1 {
		return f.before, true
	}
	return f.after, true
}

// The bit and its scope come from one record: notify_view over a subtree,
// swapped for another bit over everything, never reads everything.
func TestNotifyViewReadsTheGrantOnce(t *testing.T) {
	f, _, c, _, u := family()
	r := &regrantedFacts{fakeFacts: f,
		before: Record{Grant: authority.Grant{Caps: protocol.Capability_NotifyView, Scope: authority.Scope{Base: protocol.ScopeBase_Subtree}}},
		after:  Record{Grant: authority.Grant{Caps: protocol.Capability_BoardSend, Scope: authority.Scope{Base: protocol.ScopeBase_Global}}}}
	if v := Resolve(r, TaskIdentity(c, noKey)).NotifyView(); !v.Shows(hexOf(c)) || v.Shows(hexOf(u)) || v.Shows("") {
		t.Errorf("own %v, stranger %v, no task %v; want only its own", v.Shows(hexOf(c)), v.Shows(hexOf(u)), v.Shows(""))
	}
}
