package server

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/trsf"
)

// gatedRecv serves its data once release is closed, then EOF. A read that is
// still waiting returns when its ctx ends, as trsf's does.
type gatedRecv struct {
	trsf.ReceiveStream
	data    []byte
	release chan struct{}

	mu        sync.Mutex
	served    bool
	cancelled bool
	ctxEnded  bool
}

func newGatedRecv(data []byte) *gatedRecv {
	return &gatedRecv{data: data, release: make(chan struct{})}
}

func (g *gatedRecv) ReadDirectContext(ctx context.Context, _ uint64) ([]byte, bool, error) {
	select {
	case <-g.release:
	case <-ctx.Done():
		g.mu.Lock()
		g.ctxEnded = true
		g.mu.Unlock()
		return nil, false, ctx.Err()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.served {
		return nil, true, nil
	}
	g.served = true
	return g.data, false, nil
}

func (g *gatedRecv) Cancel() {
	g.mu.Lock()
	g.cancelled = true
	g.mu.Unlock()
}

func (g *gatedRecv) wasCtxEnded() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.ctxEnded
}

// bodyRig is a RunnerHandler over the real registry, with KickConn and the
// held-report callback recorded.
type bodyRig struct {
	h       *TaskHandler
	rh      *RunnerHandler
	conn    *fakeConn
	mu      sync.Mutex
	kicked  []objproto.ConnectionID
	reports []protocol.HeldTasksReport
}

func newBodyRig(t *testing.T) *bodyRig {
	t.Helper()
	h := newTestHandler(t)
	r := &bodyRig{h: h, conn: &fakeConn{id: buildTestCID("ws:127.0.0.1:8539-92"),
		recvByID: map[trsf.StreamID]trsf.ReceiveStream{}}}
	r.rh = &RunnerHandler{Registry: h.Registry, Tasks: h.Tasks, Now: time.Now, Facts: gateFacts{h},
		KickConn: func(cid objproto.ConnectionID) {
			r.mu.Lock()
			r.kicked = append(r.kicked, cid)
			r.mu.Unlock()
		},
		OnHeldTasksReported: func(_ protocol.RunnerID, rep protocol.HeldTasksReport) ReadoptResult {
			r.mu.Lock()
			r.reports = append(r.reports, rep)
			r.mu.Unlock()
			return ReadoptResult{}
		}}
	return r
}

func (r *bodyRig) kicks() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.kicked)
}

// streamedHello is a hello whose lists are in a RunnerHelloBody on stream id,
// and that body's bytes.
func streamedHello(t *testing.T, id uint64, paths []string, held int) (*protocol.RunnerMessage, []byte) {
	t.Helper()
	var hl protocol.RunnerHello
	hl.Version = 1
	hl.RunnerId.Id[0] = 0x92
	hl.MaxTasks = 4
	hl.SetBodyStreamed(true)
	hl.SetBodiesV2(true)
	hl.SetBodyStreamId(id)
	m := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_Hello}
	m.SetHello(hl)

	var b protocol.RunnerHelloBody
	roots := make([]protocol.AllowedRoot, len(paths))
	modes := make([]protocol.TaskWorkMode, len(paths))
	for i, p := range paths {
		roots[i].SetPath([]byte(p))
		modes[i] = workMode(false, true)
	}
	b.SetAllowedRoots(roots)
	b.SetRootModes(modes)
	b.Held.HoldId.Id[0] = 0x77
	tasks := make([]protocol.HeldTask, held)
	for i := range tasks {
		tasks[i].TaskId.Id[0] = byte(i + 1)
	}
	b.Held.SetTasks(tasks)
	body, err := b.Append(nil)
	if err != nil {
		t.Fatal(err)
	}
	return m, body
}

// Bodies-streamed spec B2, B7: the hello registers only once its body is read,
// and a message the runner sent after it is served after the registration.
func TestStreamedHelloRegistersAfterTheBody(t *testing.T) {
	r := newBodyRig(t)
	m, body := streamedHello(t, 5, []string{"/w/a", "/w/b"}, 0)
	st := newGatedRecv(body)
	r.conn.recvByID[5] = st

	r.rh.Handle(r.conn, encodeRunnerMessage(t, m))
	r.rh.Handle(r.conn, encodeRunnerMessage(t, runnerConfigMsg([]string{"/w/c"}, []protocol.TaskWorkMode{workMode(false, true)}, 4, "")))

	time.Sleep(30 * time.Millisecond)
	if _, ok := r.h.Registry.Get(r.conn.id); ok {
		t.Fatal("registered before the body was read")
	}
	close(st.release)
	waitFor(t, func() bool {
		e, ok := r.h.Registry.Get(r.conn.id)
		return ok && len(e.AllowedRoots) == 1 && e.AllowedRoots[0] == "/w/c"
	})
}

// B8: a hello body over 1 MiB ends the connection, with nothing registered.
func TestStreamedHelloBodyTooLargeKicks(t *testing.T) {
	r := newBodyRig(t)
	m, _ := streamedHello(t, 6, []string{"/w/a"}, 0)
	st := newGatedRecv(make([]byte, 1<<20+1))
	close(st.release)
	r.conn.recvByID[6] = st
	r.rh.Handle(r.conn, encodeRunnerMessage(t, m))
	waitFor(t, func() bool { return r.kicks() == 1 })
	if _, ok := r.h.Registry.Get(r.conn.id); ok {
		t.Fatal("registered despite an oversized body")
	}
}

// B8: a hello body that never completes ends the connection after its time.
func TestStreamedHelloBodyTimeoutKicks(t *testing.T) {
	r := newBodyRig(t)
	r.rh.HelloBodyTimeout = 50 * time.Millisecond
	m, body := streamedHello(t, 7, []string{"/w/a"}, 0)
	r.conn.recvByID[7] = newGatedRecv(body) // never released
	r.rh.Handle(r.conn, encodeRunnerMessage(t, m))
	waitFor(t, func() bool { return r.kicks() == 1 })
	if _, ok := r.h.Registry.Get(r.conn.id); ok {
		t.Fatal("registered despite a body that never completed")
	}
}

// B11: teardown during a body read cancels it, waits for it, and leaves
// nothing registered, even if the body then completes.
func TestConnectionClosingDuringBodyRegistersNothing(t *testing.T) {
	r := newBodyRig(t)
	m, body := streamedHello(t, 8, []string{"/w/a"}, 1)
	st := newGatedRecv(body)
	r.conn.recvByID[8] = st
	r.rh.Handle(r.conn, encodeRunnerMessage(t, m))

	closed := make(chan struct{})
	go func() {
		r.rh.ConnectionClosing(r.conn.id)
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("ConnectionClosing did not return")
	}
	if !st.wasCtxEnded() {
		t.Fatal("the read's context was not cancelled")
	}
	close(st.release)
	time.Sleep(30 * time.Millisecond)
	if _, ok := r.h.Registry.Get(r.conn.id); ok {
		t.Fatal("registered after teardown")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.reports) != 0 {
		t.Fatalf("held report reconciled after teardown: %d", len(r.reports))
	}
}

// B2: the held report re-adoption sees is the body's, hold id included.
func TestStreamedHelloCarriesTheHeldReport(t *testing.T) {
	r := newBodyRig(t)
	m, body := streamedHello(t, 9, []string{"/w/a"}, 2)
	st := newGatedRecv(body)
	close(st.release)
	r.conn.recvByID[9] = st
	r.rh.Handle(r.conn, encodeRunnerMessage(t, m))
	waitFor(t, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return len(r.reports) == 1
	})
	r.mu.Lock()
	rep := r.reports[0]
	r.mu.Unlock()
	if rep.HoldId.Id[0] != 0x77 || len(rep.Tasks) != 2 || rep.Tasks[1].TaskId.Id[0] != 2 {
		t.Fatalf("report %+v, want the body's", rep)
	}
}
