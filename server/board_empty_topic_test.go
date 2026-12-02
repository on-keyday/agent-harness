package server

import (
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Review fix M1: the empty topic is answered by the board, as it was before
// the board permits: a permit covers exactly the topic it was checked for,
// "" included, and the operator face keeps its answers.
func TestBoardOperatorEmptyTopicAnswersUnchanged(t *testing.T) {
	h, conn := newBoardTestHandler(t)
	p := pOf(h, conn.ConnectionID())
	if !p.IsOperator() {
		t.Fatal("fixture: the connection must be the operator")
	}
	set := &protocol.BoardRetainRequest{TtlMs: 1000}
	h.handleBoardRetain(conn, 1, set, p)
	if st := retainResp(t, conn).Status; st != protocol.BoardRetainStatus_NotRetainable {
		t.Errorf("retain set \"\": %v, want not_retainable", st)
	}
	clear := &protocol.BoardRetainRequest{}
	clear.SetClear(true)
	h.handleBoardRetain(conn, 2, clear, p)
	if st := retainResp(t, conn).Status; st != protocol.BoardRetainStatus_Ok {
		t.Errorf("retain clear \"\": %v, want ok", st)
	}
	h.handleBoardFlush(conn, 3, "", p)
	if st := flushResp(t, conn).Status; st != protocol.BoardFlushStatus_NotFound {
		t.Errorf("flush \"\": %v, want not_found", st)
	}
}

func retainResp(t *testing.T, conn *fakeConn) *protocol.BoardRetainResponse {
	t.Helper()
	r := lastTaskControlResponse(t, conn)
	return r.BoardRetain()
}

func flushResp(t *testing.T, conn *fakeConn) *protocol.BoardFlushResponse {
	t.Helper()
	r := lastTaskControlResponse(t, conn)
	return r.BoardFlush()
}
