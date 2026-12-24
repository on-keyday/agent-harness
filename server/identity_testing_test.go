package server

import (
	"encoding/hex"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// Test wiring that dispatches without a handshake records the identity the
// handshake would have: a connection with none holds nothing (B5).

// recordOperator makes cid the operator, as a cli/tui/webui handshake does.
func recordOperator(h *TaskHandler, cid objproto.ConnectionID) {
	h.recordIdentity(cid, h.connGenOf(cid), gate.OperatorIdentity())
}

// recordTask makes cid act as taskHex, as an agent handshake does.
func recordTask(t *testing.T, h *TaskHandler, cid objproto.ConnectionID, taskHex string) {
	t.Helper()
	h.recordIdentity(cid, h.connGenOf(cid), gate.TaskIdentity(hexToTaskID(t, taskHex), [32]byte{}))
}

// principal is cid's principal, for a test that calls a checking function
// directly.
func principal(t *testing.T, h *TaskHandler, cid objproto.ConnectionID) gate.Principal {
	t.Helper()
	return gate.Resolve(gateFacts{h}, h.identityOf(cid))
}

// asOperator records cid as the operator and returns it, for an inline id.
func asOperator(h *TaskHandler, cid objproto.ConnectionID) objproto.ConnectionID {
	recordOperator(h, cid)
	return cid
}

// opFake records c's connection as the operator and returns c.
func opFake(h *TaskHandler, c *fakeConn) *fakeConn {
	recordOperator(h, c.ConnectionID())
	return c
}

// pOf is cid's principal, for a test helper with no *testing.T.
func pOf(h *TaskHandler, cid objproto.ConnectionID) gate.Principal {
	return gate.Resolve(gateFacts{h}, h.identityOf(cid))
}

// operatorRunnerView is the operator's runner view: every runner shown.
func operatorRunnerView(h *TaskHandler) gate.RunnerView {
	return pOf(h, operatorConn(h, "9898").ConnectionID()).RunnerView()
}

// heldOf is what cid holds, narrowed to caps: a test that opens with fewer
// bits than its caller holds, as an open whose grant was narrowed after its
// dispatch does.
func heldOf(h *TaskHandler, cid objproto.ConnectionID, caps protocol.Capability) gate.Held {
	return pOf(h, cid).Held().Narrow(caps)
}

// callerFor is cid's caller, for a test that calls a handler directly.
func callerFor(h *TaskHandler, cid objproto.ConnectionID) caller {
	return caller{pOf(h, cid), cid}
}

// admittedPermit is the target the Router would have admitted for a request
// naming id, for a test that calls a handler directly.
func admittedPermit(id protocol.TaskID) gate.TaskPermit {
	return gate.TestPermit[gate.Admitted](hex.EncodeToString(id.Id[:]), 0)
}

// conditionPermit is a Condition permit for the task id names, for a test
// that calls a ConditionedTarget handler directly.
func conditionPermit(id protocol.TaskID) gate.Permit[gate.Condition] {
	return gate.TestPermit[gate.Condition](hex.EncodeToString(id.Id[:]), 0)
}

// allStores is what an unconditioned transcript_read may read.
func allStores(t *testing.T) gate.TranscriptStores {
	t.Helper()
	h := newTestHandler(t)
	kind := protocol.TaskControlKind_TranscriptGet
	s, v := pOf(h, objproto.ConnectionID{}).RequireTranscriptStores(gate.TestPermit[gate.Admitted]("aa", uint64(kind)), kind)
	if _, limited := s.Limited(); v.Kind != gate.Allowed || limited {
		t.Fatalf("the operator's stores: %+v limited=%v", v, limited)
	}
	return s
}
