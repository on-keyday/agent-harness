package server

import (
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// A kill's permit ends the exec it was checked against and no other: passed
// for another exec, the removal refuses and that exec stays registered.
func TestExecKillPermitDoesNotEndAnotherExec(t *testing.T) {
	h := &TaskHandler{Tasks: NewTaskStore(), Registry: NewRegistry()}
	recordOperator(h, objproto.ConnectionID{})
	a := h.execs().add(&execRun{taskIDHex: "aaaa", control: newRecordingBidiStream(1)})
	b := h.execs().add(&execRun{taskIDHex: "aaaa", control: newRecordingBidiStream(2)})

	forA, v := pOf(h, objproto.ConnectionID{}).RequireExec(a)
	if v.Kind != gate.Allowed {
		t.Fatalf("operator's RequireExec(%d): %+v", a, v)
	}
	if e, ok := h.removeExec(gate.EndExec(forA), b, protocol.ExecEventKind_Killed, -1); ok || e != nil {
		t.Fatalf("A's permit removed exec %d", b)
	}
	if _, still := h.execs().get(b); !still {
		t.Fatal("exec B is gone")
	}
	if _, ok := h.removeExec(gate.EndExec(forA), a, protocol.ExecEventKind_Killed, -1); !ok {
		t.Fatal("A's own permit did not remove A")
	}
}
