package server

import (
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// A re-grant permit writes the task it was checked against and no other.
func TestSetCapsWithAPermitForAnotherTaskChangesNothing(t *testing.T) {
	s := NewTaskStore()
	t1 := createTask(s, protocol.TaskID{})
	t2 := createTask(s, protocol.TaskID{})
	before, _ := s.Get(t2)
	forT1 := gate.TestPermit[gate.Regrant](t1, 0)
	if _, ok := s.SetCaps(forT1, t2, GrantUpdate{Caps: true, To: authority.Grant{Caps: protocol.Capability_Cancel}}, AuthorityWrite{}); ok {
		t.Fatal("T1's permit wrote T2's caps")
	}
	if after, _ := s.Get(t2); after.Capabilities != before.Capabilities {
		t.Fatalf("T2's caps changed: %v → %v", before.Capabilities, after.Capabilities)
	}
	if _, ok := s.SetCaps(forT1, t1, GrantUpdate{Caps: true, To: authority.Grant{Caps: protocol.Capability_Cancel}}, AuthorityWrite{}); !ok {
		t.Fatal("T1's own permit did not write T1")
	}
}

func TestRenameWithAPermitForAnotherTaskChangesNothing(t *testing.T) {
	s := NewTaskStore()
	t1 := createTask(s, protocol.TaskID{})
	t2 := createTask(s, protocol.TaskID{})
	if s.SetName(gate.TestPermit[gate.Regrant](t1, 0), t2, "posing") == nil {
		t.Fatal("T1's permit renamed T2")
	}
	if got, _ := s.Get(t2); got.Name == "posing" {
		t.Fatal("T2's name changed")
	}
}
