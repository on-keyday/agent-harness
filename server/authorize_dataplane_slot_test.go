package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

type dpAskResult struct {
	resp protocol.AuthorizeDataPlaneResponse
	err  error
}

// askDataPlane sends one AuthorizeDataPlane request per slot to conn's runner
// and returns once every waiter is registered.
func askDataPlane(t *testing.T, s *Server, conn *fakeConn, slots ...uint16) map[uint16]chan dpAskResult {
	t.Helper()
	out := make(map[uint16]chan dpAskResult)
	for _, slot := range slots {
		ch := make(chan dpAskResult, 1)
		out[slot] = ch
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			r, err := s.sendAuthorizeDataPlaneRequest(ctx, &RunnerEntry{Conn: conn}, protocol.AuthorizeDataPlaneRequest{SlotId: slot})
			ch <- dpAskResult{r, err}
		}()
	}
	deadline := time.Now().Add(5 * time.Second)
	for _, slot := range slots {
		for !s.awaitsAnswer(conn.id, gate.AnswerAuthorizeDataPlane, uint32(slot)) {
			if time.Now().After(deadline) {
				t.Fatalf("slot %d: waiter never registered", slot)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	return out
}

func dataPlaneAnswer(slot uint16, st protocol.AuthorizeDataPlaneStatus) []byte {
	m := protocol.RunnerMessage{Kind: protocol.RunnerMessageType_AuthorizeDataPlaneResponse}
	m.SetAuthorizeDataPlaneResponse(protocol.AuthorizeDataPlaneResponse{SlotId: slot, Status: st})
	return m.MustAppend(nil)
}

// Two clients asking for --route forwarded or direct on ONE runner overlap.
// The waiter was keyed by the runner's connection alone, so the second request
// took the first one's answer and the first timed out. The answers enter
// through RunnerHandler.Handle, so the gate's check of the slot is covered too.
func TestOverlappingAuthorizeDataPlanesToOneRunnerEachGetTheirOwnAnswer(t *testing.T) {
	s := New(Config{})
	conn := &fakeConn{id: mustParseCID(t, "ws:192.0.2.7:8539-1")}
	asked := askDataPlane(t, s, conn, 100, 200)
	if s.awaitsAnswer(conn.id, gate.AnswerAuthorizeDataPlane, 300) {
		t.Fatal("a slot nobody asked for reads as awaited")
	}

	// Answered out of order, with different statuses, so a swap would show.
	s.runnerHandler.Handle(conn, dataPlaneAnswer(200, protocol.AuthorizeDataPlaneStatus_DuplicateGrant))
	s.runnerHandler.Handle(conn, dataPlaneAnswer(100, protocol.AuthorizeDataPlaneStatus_Ok))

	for slot, want := range map[uint16]protocol.AuthorizeDataPlaneStatus{
		100: protocol.AuthorizeDataPlaneStatus_Ok,
		200: protocol.AuthorizeDataPlaneStatus_DuplicateGrant,
	} {
		r := <-asked[slot]
		if r.err != nil || r.resp.Status != want || r.resp.SlotId != slot {
			t.Errorf("slot %d: got %+v, %v; want status %v", slot, r.resp, r.err, want)
		}
		if s.awaitsAnswer(conn.id, gate.AnswerAuthorizeDataPlane, uint32(slot)) {
			t.Errorf("slot %d: the waiter outlived its answer", slot)
		}
	}
}

// A second request for a slot in flight is refused and sent nowhere; the first
// still gets its answer.
func TestAuthorizeDataPlaneRefusesASlotInFlight(t *testing.T) {
	s := New(Config{})
	conn := &fakeConn{id: mustParseCID(t, "ws:192.0.2.7:8539-1")}
	asked := askDataPlane(t, s, conn, 100)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := s.sendAuthorizeDataPlaneRequest(ctx, &RunnerEntry{Conn: conn}, protocol.AuthorizeDataPlaneRequest{SlotId: 100})
	if err == nil || !strings.Contains(err.Error(), "already being authorized") {
		t.Fatalf("second request for the slot: err = %v, want a refusal", err)
	}
	s.runnerHandler.Handle(conn, dataPlaneAnswer(100, protocol.AuthorizeDataPlaneStatus_Ok))
	if r := <-asked[100]; r.err != nil || r.resp.Status != protocol.AuthorizeDataPlaneStatus_Ok {
		t.Fatalf("first request: got %+v, %v", r.resp, r.err)
	}
}

// A runner from before slot_id answers with the status alone. That does not
// decode, and says nothing about which request it is for: every request waiting
// on that runner fails at once with the reason, and another runner's does not.
func TestOldRunnersAuthorizeDataPlaneAnswerFailsWithTheReason(t *testing.T) {
	s := New(Config{})
	old := &fakeConn{id: mustParseCID(t, "ws:192.0.2.7:8539-1")}
	cur := &fakeConn{id: mustParseCID(t, "ws:192.0.2.8:8539-2")}
	onOld, onCur := askDataPlane(t, s, old, 100, 200), askDataPlane(t, s, cur, 100)

	s.runnerHandler.Handle(old, []byte{
		byte(protocol.RunnerMessageType_AuthorizeDataPlaneResponse), byte(protocol.AuthorizeDataPlaneStatus_Ok)})

	for slot, ch := range onOld {
		r := <-ch
		if r.err == nil || !strings.Contains(r.err.Error(), "another build") {
			t.Errorf("slot %d: err = %v, want the version reason", slot, r.err)
		}
	}
	s.runnerHandler.Handle(cur, dataPlaneAnswer(100, protocol.AuthorizeDataPlaneStatus_Ok))
	if r := <-onCur[100]; r.err != nil || r.resp.Status != protocol.AuthorizeDataPlaneStatus_Ok {
		t.Errorf("the other runner's request: got %+v, %v", r.resp, r.err)
	}
}
