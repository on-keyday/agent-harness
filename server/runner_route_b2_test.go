package server

import (
	"context"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// B2 (authz gate spec §6.1): a runner message about a forward or a data-plane
// grant is acted on only when its sender is the runner connection that holds
// it, and a telemetry answer only when it comes from the connection the
// question was put to. Written in P4 Task 1 (red), enabled by Task 5.

// b2Server is a server with two registered runners, A and B.
func b2Server(t *testing.T) (*Server, *fakeConn, *fakeConn) {
	t.Helper()
	s := New(Config{})
	a := &fakeConn{id: tcid("runner-a")}
	b := &fakeConn{id: tcid("runner-b")}
	s.registry.Add(&RunnerEntry{ID: a.id, Identity: testRunnerID("runner-a"), Conn: a, ActiveTasks: map[string]struct{}{}})
	s.registry.Add(&RunnerEntry{ID: b.id, Identity: testRunnerID("runner-b"), Conn: b, ActiveTasks: map[string]struct{}{}})
	return s, a, b
}

// b2RemoteForward registers a -R forward whose runner-side state is on a.
func b2RemoteForward(s *Server, a *fakeConn) uint64 {
	pf := &portForward{direction: protocol.PortForwardDirection_Remote, protocolKind: protocol.ForwardProtocol_Tcp,
		taskIDHex: "00112233445566778899aabbccddeeff", runnerID: testRunnerID("runner-a"),
		control: newRecordingBidiStream(1)}
	pf.setHolder(a.ConnectionID().String())
	return s.taskHandler.pforwards().add(pf)
}

func sendRunnerMessage(t *testing.T, s *Server, from *fakeConn, msg *protocol.RunnerMessage) {
	t.Helper()
	s.runnerHandler.Handle(from, encodeRunnerMessage(t, msg))
}

func TestB2RemoteForwardConnOnlyFromItsRunner(t *testing.T) {
	s, a, b := b2Server(t)
	fid := b2RemoteForward(s, a)
	calls := make(chan ConnHandle, 4)
	s.runnerHandler.OnRemoteForwardConn = func(conn ConnHandle, _ gate.RunnerForwardReport, _ *protocol.RemoteForwardConn) { calls <- conn }
	msg := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_RemoteForwardConn}
	msg.SetRemoteForwardConn(protocol.RemoteForwardConn{ForwardId: fid, StreamId: 9})

	sendRunnerMessage(t, s, b, msg)
	select {
	case c := <-calls:
		t.Fatalf("runner B's remote_forward_conn for runner A's forward reached the handler (from %v)", c.ConnectionID())
	case <-time.After(200 * time.Millisecond):
	}
	sendRunnerMessage(t, s, a, msg)
	select {
	case c := <-calls:
		if c.ConnectionID() != a.ConnectionID() {
			t.Fatalf("handled from %v, want runner A", c.ConnectionID())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("runner A's own remote_forward_conn was not handled")
	}
}

func TestB2ForwardSetupResultOnlyFromItsRunner(t *testing.T) {
	s, a, b := b2Server(t)
	fid := b2RemoteForward(s, a)
	var from []ConnHandle
	s.runnerHandler.OnForwardSetupResult = func(by gate.RunnerForwardReport, m *protocol.ForwardSetupResult) {
		if by.CoversForward(gate.ForwardFacts{ID: m.ForwardId, RunnerCID: a.ConnectionID().String()}) {
			from = append(from, a)
		} else {
			from = append(from, b)
		}
	}
	msg := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_ForwardSetupResult}
	msg.SetForwardSetupResult(protocol.ForwardSetupResult{ForwardId: fid})

	sendRunnerMessage(t, s, b, msg)
	if len(from) != 0 {
		t.Fatal("runner B's forward_setup_result for runner A's forward reached the handler")
	}
	sendRunnerMessage(t, s, a, msg)
	if len(from) != 1 || from[0].ConnectionID() != a.ConnectionID() {
		t.Fatalf("handled from %v, want runner A once", from)
	}
}

func TestB2DataPlaneFinishedOnlyFromItsRunner(t *testing.T) {
	s, a, b := b2Server(t)
	entryA, ok := s.registry.Get(a.ConnectionID())
	if !ok {
		t.Fatal("runner A not registered")
	}
	grant := [16]byte{0xd9, 1}
	s.rememberGrant("00112233445566778899aabbccddeeff", issuedGrant{grantID: grant, entry: &entryA,
		issuedUnixMs: uint64(time.Now().UnixMilli())})
	var finished [][16]byte
	s.runnerHandler.OnDataPlaneFinished = func(_ gate.RunnerDataPlaneReport, id [16]byte) { finished = append(finished, id) }
	msg := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_DataPlaneFinished}
	msg.SetDataPlaneFinished(protocol.DataPlaneFinished{GrantId: grant})

	sendRunnerMessage(t, s, b, msg)
	if len(finished) != 0 {
		t.Fatal("runner B's data_plane_finished for runner A's grant reached the handler")
	}
	sendRunnerMessage(t, s, a, msg)
	if len(finished) != 1 || finished[0] != grant {
		t.Fatalf("finished = %x, want runner A's grant once", finished)
	}
}

// Also Review Focus 5: two questions in flight to two peers, each answered by
// its own peer, both arrive.
func TestB2TelemetryAnswerOnlyFromTheAskedConnection(t *testing.T) {
	s, a, b := b2Server(t)
	type result struct {
		resp protocol.TelemetryResponse
		err  error
	}
	ask := func(conn *fakeConn) chan result {
		ch := make(chan result, 1)
		go func() {
			r, err := s.askTelemetry(context.Background(), conn, protocol.TelemetryRequest{Kind: protocol.TelemetryKind_TrsfState})
			ch <- result{r, err}
		}()
		return ch
	}
	requestID := func(conn *fakeConn) uint32 {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			for _, m := range conn.Sent() {
				if len(m) > 0 && appwire.AppKind(m[0]) == appwire.AppKind_Telemetry {
					var req protocol.TelemetryRequest
					if _, err := req.Decode(m[1:]); err != nil {
						t.Fatalf("decode telemetry request: %v", err)
					}
					return req.RequestId
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("no telemetry request sent on %v", conn.ConnectionID())
		return 0
	}
	answer := func(from *fakeConn, id uint32) {
		resp := protocol.TelemetryResponse{Kind: protocol.TelemetryKind_TrsfState, RequestId: id, Status: protocol.TelemetryStatus_Ok}
		resp.SetTrsfState(protocol.TelemetryTrsfStateBody{})
		payload, err := resp.Append([]byte{byte(appwire.AppKind_Telemetry)})
		if err != nil {
			t.Fatal(err)
		}
		s.dispatcher.Dispatch(from, payload)
	}

	gotA, gotB := ask(a), ask(b)
	idA, idB := requestID(a), requestID(b)
	answer(b, idA) // B answers the question put to A
	select {
	case r := <-gotA:
		t.Fatalf("A's question took B's answer: %+v", r)
	case <-time.After(200 * time.Millisecond):
	}
	answer(a, idA)
	answer(b, idB)
	for name, ch := range map[string]chan result{"A": gotA, "B": gotB} {
		select {
		case r := <-ch:
			if r.err != nil {
				t.Fatalf("%s: %v", name, r.err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s's own answer did not arrive", name)
		}
	}
}

// runnerSends delivers msg from conn through a RunnerHandler wired to h as
// Server.New wires the server's: the router checks ownership against h's
// facts, then h's effects run with the report it minted.
func runnerSends(t *testing.T, h *TaskHandler, conn ConnHandle, msg *protocol.RunnerMessage) {
	t.Helper()
	rh := &RunnerHandler{Registry: h.Registry, Tasks: h.Tasks, Now: time.Now, Facts: gateFacts{h},
		OnForwardEnded: h.handleForwardEnded, OnExecRunFinished: h.handleExecRunFinished,
		OnForwardSetupResult: h.handleForwardSetupResult, OnRemoteForwardConn: h.handleRemoteForwardConn}
	rh.Handle(conn, encodeRunnerMessage(t, msg))
}

func forwardEndedMsg(fe *protocol.ForwardEnded) *protocol.RunnerMessage {
	m := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_ForwardEnded}
	m.SetForwardEnded(*fe)
	return m
}

func execFinishedMsg(fin *protocol.ExecRunFinished) *protocol.RunnerMessage {
	m := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_ExecRunFinished}
	m.SetExecRunFinished(*fin)
	return m
}
