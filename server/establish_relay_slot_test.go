package server

import (
	"context"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// Two EstablishRelay requests to ONE relay runner overlap whenever two agent
// dials go through it at once (claude's hooks start two harness-cli in the same
// second). The waiter was keyed by the relay runner's connection alone, so the
// second replaced the first, whose dial then failed hop_setup_failed although
// the relay runner had set both up (seen live 2026-12-18). The answer names its
// slot, and the waiter is keyed by (connection, slot).
func TestOverlappingEstablishRelaysToOneRunnerEachGetTheirOwnAnswer(t *testing.T) {
	s := New(Config{})
	conn := &fakeConn{id: mustParseCID(t, "ws:192.0.2.7:8539-1")}
	entry := &RunnerEntry{Conn: conn}

	type result struct {
		resp protocol.EstablishRelayResponse
		err  error
	}
	ask := func(slot uint16) chan result {
		ch := make(chan result, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			r, err := s.sendEstablishRelayRequest(ctx, entry, protocol.EstablishRelayRequest{SlotId: slot})
			ch <- result{r, err}
		}()
		return ch
	}
	a, b := ask(100), ask(200)

	// Both requests are on the wire and both waiters are registered.
	deadline := time.Now().Add(5 * time.Second)
	for !(s.awaitsAnswer(conn.id, gate.AnswerEstablishRelay, 100) && s.awaitsAnswer(conn.id, gate.AnswerEstablishRelay, 200)) {
		if time.Now().After(deadline) {
			t.Fatalf("both waiters never registered (sent %d messages)", len(conn.Sent()))
		}
		time.Sleep(5 * time.Millisecond)
	}
	if s.awaitsAnswer(conn.id, gate.AnswerEstablishRelay, 300) {
		t.Fatal("a slot nobody asked for reads as awaited")
	}

	// Answered out of order, with different statuses, so a swap would show.
	s.deliverEstablishRelayResponse(conn, protocol.EstablishRelayResponse{SlotId: 200, Status: protocol.EstablishRelayStatus_SlotCollision})
	s.deliverEstablishRelayResponse(conn, protocol.EstablishRelayResponse{SlotId: 100, Status: protocol.EstablishRelayStatus_Ok})

	for slot, ch := range map[uint16]chan result{100: a, 200: b} {
		select {
		case r := <-ch:
			want := protocol.EstablishRelayStatus_Ok
			if slot == 200 {
				want = protocol.EstablishRelayStatus_SlotCollision
			}
			if r.err != nil || r.resp.Status != want || r.resp.SlotId != slot {
				t.Errorf("slot %d: got %+v, %v; want status %v", slot, r.resp, r.err, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("slot %d: no answer", slot)
		}
	}
	if s.awaitsAnswer(conn.id, gate.AnswerEstablishRelay, 100) || s.awaitsAnswer(conn.id, gate.AnswerEstablishRelay, 200) {
		t.Error("a waiter outlived its answer")
	}
}

// The gate admits an EstablishRelayResponse only as the answer to the slot it
// names: the route hands the slot to AwaitsAnswer as the request id.
func TestEstablishRelayResponseRouteNamesItsSlot(t *testing.T) {
	h := &RunnerHandler{}
	route := h.runnerRoutes()[protocol.RunnerMessageType_EstablishRelayResponse]
	var m protocol.RunnerMessage
	m.Kind = protocol.RunnerMessageType_EstablishRelayResponse
	m.SetEstablishRelayResponse(protocol.EstablishRelayResponse{SlotId: 4242})
	if got, want := route.Names(&m), gate.AnswersRequest(gate.AnswerEstablishRelay, 4242); got != want {
		t.Fatalf("route owned = %+v, want %+v", got, want)
	}
}
