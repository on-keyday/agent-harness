package server

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// peerTelemetryTimeout bounds one round trip to a peer. Short: the answer is a
// snapshot of counters already in memory, so a peer that has not replied in
// this long is not slow, it is not answering.
const peerTelemetryTimeout = 3 * time.Second

// telemetryPending correlates a peer's answer with the caller waiting for it.
//
// Keyed by request_id rather than by the peer's connection id, which is what
// the data-plane sibling uses. The id is on the wire, so reading it is what
// keeps it from being a field nobody consults — and it lets two callers poll
// the same peer at once, which --watch makes ordinary.
//
// ONE table for every peer kind. It was briefly two, split on the argument that
// a runner and a client carried different response types; giving them one wire
// removed the difference, and the table that existed only to hold it.
type telemetryPending struct {
	seq atomic.Uint32

	mu sync.Mutex
	ch map[uint32]pendingAnswer
}

// pendingAnswer is one question in flight: where its answer goes, and the
// connection it was put on -- the only one whose answer is accepted (B2).
type pendingAnswer struct {
	ch     chan protocol.TelemetryResponse
	sentTo objproto.ConnectionID
}

func (p *telemetryPending) register(sentTo objproto.ConnectionID) (uint32, chan protocol.TelemetryResponse) {
	id := p.seq.Add(1)
	respCh := make(chan protocol.TelemetryResponse, 1)
	p.mu.Lock()
	if p.ch == nil {
		p.ch = map[uint32]pendingAnswer{}
	}
	p.ch[id] = pendingAnswer{ch: respCh, sentTo: sentTo}
	p.mu.Unlock()
	return id, respCh
}

// sentTo is the connection request id was put on; false when no such
// question is in flight (it timed out, or never was).
func (p *telemetryPending) sentTo(id uint32) (objproto.ConnectionID, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	a, ok := p.ch[id]
	return a.sentTo, ok
}

func (p *telemetryPending) forget(id uint32) {
	p.mu.Lock()
	delete(p.ch, id)
	p.mu.Unlock()
}

func (p *telemetryPending) deliver(resp protocol.TelemetryResponse) {
	p.mu.Lock()
	a, ok := p.ch[resp.RequestId]
	p.mu.Unlock()
	ch := a.ch
	if !ok {
		// A late answer to a request that already timed out. Not worth a
		// warning: --watch produces these whenever a peer is slow once.
		return
	}
	select {
	case ch <- resp:
	default:
	}
}

// The two refusals a peer can name, kept apart from "it never answered" because
// they send the caller somewhere different: these are answers.
var (
	errTelemetryUnsupported    = errors.New("peer does not answer that question")
	errTelemetryUnknownForward = errors.New("peer holds no forward by that id")
)

// askTelemetry puts one question to a peer and waits for the answer.
//
// ONE implementation for every peer kind, which is the point: a runner and a
// cli client are asked the same bytes on the same AppKind, so which connection
// the request leaves on is the only thing that differs between them. This was
// briefly two — a pending table and an ask-and-await per peer kind, the second
// a copy of the first with the response type swapped.
func (s *Server) askTelemetry(ctx context.Context, conn ConnHandle, req protocol.TelemetryRequest) (protocol.TelemetryResponse, error) {
	var zero protocol.TelemetryResponse
	if conn == nil {
		return zero, fmt.Errorf("peer offline")
	}
	id, respCh := s.telemetry.register(conn.ConnectionID())
	defer s.telemetry.forget(id)

	req.RequestId = id
	payload, err := req.Append([]byte{byte(appwire.AppKind_Telemetry)})
	if err != nil {
		return zero, fmt.Errorf("encode: %w", err)
	}
	if _, _, err := conn.SendMessage(payload); err != nil {
		return zero, fmt.Errorf("send: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, peerTelemetryTimeout)
	defer cancel()
	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case resp := <-respCh:
		switch resp.Status {
		case protocol.TelemetryStatus_Ok:
			return resp, nil
		case protocol.TelemetryStatus_UnknownForward:
			return zero, errTelemetryUnknownForward
		default:
			return zero, errTelemetryUnsupported
		}
	}
}

// peerTrsfState asks one peer — a runner or a client — for its own transport
// state.
func (s *Server) peerTrsfState(ctx context.Context, conn ConnHandle) ([]protocol.TrsfConnState, int64, error) {
	resp, err := s.askTelemetry(ctx, conn, protocol.TelemetryRequest{Kind: protocol.TelemetryKind_TrsfState})
	if err != nil {
		return nil, 0, err
	}
	body := resp.TrsfState()
	if body == nil {
		return nil, 0, fmt.Errorf("telemetry: an ok trsf_state answer carried no body")
	}
	// The PEER's stamp, not this server's: the counters advanced on its clock,
	// and one round trip separates the two.
	return body.Conns, int64(body.SampledUnixNs), nil
}

// clientTrsfState asks the client on cid for its transport state. A runner
// answers telemetry as a client does, so a connection v does not show in
// `conns`, a hidden runner's, is as unknown here.
func (s *Server) clientTrsfState(ctx context.Context, v connView, cid protocol.ConnID) ([]protocol.TrsfConnState, int64, error) {
	conn, ok := s.connByID(cid)
	if !ok || s.connInfoFor(conn, v) == nil {
		return nil, 0, errClientOffline
	}
	return s.peerTrsfState(ctx, conn)
}

// connByID finds a live wrapped connection by its id, which is how a client is
// named on the wire.
func (s *Server) connByID(cid protocol.ConnID) (streamingConn, bool) {
	s.activeConnsMu.Lock()
	defer s.activeConnsMu.Unlock()
	sc, ok := s.activeConns[cid.ToObjproto()]
	return sc, ok
}

// deliverTelemetryResponse routes a peer's answer to whoever asked. Every peer
// kind arrives here; the answer names the request it belongs to, and is
// accepted only from the connection that request was put on (B2): request
// ids are a dense counter, so any peer could otherwise answer another's.
func (s *Server) deliverTelemetryResponse(from ConnHandle, payload []byte) {
	var resp protocol.TelemetryResponse
	if _, err := resp.Decode(payload); err != nil {
		s.cfg.Logger.Warn("telemetry: undecodable response", "err", err)
		return
	}
	if _, inFlight := s.telemetry.sentTo(resp.RequestId); !inFlight {
		// A late answer to a request that already timed out; --watch
		// produces these whenever a peer is slow once.
		return
	}
	if from == nil || !gate.AcceptAnswer(gateFacts{s.taskHandler}, from.ConnectionID(), gate.AnswerTelemetry, resp.RequestId) {
		s.cfg.Logger.Warn("telemetry: answer from a connection the question was not put on; dropped", "request_id", resp.RequestId)
		return
	}
	s.telemetry.deliver(resp)
}

// awaitsAnswer is the server's pending tables as the gate asks them: a
// telemetry question by request id and the connection it was put on, a relay
// setup or a data-plane push by the connection and the slot it names, a roots
// edit by request id and connection.
func (s *Server) awaitsAnswer(cid objproto.ConnectionID, kind gate.AnswerKind, requestID uint32) bool {
	switch kind {
	case gate.AnswerTelemetry:
		sentTo, ok := s.telemetry.sentTo(requestID)
		return ok && sentTo == cid
	case gate.AnswerEstablishRelay:
		if requestID > 0xffff {
			return false // a slot_id is a u16
		}
		s.relayRespChMu.Lock()
		defer s.relayRespChMu.Unlock()
		_, ok := s.relayRespCh[relayWaitKey{conn: cid, slot: uint16(requestID)}]
		return ok
	case gate.AnswerAuthorizeDataPlane:
		if requestID > 0xffff {
			return false // a slot_id is a u16
		}
		s.dpRespChMu.Lock()
		defer s.dpRespChMu.Unlock()
		_, ok := s.dpRespCh[dpWaitKey{conn: cid, slot: uint16(requestID)}]
		return ok
	case gate.AnswerRootsEdit:
		return s.taskHandler.rootsEdits.awaits(cid, requestID)
	case gate.AnswerCheckPaths:
		return s.taskHandler.direct.awaits(cid, requestID)
	}
	return false
}

// peerForwardDrops asks one endpoint what IT dropped for a forward.
func (s *Server) peerForwardDrops(ctx context.Context, conn ConnHandle, forwardID uint64) (protocol.ForwardDropsBody, error) {
	req := protocol.TelemetryRequest{Kind: protocol.TelemetryKind_ForwardDrops}
	req.SetForwardDrops(protocol.ForwardDropsQuery{ForwardId: forwardID})
	resp, err := s.askTelemetry(ctx, conn, req)
	if err != nil {
		return protocol.ForwardDropsBody{}, err
	}
	body := resp.ForwardDrops()
	if body == nil {
		return protocol.ForwardDropsBody{}, fmt.Errorf("telemetry: an ok forward_drops answer carried no body")
	}
	return *body, nil
}

// fillEndpointDrops asks both ends of every udp row what each of them dropped,
// and writes the answers onto the rows under their own per-hop keys.
//
// Only reached when the caller asked for it. It is two round trips per forward
// against a plain listing's map walk, and the numbers it adds are the ones the
// server structurally cannot know: a datagram an endpoint refused never arrived
// here. Measured at an offered 3,500 datagrams/s, that was 74% of the loss and
// every operator surface read zero for it.
//
// A peer that does not answer leaves its keys ABSENT rather than zero. The
// difference is the whole reason the row is a keyed list: "this endpoint did
// not report" and "this endpoint dropped nothing" send an operator to different
// places, and the three seconds an unreachable peer costs is itself a finding.
//
// Concurrent across rows and across the two ends of each, because the cost is
// entirely waiting: serially, one unreachable endpoint would add its full
// timeout to every row behind it.
func (s *Server) fillEndpointDrops(ctx context.Context, rows []protocol.PortForwardInfo) {
	if s.taskHandler == nil {
		return
	}
	type answer struct {
		row  int
		hop  protocol.ForwardHop
		body protocol.ForwardDropsBody
	}
	out := make(chan answer, 2*len(rows))
	var wg sync.WaitGroup
	ask := func(i int, hop protocol.ForwardHop, conn ConnHandle, id uint64) {
		if conn == nil {
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			body, err := s.peerForwardDrops(ctx, conn, id)
			if err != nil {
				s.cfg.Logger.Debug("forward drops: endpoint did not answer",
					"fwd", id, "hop", hop.String(), "err", err)
				return
			}
			out <- answer{row: i, hop: hop, body: body}
		}()
	}
	for i := range rows {
		// A udp row is one that reports a datagram size. Asking a tcp forward
		// what datagrams it dropped is a question with no meaning, and the row
		// itself is what says which kind it is.
		if _, ok := rows[i].Counter(protocol.ForwardCounterKey_MaxDatagramSize); !ok {
			continue
		}
		pf, ok := s.taskHandler.pforwards().get(rows[i].ForwardId)
		if !ok {
			continue // torn down between the listing and here; ordinary
		}
		ask(i, protocol.ForwardHopClient, pf.clientCxn, rows[i].ForwardId)
		if runner, rok := s.registry.GetByIdentity(pf.runnerID); rok {
			ask(i, protocol.ForwardHopRunner, runner.Conn, rows[i].ForwardId)
		}
	}
	wg.Wait()
	close(out)
	for a := range out {
		rows[a.row].SetForwardDropCounters(a.hop, a.body)
	}
}
