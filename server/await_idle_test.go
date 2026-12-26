package server

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"strings"

	"github.com/on-keyday/agent-harness/agentboard"
	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/exec/frame"
	"github.com/on-keyday/objtrsf/objproto"
)

// --- SessionMux.lastOutput stamping ---

func TestSessionMux_LastOutputStampsOnOutputFramesOnly(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	runner := newFakeStream(t)
	mux := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, runner, NewRingBuffer(256), SessionHooks{})
	defer mux.Stop()

	if got := mux.LastOutputUnixNano(); got != 0 {
		t.Fatalf("lastOutput before any frame = %d, want 0", got)
	}

	// A Control frame must NOT stamp (it is plumbing, not PTY output).
	ctrl := makeWireFrame(byte(frame.FrameType_Control), []byte("resize"))
	runner.QueueRead(ctrl)
	waitFor(t, func() bool { return mux.RingBufferLen() == len(ctrl) })
	if got := mux.LastOutputUnixNano(); got != 0 {
		t.Fatalf("lastOutput after control frame = %d, want 0", got)
	}

	// A Stdout frame stamps.
	out := makeWireFrame(byte(frame.FrameType_Stdout), []byte("hello"))
	runner.QueueRead(out)
	waitFor(t, func() bool { return mux.LastOutputUnixNano() != 0 })
}

// --- ArmIdleWatcher semantics ---

func TestSessionMux_IdleWatcherFiresAfterQuiescence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	runner := newFakeStream(t)
	mux := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, runner, NewRingBuffer(256), SessionHooks{})
	defer mux.Stop()

	runner.QueueRead(makeWireFrame(byte(frame.FrameType_Stdout), []byte("boot")))
	waitFor(t, func() bool { return mux.LastOutputUnixNano() != 0 })

	var fired atomic.Int32
	var gotStopped atomic.Bool
	mux.ArmIdleWatcher(IdleWatchSpec{Signal: protocol.AwaitIdleSignal_Quiet, Threshold: 50 * time.Millisecond}, nil, func(f IdleFire) {
		gotStopped.Store(f.Stopped)
		if f.LastOutput == 0 {
			t.Error("fired with lastOutput=0")
		}
		fired.Add(1)
	})
	// Fire latency is bounded by threshold+idleWatchTick.
	waitForWithin(t, 2*time.Second, func() bool { return fired.Load() == 1 })
	if gotStopped.Load() {
		t.Fatal("fired with stopped=true, want idle edge")
	}
	// One-shot: no second fire.
	time.Sleep(2 * idleWatchTick)
	if n := fired.Load(); n != 1 {
		t.Fatalf("fired %d times, want exactly 1", n)
	}
}

func TestSessionMux_IdleWatcherFiresImmediatelyWhenAlreadyIdle(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	runner := newFakeStream(t)
	mux := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, runner, NewRingBuffer(256), SessionHooks{})
	defer mux.Stop()

	runner.QueueRead(makeWireFrame(byte(frame.FrameType_Stdout), []byte("x")))
	waitFor(t, func() bool { return mux.LastOutputUnixNano() != 0 })
	time.Sleep(60 * time.Millisecond) // put the session past the threshold

	fired := make(chan bool, 1)
	start := time.Now()
	mux.ArmIdleWatcher(IdleWatchSpec{Signal: protocol.AwaitIdleSignal_Quiet, Threshold: 50 * time.Millisecond}, nil, func(f IdleFire) {
		fired <- f.Stopped
	})
	select {
	case stopped := <-fired:
		if stopped {
			t.Fatal("stopped=true, want idle fire")
		}
		// The pre-tick check fires without waiting a full idleWatchTick.
		if e := time.Since(start); e > idleWatchTick/2 {
			t.Fatalf("already-idle arm took %v, want immediate", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watcher never fired")
	}
}

func TestSessionMux_IdleWatcherSessionStopped(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	runner := newFakeStream(t)
	mux := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, runner, NewRingBuffer(256), SessionHooks{})

	// No output ever (lastOutput==0): the watcher must wait, not fire.
	fired := make(chan bool, 1)
	mux.ArmIdleWatcher(IdleWatchSpec{Signal: protocol.AwaitIdleSignal_Quiet, Threshold: 10 * time.Millisecond}, nil, func(f IdleFire) {
		fired <- f.Stopped
	})
	select {
	case <-fired:
		t.Fatal("fired before any output and before Stop")
	case <-time.After(2 * idleWatchTick):
	}

	mux.Stop()
	select {
	case stopped := <-fired:
		if !stopped {
			t.Fatal("stopped=false, want session_stopped")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watcher never fired after Stop")
	}
}

// waitForWithin is waitFor with a caller-chosen deadline (watcher fire
// latency legitimately exceeds waitFor's fixed 1s: threshold+idleWatchTick).
func waitForWithin(t *testing.T, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("condition not met within %v", d)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// --- handleAwaitIdle wire behaviour ---

// awaitIdleViaHandle drives the full Handle path (cap gate included: the
// fakeConn has no principal so callerCaps resolves to operator/all) and
// returns the decoded response once exactly one message has been sent.
func awaitIdleViaHandle(t *testing.T, h *TaskHandler, conn *fakeConn, req protocol.AwaitIdleRequest) *protocol.AwaitIdleResponse {
	t.Helper()
	tcr := protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_AwaitIdle, RequestId: 7}}
	tcr.SetAwaitIdle(req)
	payload := tcr.MustAppend(nil)
	h.Handle(conn, payload)
	waitFor(t, func() bool { return len(conn.Sent()) == 1 })
	return decodeAwaitIdleResponse(t, conn.Sent()[0])
}

func decodeAwaitIdleResponse(t *testing.T, raw []byte) *protocol.AwaitIdleResponse {
	t.Helper()
	if len(raw) == 0 || raw[0] != byte(appwire.AppKind_TaskControl) {
		t.Fatalf("unexpected wire kind in %x", raw)
	}
	var resp protocol.TaskControlResponse
	if err := resp.DecodeExact(raw[1:]); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Kind != protocol.TaskControlKind_AwaitIdle {
		t.Fatalf("response kind = %v, want AwaitIdle", resp.Kind)
	}
	ai := resp.AwaitIdle()
	if ai == nil {
		t.Fatal("AwaitIdle variant is nil")
	}
	if resp.RequestId != 7 {
		t.Fatalf("request id = %d, want 7", resp.RequestId)
	}
	return ai
}

func TestHandleAwaitIdle_NotFound(t *testing.T) {
	h := &TaskHandler{Tasks: NewTaskStore(), Sessions: NewSessionRegistry()}
	recordOperator(h, objproto.ConnectionID{})
	conn := &fakeConn{}
	var tid protocol.TaskID
	tid.Id[0] = 0xAA
	resp := awaitIdleViaHandle(t, h, conn, protocol.AwaitIdleRequest{TaskId: tid})
	if resp.Status != protocol.AwaitIdleStatus_NotFound {
		t.Fatalf("status = %v, want NotFound", resp.Status)
	}
}

func TestHandleAwaitIdle_BadRequest_BoardWithoutTopic(t *testing.T) {
	h := &TaskHandler{Tasks: NewTaskStore(), Sessions: NewSessionRegistry()}
	recordOperator(h, objproto.ConnectionID{})
	conn := &fakeConn{}
	var tid protocol.TaskID
	req := protocol.AwaitIdleRequest{TaskId: tid, Sink: protocol.AwaitSink_Board}
	resp := awaitIdleViaHandle(t, h, conn, req)
	if resp.Status != protocol.AwaitIdleStatus_BadRequest {
		t.Fatalf("status = %v, want BadRequest", resp.Status)
	}
}

// TestHandleAwaitIdle_NotifySinkRequiresNotifyCap: the notify sink reaches
// the operator-notification egress, which the Notify RPC gates behind
// Capability_Notify — arriving via await_idle must not bypass that. await_idle
// itself is ungated now, so a caller holding NO capability at all gets
// permission_denied
// for sink=notify, while sink=reply on the same caller proceeds normally.
func TestHandleAwaitIdle_NotifySinkRequiresNotifyCap(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	runner := newFakeStream(t)
	reg := NewSessionRegistry()
	mux := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, runner, NewRingBuffer(256), SessionHooks{})
	defer mux.Stop()
	var target protocol.TaskID
	target.Id[0] = 0xEE
	reg.Add("ee000000000000000000000000000000", mux)

	h := newTestHandler(t)
	h.Sessions = reg

	// Confined agent principal holding nothing at all: await_idle needs no
	// capability, so `none` is the sharpest case for the notify-sink gate.
	pidHex := h.Tasks.Create("repo", "p", protocol.TaskKind_Oneshot,
		protocol.CallerOf(protocol.CallerKind_Agent), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_None, Scope: authority.Scope{Base: protocol.ScopeBase_Subtree, IDs: []string{"ee000000000000000000000000000000"}}},

		"")

	callerConn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9601-1")}
	h.recordIdentity(callerConn.ConnectionID(), h.connGenOf(callerConn.ConnectionID()), gate.TaskIdentity(hexToTaskID(t, pidHex), [32]byte{}))

	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_AwaitIdle, RequestId: 7}}
	nreq := protocol.AwaitIdleRequest{TaskId: target, Sink: protocol.AwaitSink_Notify}
	req.SetAwaitIdle(nreq)
	h.Handle(callerConn, encodeTaskControlRequest(t, req))
	waitFor(t, func() bool { return len(callerConn.Sent()) == 1 })
	resp := lastTaskControlResponse(t, callerConn)
	if resp.Kind != protocol.TaskControlKind_PermissionDenied {
		t.Fatalf("sink=notify without Notify cap: response kind = %v, want PermissionDenied", resp.Kind)
	}
	if pd := resp.PermissionDenied(); pd == nil || pd.RequiredCap != protocol.Capability_Notify {
		t.Fatalf("PermissionDenied.RequiredCap = %+v, want Capability_Notify", resp.PermissionDenied())
	}

	// Positive control: the SAME caller may still use sink=reply.
	runner.QueueRead(makeWireFrame(byte(frame.FrameType_Stdout), []byte("x")))
	waitFor(t, func() bool { return mux.LastOutputUnixNano() != 0 })
	req2 := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_AwaitIdle, RequestId: 8}}
	req2.SetAwaitIdle(protocol.AwaitIdleRequest{TaskId: target, ThresholdMs: 50, Sink: protocol.AwaitSink_Reply})
	h.Handle(callerConn, encodeTaskControlRequest(t, req2))
	waitForWithin(t, 3*time.Second, func() bool { return len(callerConn.Sent()) == 2 })
	resp2 := lastTaskControlResponse(t, callerConn)
	if resp2.Kind != protocol.TaskControlKind_AwaitIdle || resp2.AwaitIdle() == nil ||
		resp2.AwaitIdle().Status != protocol.AwaitIdleStatus_Fired {
		t.Fatalf("sink=reply with caps=none: got kind=%v, want AwaitIdle/Fired", resp2.Kind)
	}
}

func TestHandleAwaitIdle_NotifySinkArmsThenFires(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	runner := newFakeStream(t)
	reg := NewSessionRegistry()
	mux := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, runner, NewRingBuffer(256), SessionHooks{})
	defer mux.Stop()
	var tid protocol.TaskID
	tid.Id[0] = 0xCC
	reg.Add("cc000000000000000000000000000000", mux)

	var notified atomic.Int32
	var notifiedText, notifiedSource atomic.Value
	h := &TaskHandler{
		Tasks:    NewTaskStore(),
		Sessions: reg,
		OnNotify: func(source string, ev protocol.NotifyEvent) protocol.NotifyEvent {
			notifiedSource.Store(source)
			notifiedText.Store(string(ev.Text))
			notified.Add(1)
			return ev
		},
	}
	recordOperator(h, objproto.ConnectionID{})
	conn := &fakeConn{}

	runner.QueueRead(makeWireFrame(byte(frame.FrameType_Stdout), []byte("output")))
	waitFor(t, func() bool { return mux.LastOutputUnixNano() != 0 })

	req := protocol.AwaitIdleRequest{TaskId: tid, ThresholdMs: 50, Sink: protocol.AwaitSink_Notify}
	resp := awaitIdleViaHandle(t, h, conn, req)
	if resp.Status != protocol.AwaitIdleStatus_Armed {
		t.Fatalf("status = %v, want Armed (immediate reply)", resp.Status)
	}
	waitForWithin(t, 3*time.Second, func() bool { return notified.Load() == 1 })
	text, _ := notifiedText.Load().(string)
	if !strings.Contains(text, "idle") || !strings.Contains(text, "cc000000") {
		t.Fatalf("notify text = %q, want session short-id + idle wording", text)
	}
	// The source is the watched task, though the operator armed the watch.
	if src, _ := notifiedSource.Load().(string); src != "cc000000000000000000000000000000" {
		t.Fatalf("notify source = %q, want the watched task", src)
	}
}

func TestHandleAwaitIdle_BoardSinkPublishesOnFire(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	runner := newFakeStream(t)
	reg := NewSessionRegistry()
	mux := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, runner, NewRingBuffer(256), SessionHooks{})
	defer mux.Stop()
	var tid protocol.TaskID
	tid.Id[0] = 0xDD
	reg.Add("dd000000000000000000000000000000", mux)

	board := agentboard.New(agentboard.Config{RingN: 8, MaxTopics: 16, MaxPayload: 4096})
	defer board.Close()
	h := &TaskHandler{Tasks: NewTaskStore(), Sessions: reg, Board: board}
	recordOperator(h, objproto.ConnectionID{})
	conn := &fakeConn{}

	runner.QueueRead(makeWireFrame(byte(frame.FrameType_Stdout), []byte("output")))
	waitFor(t, func() bool { return mux.LastOutputUnixNano() != 0 })

	req := protocol.AwaitIdleRequest{TaskId: tid, ThresholdMs: 50, Sink: protocol.AwaitSink_Board}
	req.SetTopic([]byte("chat.deadbeef"))
	resp := awaitIdleViaHandle(t, h, conn, req)
	if resp.Status != protocol.AwaitIdleStatus_Armed {
		t.Fatalf("status = %v, want Armed (immediate reply)", resp.Status)
	}
	waitForWithin(t, 3*time.Second, func() bool {
		msgs, _ := board.ListRetained("chat.deadbeef")
		return len(msgs) == 1
	})
	msgs, _ := board.ListRetained("chat.deadbeef")
	payload := string(msgs[0].Payload)
	for _, want := range []string{`"kind":"session_idle"`, `"task":"dd000000000000000000000000000000"`, `"status":"fired"`} {
		if !strings.Contains(payload, want) {
			t.Fatalf("board payload = %q, missing %s", payload, want)
		}
	}
	// A server-originated publish has no agent behind it: the profile is
	// empty and the sender is identifiable by hostname alone.
	if msgs[0].FromHostname != "server" {
		t.Errorf("FromHostname = %q, want %q", msgs[0].FromHostname, "server")
	}
	if msgs[0].FromAgentProfile != "" {
		t.Errorf("FromAgentProfile = %q, want empty (not attributed)", msgs[0].FromAgentProfile)
	}
}

func TestHandleAwaitIdle_ReplyLongPollFires(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	runner := newFakeStream(t)
	reg := NewSessionRegistry()
	mux := NewSessionMux(ctx, "task", protocol.TaskKind_Interactive, runner, NewRingBuffer(256), SessionHooks{})
	defer mux.Stop()
	var tid protocol.TaskID
	tid.Id[0] = 0xBB
	idHex := "bb000000000000000000000000000000"
	reg.Add(idHex, mux)

	h := &TaskHandler{Tasks: NewTaskStore(), Sessions: reg}
	recordOperator(h, objproto.ConnectionID{})
	conn := &fakeConn{}

	runner.QueueRead(makeWireFrame(byte(frame.FrameType_Stdout), []byte("turn output")))
	waitFor(t, func() bool { return mux.LastOutputUnixNano() != 0 })

	tcr := protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_AwaitIdle, RequestId: 7}}
	tcr.SetAwaitIdle(protocol.AwaitIdleRequest{TaskId: tid, ThresholdMs: 50, Sink: protocol.AwaitSink_Reply})
	h.Handle(conn, tcr.MustAppend(nil))

	// Long-poll: the response arrives only after the quiescence edge.
	waitForWithin(t, 3*time.Second, func() bool { return len(conn.Sent()) == 1 })
	resp := decodeAwaitIdleResponse(t, conn.Sent()[0])
	if resp.Status != protocol.AwaitIdleStatus_Fired {
		t.Fatalf("status = %v, want Fired", resp.Status)
	}
	if resp.LastOutputAt == 0 {
		t.Fatal("LastOutputAt = 0, want stamped")
	}
}
