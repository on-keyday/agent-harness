package server

import (
	"testing"

	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// Test wiring that dispatches without a handshake records the identity the
// handshake would have: a connection with none holds nothing (B5).

// recordOperator makes cid the operator, as a cli/tui/webui handshake does.
func recordOperator(h *TaskHandler, cid objproto.ConnectionID) {
	h.recordIdentity(cid, gate.OperatorIdentity())
}

// recordTask makes cid act as taskHex, as an agent handshake does.
func recordTask(t *testing.T, h *TaskHandler, cid objproto.ConnectionID, taskHex string) {
	t.Helper()
	h.recordIdentity(cid, gate.TaskIdentity(hexToTaskID(t, taskHex), [32]byte{}))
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
