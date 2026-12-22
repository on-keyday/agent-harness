package server

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// trsfConnStates is the ONE walk of this process's connections. SIGUSR1's dump
// and the trsf_state request both read it, so the two views cannot drift into
// reporting different numbers for the same connection.
//
// Visibility is not decided here and is not restated here: it is connInfoFor's
// decision, the same one `conns` publishes. A caller therefore sees the trsf
// state of exactly the connections it can already see listed — and, by that
// same rule, a caller without runner_view sees no runner connection at all.
// A runner's connection multiplexes every task on that runner, so its
// congestion counters are the sum over all of them and cannot be attributed
// to, or filtered by, one task: they are a fact about the runner.
func (s *Server) trsfConnStates(v connView) ([]protocol.TrsfConnState, int64) {
	sampled := time.Now().UnixNano()
	s.activeConnsMu.Lock()
	conns := make([]streamingConn, 0, len(s.activeConns))
	for _, c := range s.activeConns {
		conns = append(conns, c)
	}
	s.activeConnsMu.Unlock()

	out := make([]protocol.TrsfConnState, 0, len(conns))
	for _, c := range conns {
		info := s.connInfoFor(c, v)
		if info == nil {
			continue // not visible to this caller
		}
		st := c.trans.GetInternalState()
		if st == nil {
			continue // a connection whose transport is already gone
		}
		row := protocol.TrsfRowFrom(st)
		row.Role = info.Role
		row.PrincipalTask = info.PrincipalTask
		row.SetCid(info.Cid)
		out = append(out, row)
	}
	return out, sampled
}

// handleTrsfState answers a caller's request for congestion state.
//
// No capability bit is read, deliberately. Which connections the answer carries
// is decided exactly as `conns` decides it (connInfoFor), so this hands back
// the trsf state of connections the caller can already see listed and nothing
// more. Asking a RUNNER needs the global view, because every connection a
// runner holds is either its shared server connection -- which has no
// principal task to project from, and whose counters are the sum over every
// task on that runner -- or a data-plane one; and it needs runner_view, because
// the answer is about a runner (runner-view spec §5.2): a runner outside the
// runner view answers as a connection no runner is on.
func (h *TaskHandler) handleTrsfState(conn ConnHandle, requestID uint32, p gate.Principal, req *protocol.TrsfStateRequest) {
	// The rows go on a stream and the response carries only its id, exactly as
	// handleListConns does. Inline they do not fit: ten rows is 1229 bytes
	// against udp's 1200 path MTU, objproto does not split an application
	// message, and the failed send is a dropped error the caller sees as a
	// hang. Loopback's 65536 hides all of that, which is why the first cut of
	// this shipped inline and passed every local test.
	respond := func(st protocol.TrsfStateStatus, streamID uint64) {
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_TrsfState, RequestId: requestID}
		resp.SetTrsfState(protocol.TrsfStateResponse{Status: st, StreamId: streamID})
		conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
	}
	send := func(rows []protocol.TrsfConnState, sampledUnixNs int64) {
		var body protocol.TrsfStateResultBody
		body.Count = uint16(len(rows))
		body.SampledUnixNs = uint64(sampledUnixNs)
		body.SetConns(rows)
		bodyBytes, err := body.EncodeCopy(nil)
		if err != nil {
			slog.Error("trsf_state: encode body", "err", err)
			respond(protocol.TrsfStateStatus_Unavailable, 0)
			return
		}
		stream := conn.CreateSendStream()
		if stream == nil {
			respond(protocol.TrsfStateStatus_Unavailable, 0)
			return
		}
		// The id goes back BEFORE the bytes: the caller waits for the stream to
		// become visible by that id, so writing first would race it.
		respond(protocol.TrsfStateStatus_Ok, uint64(stream.ID()))
		if werr := stream.AppendData(false, bodyBytes); werr != nil {
			slog.Warn("trsf_state: write body", "err", werr)
			return
		}
		_ = stream.AppendData(true)
	}

	view := connViewOf(p)

	if req.Target == protocol.TrsfTarget_Server {
		if h.TrsfStateFn == nil {
			respond(protocol.TrsfStateStatus_Unavailable, 0)
			return
		}
		send(h.TrsfStateFn(view))
		return
	}

	if !view.all || (req.Target != protocol.TrsfTarget_Client && p.RunnerView().None()) {
		respond(protocol.TrsfStateStatus_NotPermitted, 0)
		return
	}

	if req.Target == protocol.TrsfTarget_Client {
		if h.ClientTrsfStateFn == nil {
			respond(protocol.TrsfStateStatus_Unavailable, 0)
			return
		}
		// OFF the receive goroutine, unlike the runner branch beside it, and
		// this is not a style choice. A connection's inbound messages are
		// handled serially, so asking a CLIENT while serving that same
		// client's request means the answer arrives on the goroutine that is
		// blocked waiting for it: a deadlock the timeout breaks three seconds
		// later. Asking a runner cannot do this, because its answer comes back
		// on a different connection.
		go h.answerClientTrsfState(view, req.PeerCid, respond, send)
		return
	}

	if h.RunnerTrsfStateFn == nil {
		respond(protocol.TrsfStateStatus_Unavailable, 0)
		return
	}
	if !h.runnerConnShown(p.RunnerView(), req.PeerCid.ToObjproto()) {
		respond(protocol.TrsfStateStatus_RunnerOffline, 0)
		return
	}
	rows, sampled, err := h.RunnerTrsfStateFn(context.Background(), req.PeerCid)
	switch {
	case errors.Is(err, errRunnerOffline):
		respond(protocol.TrsfStateStatus_RunnerOffline, 0)
	case err != nil:
		slog.Warn("trsf_state: runner did not answer", "err", err)
		respond(protocol.TrsfStateStatus_Unavailable, 0)
	default:
		send(rows, sampled)
	}
}

// answerClientTrsfState runs the client round trip on its own goroutine. See
// the call site for why it cannot run on the receive goroutine.
func (h *TaskHandler) answerClientTrsfState(view connView, peer protocol.ConnID,
	respond func(protocol.TrsfStateStatus, uint64), send func([]protocol.TrsfConnState, int64)) {
	rows, sampled, err := h.ClientTrsfStateFn(context.Background(), view, peer)
	switch {
	case errors.Is(err, errClientOffline):
		// Reuses the runner-offline status rather than minting a second one: it
		// says "no such peer is connected", which is the same thing the caller
		// must do about it.
		respond(protocol.TrsfStateStatus_RunnerOffline, 0)
	case err != nil:
		slog.Warn("trsf_state: client did not answer", "err", err)
		respond(protocol.TrsfStateStatus_Unavailable, 0)
	default:
		send(rows, sampled)
	}
}

// errRunnerOffline separates "no such runner" from "the runner did not answer",
// because the two send the caller to different places: one is a stale id, the
// other is a runner worth looking at.
var errRunnerOffline = errors.New("runner offline")

// errClientOffline separates "no such client connection" from "the client did
// not answer", the same split errRunnerOffline makes: one is a stale id, the
// other is a client worth looking at.
var errClientOffline = errors.New("client offline")
