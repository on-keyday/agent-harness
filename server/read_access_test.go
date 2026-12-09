package server

import (
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

func TestTaskForReadsOnlyThePermitsTask(t *testing.T) {
	h := newTestHandler(t)
	a := findingTask(t, h, protocol.TaskID{}, authority.Grant{})
	b := findingTask(t, h, protocol.TaskID{}, authority.Grant{})
	if got, ok := taskFor(h, gate.TestPermit[gate.Admitted](a, 0)); !ok || got.ID != a {
		t.Errorf("permit for a read %q %v", got.ID, ok)
	}
	if _, ok := taskFor(h, gate.Permit[gate.Admitted]{}); ok {
		t.Error("the zero permit read a task")
	}
	if _, ok := taskFor(h, gate.TestPermit[gate.Admitted]("", 0)); ok {
		t.Error("an every-target permit read a task")
	}
	// A task entry read for one permit is not a runner lookup for another.
	tb, _ := h.Tasks.Get(b)
	if _, ok := runnerOf(h, gate.TestPermit[gate.Admitted](a, 0), tb); ok {
		t.Error("runnerOf answered for a task the permit does not name")
	}
}

func TestVisibleTasksAndRunnersFollowTheSet(t *testing.T) {
	h := newTestHandler(t)
	h.Registry.Add(&RunnerEntry{ID: tcid("R"), Identity: testRunnerID("R"), Hostname: "r", AllowedRoots: []string{"/r"},
		MaxTasks: 4, ActiveTasks: map[string]struct{}{}, Conn: &fakeConn{id: buildTestCID("ws:127.0.0.1:9802-1")}})
	parent := findingTask(t, h, protocol.TaskID{}, authority.Grant{})
	child := findingTask(t, h, hexToTaskID(t, parent), authority.Grant{Scope: authority.Scope{Base: protocol.ScopeBase_None}})
	other := findingTask(t, h, protocol.TaskID{}, authority.Grant{})
	p := pOf(h, bindPrincipal(t, h, child))

	ids := func(ts []TaskEntry) map[string]bool {
		m := map[string]bool{}
		for _, t := range ts {
			m[t.ID] = true
		}
		return m
	}
	if got := ids(h.visibleTasks(p.Visibility())); len(got) != 1 || !got[child] {
		t.Errorf("confined set lists %v, want only the child", got)
	}
	if got := h.visibleTasks(gate.VisibleSet{}); len(got) != 0 {
		t.Errorf("the zero set lists %d tasks", len(got))
	}
	if got := ids(h.visibleTasks(pOf(h, operatorConn(h, "9801").ConnectionID()).Visibility())); !got[parent] || !got[child] || !got[other] {
		t.Errorf("the operator's set lists %v", got)
	}
	if got := h.runnersFor(p.RunnerView()); len(got) != 0 {
		t.Errorf("a caller without runner_view is given %d runners", len(got))
	}
	if got := h.runnersFor(gate.RunnerView{}); len(got) != 0 {
		t.Errorf("the zero runner view is given %d runners", len(got))
	}
	if got := h.runnersFor(pOf(h, operatorConn(h, "9801").ConnectionID()).RunnerView()); len(got) != 1 {
		t.Errorf("the operator is given %d runners, want 1", len(got))
	}

	hop, ok := p.RedactedParent()
	if !ok {
		t.Fatal("fixture: the child has no parent hop")
	}
	if got, ok := h.parentEntry(hop); !ok || got.ID != parent {
		t.Errorf("parentEntry = %q %v, want the parent", got.ID, ok)
	}
	if _, ok := h.parentEntry(gate.ParentRead{}); ok {
		t.Error("the zero ParentRead read a task")
	}
}

// The per-row reads of a listing answer only for a row the listing may show:
// a task in the set, or the parent hop.
func TestListingRowReadsAnswerOnlyForShownRows(t *testing.T) {
	h := newTestHandler(t)
	parent := findingTask(t, h, protocol.TaskID{}, authority.Grant{})
	child := findingTask(t, h, hexToTaskID(t, parent), authority.Grant{Scope: authority.Scope{Base: protocol.ScopeBase_None}})
	other := findingTask(t, h, protocol.TaskID{}, authority.Grant{})
	findingTask(t, h, hexToTaskID(t, other), authority.Grant{})  // other has a descendant
	findingTask(t, h, hexToTaskID(t, parent), authority.Grant{}) // so has parent, besides child
	p := pOf(h, bindPrincipal(t, h, child))
	v := p.Visibility()
	hop, _ := p.RedactedParent()

	if got, ok := h.visibleTask(v, child); !ok || got.ID != child {
		t.Errorf("visibleTask(child) = %q %v", got.ID, ok)
	}
	for _, id := range []string{parent, other} {
		if _, ok := h.visibleTask(v, id); ok {
			t.Errorf("visibleTask read %s, outside the set", id)
		}
	}
	d := h.descendantsFor(v, hop)
	if d[parent] != 2 || d[other] != 0 {
		t.Errorf("descendantsFor = %v: want the hop's count (2) and nothing for an unrelated task", d)
	}
	if _, listed := d[other]; listed {
		t.Error("descendantsFor counted an unrelated task")
	}
	if d := h.descendantsFor(gate.VisibleSet{}, gate.ParentRead{}); len(d) != 0 {
		t.Errorf("the zero set counted %v", d)
	}
}

// An action edit whose editor no longer holds action_admin (revoked between
// dispatch and the edit) refuses rather than counting no holders.
func TestActionHoldersRefuseWithoutActionAdmin(t *testing.T) {
	h := newTestHandler(t)
	editor := findingTask(t, h, protocol.TaskID{}, authority.Grant{Caps: requiredCentral(protocol.TaskControlKind_OpenExecRun)})
	cid := bindPrincipal(t, h, editor)
	who := caller{Principal: pOf(h, cid), cid: cid}
	action := [16]byte{7}
	holder := findingTask(t, h, protocol.TaskID{}, authority.Grant{})
	h.Tasks.mu.Lock()
	h.Tasks.tasks[holder].Scope.Overrides = []authority.ScopeOverride{{Caps: requiredCentral(protocol.TaskControlKind_OpenExecRun),
		Cond: &authority.Condition{Kind: protocol.ConditionKind_ActionSet, Actions: [][16]byte{action}}}}
	h.Tasks.mu.Unlock()
	if refused, _ := h.actionEditRefusals(who, action); refused == 0 {
		t.Error("an editor without action_admin passed the holder check")
	}
}
