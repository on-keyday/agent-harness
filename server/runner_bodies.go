package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/trsf"
)

// Runner-control messages whose body is on a stream
// (docs/superpowers/specs/2026-12-04-runner-control-bodies-streamed-design.md).
//
// RunnerHandler.Handle runs on the connection's receive loop, and that loop is
// also what delivers the body stream's frames: reading the body there would
// wait for frames the loop can no longer deliver. So a message that names a
// body is finished on a goroutine, and the connection's later runner messages
// wait behind it in arrival order (B7). Teardown waits for that goroutine
// before the registry forgets the connection (B11).

// runnerBodyMax bounds every body the server reads from a runner (B8).
const runnerBodyMax = 1 << 20

// defaultRunnerBodyTimeout is how long a hello or RunnerConfig body may take
// from the message that names it (B8).
const defaultRunnerBodyTimeout = 10 * time.Second

var errRunnerBodyTooLarge = fmt.Errorf("body exceeds %d bytes", runnerBodyMax)

// runnerConnQueue is one connection's order. busy: a body is being read or the
// queue behind it drained; closed: the connection is going away, so nothing
// more is served.
type runnerConnQueue struct {
	busy    bool
	closed  bool
	pending [][]byte
	cancel  context.CancelFunc
	done    chan struct{}
}

type runnerQueues struct {
	mu sync.Mutex
	m  map[objproto.ConnectionID]*runnerConnQueue
}

// Handle decodes one runner message and serves it, unless an earlier message
// of the same connection is still waiting for its body: then it waits too.
func (h *RunnerHandler) Handle(conn ConnHandle, payload []byte) {
	cid := conn.ConnectionID()
	h.queues.mu.Lock()
	if q := h.queues.m[cid]; q != nil && (q.busy || q.closed) {
		if !q.closed {
			q.pending = append(q.pending, append([]byte(nil), payload...))
		}
		h.queues.mu.Unlock()
		return
	}
	h.queues.mu.Unlock()
	h.handleNow(conn, payload)
}

// handleNow serves one message, or starts reading its body. It reports
// whether it started a body read, which leaves the connection busy.
func (h *RunnerHandler) handleNow(conn ConnHandle, payload []byte) bool {
	var msg protocol.RunnerMessage
	if err := msg.DecodeExact(payload); err != nil {
		slog.Error("RunnerHandler: failed to decode RunnerMessage", "error", err)
		if len(payload) > 0 && protocol.RunnerMessageType(payload[0]) == protocol.RunnerMessageType_AuthorizeDataPlaneResponse &&
			h.OnAuthorizeDataPlaneUndecodable != nil {
			h.OnAuthorizeDataPlaneUndecodable(conn, err)
		}
		return false
	}
	if id, timeout, ok := h.bodyOf(&msg); ok {
		if msg.Kind == protocol.RunnerMessageType_HoldTasksAckStreamed && h.OnHoldTasksAckPending != nil {
			// The ack itself has arrived; only its ids are still on the way.
			// Said now, so the hold sequence waits for the body (B12).
			h.OnHoldTasksAckPending(identityOfConn(h.Registry, conn.ConnectionID()).Hex())
		}
		return h.startBody(conn, &msg, id, timeout)
	}
	h.router().Serve(conn, &msg)
	return false
}

// bodyOf names the stream a message's body is on, and how long it may take.
func (h *RunnerHandler) bodyOf(msg *protocol.RunnerMessage) (uint64, time.Duration, bool) {
	switch msg.Kind {
	case protocol.RunnerMessageType_Hello:
		if hl := msg.Hello(); hl != nil && hl.BodyStreamed() {
			if id := hl.BodyStreamId(); id != nil {
				return *id, durationOr(h.HelloBodyTimeout, defaultRunnerBodyTimeout), true
			}
		}
	case protocol.RunnerMessageType_RunnerConfig:
		if rc := msg.RunnerConfig(); rc != nil && rc.RootsStreamed() {
			if id := rc.RootsStreamId(); id != nil {
				return *id, durationOr(h.ConfigBodyTimeout, defaultRunnerBodyTimeout), true
			}
		}
	case protocol.RunnerMessageType_HoldTasksAckStreamed:
		if a := msg.HoldTasksAckStreamed(); a != nil {
			return a.TasksStreamId, durationOr(h.AckBodyTimeout, defaultHoldAckTimeout), true
		}
	}
	return 0, 0, false
}

func durationOr(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// startBody marks the connection busy and reads msg's body on a goroutine,
// then serves msg and drains what queued behind it. false: the connection is
// closing and nothing was started.
func (h *RunnerHandler) startBody(conn ConnHandle, msg *protocol.RunnerMessage, streamID uint64, timeout time.Duration) bool {
	cid := conn.ConnectionID()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	done := make(chan struct{})
	h.queues.mu.Lock()
	if h.queues.m == nil {
		h.queues.m = make(map[objproto.ConnectionID]*runnerConnQueue)
	}
	q := h.queues.m[cid]
	if q == nil {
		q = &runnerConnQueue{}
		h.queues.m[cid] = q
	}
	if q.closed {
		h.queues.mu.Unlock()
		cancel()
		return false
	}
	q.busy, q.cancel, q.done = true, cancel, done
	h.queues.mu.Unlock()

	go func() {
		defer close(done)
		body, err := readRunnerBody(ctx, conn, streamID, runnerBodyMax)
		cancel()
		h.queues.mu.Lock()
		closed := q.closed
		h.queues.mu.Unlock()
		if closed {
			return // teardown began: nothing more is served (B11)
		}
		h.finishBody(conn, msg, body, err)
		h.drain(conn, q)
	}()
	return true
}

// drain serves what queued behind a body, in order, until the queue is empty,
// the connection closes, or a queued message starts a body of its own.
func (h *RunnerHandler) drain(conn ConnHandle, q *runnerConnQueue) {
	for {
		h.queues.mu.Lock()
		if q.closed {
			h.queues.mu.Unlock()
			return
		}
		if len(q.pending) == 0 {
			q.busy = false
			h.queues.mu.Unlock()
			return
		}
		next := q.pending[0]
		q.pending = q.pending[1:]
		h.queues.mu.Unlock()
		if h.handleNow(conn, next) {
			return // a new body read owns the queue now
		}
	}
}

// finishBody completes msg with its body and serves it, or acts on the
// failure according to what the connection already holds (B8).
func (h *RunnerHandler) finishBody(conn ConnHandle, msg *protocol.RunnerMessage, body []byte, err error) {
	cid := conn.ConnectionID()
	switch msg.Kind {
	case protocol.RunnerMessageType_Hello:
		var b protocol.RunnerHelloBody
		if err == nil {
			err = b.DecodeExact(body)
		}
		if err != nil {
			// Nothing is registered yet: the runner retries on a new connection.
			slog.Warn("RunnerHandler: hello body not received; dropping the connection", "runner", cid, "err", err)
			if h.KickConn != nil {
				h.KickConn(cid)
			}
			return
		}
		merged := mergeHelloBody(*msg.Hello(), b)
		var m protocol.RunnerMessage
		m.Kind = protocol.RunnerMessageType_Hello
		m.SetHello(merged)
		h.router().Serve(conn, &m)

	case protocol.RunnerMessageType_RunnerConfig:
		var b protocol.RootsBody
		if err == nil {
			err = b.DecodeExact(body)
		}
		if err != nil {
			// The connection keeps what it registered; the reread's failure
			// shows where a roots-file error does, and the next one applies.
			slog.Warn("RunnerHandler: RunnerConfig roots not received; keeping the runner's roots", "runner", cid, "err", err)
			entry, ok := h.Registry.SetRootsFileError(cid, "roots reread not received: "+err.Error())
			if !ok {
				return
			}
			if h.OnRunnerUpdated != nil {
				h.OnRunnerUpdated(entry)
			}
			if h.OnChange != nil {
				h.OnChange()
			}
			return
		}
		rc := *msg.RunnerConfig()
		rc.SetAllowedRoots(b.AllowedRoots)
		rc.SetRootModes(b.RootModes)
		rc.SetRootsStreamed(false)
		var m protocol.RunnerMessage
		m.Kind = protocol.RunnerMessageType_RunnerConfig
		m.SetRunnerConfig(rc)
		h.router().Serve(conn, &m)

	case protocol.RunnerMessageType_HoldTasksAckStreamed:
		var l protocol.TaskIDList
		if err == nil {
			err = l.DecodeExact(body)
		}
		if err != nil {
			// No ack is delivered: the hold sequence's extension runs out and
			// this runner's tasks are not held (B8).
			slog.Warn("RunnerHandler: hold ack ids not received", "runner", cid, "err", err)
			return
		}
		var ack protocol.HoldTasksAck
		ack.HoldId = msg.HoldTasksAckStreamed().HoldId
		ack.SetTasks(l.Tasks)
		var m protocol.RunnerMessage
		m.Kind = protocol.RunnerMessageType_HoldTasksAck
		m.SetHoldTasksAck(ack)
		h.router().Serve(conn, &m)
	}
}

// mergeHelloBody puts a streamed body's lists into the hello that named it.
// The body's held report, hold id included, replaces the inline one.
func mergeHelloBody(hl protocol.RunnerHello, b protocol.RunnerHelloBody) protocol.RunnerHello {
	hl.SetAllowedRoots(b.AllowedRoots)
	hl.SetAgentProfiles(b.AgentProfiles)
	hl.Held = b.Held
	hl.SetRootModesPresent(len(b.AllowedRoots) > 0)
	if len(b.AllowedRoots) > 0 {
		hl.SetRootModes(b.RootModes)
	}
	hl.SetBodyStreamed(false)
	return hl
}

// ConnectionClosing stops serving cid's runner messages and waits for a body
// read in flight, so a registration it would finish happens before the
// registry forgets the connection, or not at all (B11). handleConnection calls
// it before registry.Remove.
func (h *RunnerHandler) ConnectionClosing(cid objproto.ConnectionID) {
	h.queues.mu.Lock()
	q := h.queues.m[cid]
	if q == nil {
		h.queues.mu.Unlock()
		return
	}
	q.closed = true
	q.pending = nil
	cancel, done := q.cancel, q.done
	h.queues.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
	// Only now: until the read in flight has returned, its drain may still
	// reach startBody, which must find this closed queue and refuse rather
	// than find none and start a read of its own.
	h.queues.mu.Lock()
	if h.queues.m[cid] == q {
		delete(h.queues.m, cid)
	}
	h.queues.mu.Unlock()
}

// readRunnerBody reads a runner-written stream to EOF, within ctx and max.
// The stream may not be visible yet when the message naming it arrives.
func readRunnerBody(ctx context.Context, conn ConnHandle, streamID uint64, max int) ([]byte, error) {
	if streamID == 0 {
		return nil, errors.New("body stream id is 0")
	}
	sid := trsf.StreamID(streamID)
	st := conn.GetReceiveStream(sid)
	for st == nil {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("body stream %d never appeared: %w", sid, ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
		st = conn.GetReceiveStream(sid)
	}
	var raw []byte
	for {
		data, eof, err := st.ReadDirectContext(ctx, payloadReadChunk)
		if err != nil {
			st.Cancel()
			return nil, fmt.Errorf("body stream %d: %w", sid, err)
		}
		raw = append(raw, data...)
		if len(raw) > max {
			st.Cancel()
			return nil, errRunnerBodyTooLarge
		}
		if eof {
			return raw, nil
		}
	}
}
