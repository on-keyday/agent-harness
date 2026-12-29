package server

import (
	"encoding/hex"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// limitFixture is a handler with one runner on /r and an agent P (created by
// the operator, holding delegHeld) carrying the given limits, plus n children
// of P already in the store. It returns P, its connection id, the runner's
// stream and the children.
func limitFixture(t *testing.T, depth, max protocol.SpawnLimit, n int) (h *TaskHandler, p string, cid objproto.ConnectionID, runner *fakeBidiStream, kids []string) {
	t.Helper()
	h = newTestHandler(t)
	runner = openRunner(t, h)
	p = h.Tasks.Create("/r", "p", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: delegHeld, SpawnDepth: depth, MaxDescendants: max}, "")
	for i := 0; i < n; i++ {
		k := h.Tasks.Create("/r", "k", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent), hexToTaskID(t, p), "",
			protocol.RunnerSelector{}, nil, authority.Grant{}, "")
		h.Tasks.Assign(k, testRunnerID("R"), RunnerHost{}, "/wt/k", nil, false)
		h.Tasks.Finish(k, 0, nil)
		kids = append(kids, k)
	}
	return h, p, bindPrincipal(t, h, p), runner, kids
}

// rearmRunner gives openRunner's runner a fresh stream for the next open that
// starts a session; openRunner arms one.
func rearmRunner(t *testing.T, h *TaskHandler) {
	t.Helper()
	e, ok := h.Registry.Get(tcid("R"))
	if !ok {
		t.Fatal("runner R is not registered")
	}
	e.Conn.(*fakeConn).nextBidi = newFakeStream(t)
}

// agentOpen is a detached open by the agent on cid.
func agentOpen(h *TaskHandler, cid objproto.ConnectionID, req *protocol.OpenInteractiveRequest) protocol.OpenInteractiveResponse {
	resp, _ := h.handleOpenInteractive(pOf(h, cid), heldOf(h, cid, delegHeld), nil, req, protocol.CallerOf(protocol.CallerKind_Agent), "")
	return resp
}

const ownFullText = "your own descendant limit is reached (1/1); resume an existing task, or ask the operator to prune or raise the limit"

// Review Focus 4: a refused open leaves no task row and sends the runner
// nothing.
func TestOpenInteractiveRefusedLeavesNoTask(t *testing.T) {
	h, _, cid, runner, _ := limitFixture(t, authority.Unbounded(), authority.LimitOf(1), 1)
	before := len(h.Tasks.List(0))
	resp, _ := h.handleOpenInteractive(pOf(h, cid), heldOf(h, cid, delegHeld), nil, detachedOpen(0, 0), protocol.CallerOf(protocol.CallerKind_Agent), "")
	if resp.Status != protocol.OpenInteractiveStatus_SpawnLimit || string(resp.ErrorMsg) != ownFullText {
		t.Fatalf("status %v msg %q, want spawn_limit %q", resp.Status, resp.ErrorMsg, ownFullText)
	}
	if len(h.Tasks.List(0)) != before {
		t.Error("a refused open added a row")
	}
	runner.writeMu.Lock()
	n := len(runner.written)
	runner.writeMu.Unlock()
	if n != 0 {
		t.Errorf("the runner was sent %d bytes for a refused open", n)
	}
}

func TestSpawnWritesChildLimits(t *testing.T) {
	h, _, cid, _, _ := limitFixture(t, authority.LimitOf(3), authority.Unbounded(), 0)
	req := openReq(delegReq{})
	req.Grant.PutSpawnDepth(authority.LimitOf(5))
	req.Grant.PutMaxDescendants(authority.LimitOf(4))
	resp := agentOpen(h, cid, req)
	if resp.Status != protocol.OpenInteractiveStatus_Ok {
		t.Fatalf("open with limits: %v %s", resp.Status, resp.ErrorMsg)
	}
	e := entryOf(t, h, resp.TaskId)
	if !sameSpawnLimit(e.SpawnDepth, authority.LimitOf(2)) || !sameSpawnLimit(e.MaxDescendants, authority.LimitOf(4)) {
		t.Errorf("requested 5/4 under depth 3: got %s/%s, want 2/4",
			authority.LimitLabel(e.SpawnDepth), authority.LimitLabel(e.MaxDescendants))
	}
	rearmRunner(t, h)
	oresp := agentOpen(h, cid, detachedOpen(0, 0))
	if oresp.Status != protocol.OpenInteractiveStatus_Ok {
		t.Fatalf("open: %v %s", oresp.Status, oresp.ErrorMsg)
	}
	e = entryOf(t, h, oresp.TaskId)
	if !sameSpawnLimit(e.SpawnDepth, authority.LimitOf(2)) || e.MaxDescendants.Limited() {
		t.Errorf("omitted under depth 3: got %s/%s, want 2/unbounded",
			authority.LimitLabel(e.SpawnDepth), authority.LimitLabel(e.MaxDescendants))
	}
}

// D9: a resume adds no record and is not checked; a re-granting resume
// writes the depth as a creation would.
func TestResumeNotCheckedAndRegrants(t *testing.T) {
	h, p, cid, _, kids := limitFixture(t, authority.LimitOf(3), authority.LimitOf(1), 1)
	req := openReq(delegReq{})
	req.ResumeTaskId = hexToTaskID(t, kids[0])
	req.Grant.PutSpawnDepth(authority.LimitOf(5))
	resp := agentOpen(h, cid, req)
	if resp.Status != protocol.OpenInteractiveStatus_Ok {
		t.Fatalf("resume under a full parent: %v %s", resp.Status, resp.ErrorMsg)
	}
	if n := h.Tasks.DescendantCounts()[p]; n != 1 {
		t.Errorf("a resume changed the count to %d", n)
	}
	if e := entryOf(t, h, resp.TaskId); !sameSpawnLimit(e.SpawnDepth, authority.LimitOf(2)) {
		t.Errorf("re-granted depth = %s, want 2", authority.LimitLabel(e.SpawnDepth))
	}
}

func TestExactResumeRefusesLimitBits(t *testing.T) {
	for _, c := range []struct {
		flag string
		set  func(*protocol.OpenInteractiveRequest)
	}{
		{"--spawn-depth", func(r *protocol.OpenInteractiveRequest) { r.Grant.PutSpawnDepth(authority.Unbounded()) }},
		{"--max-descendants", func(r *protocol.OpenInteractiveRequest) { r.Grant.PutMaxDescendants(authority.Unbounded()) }},
	} {
		h, _, cid, _, kids := limitFixture(t, authority.Unbounded(), authority.Unbounded(), 1)
		req := openReq(delegReq{})
		req.ResumeTaskId = hexToTaskID(t, kids[0])
		req.SetResumeExact(true)
		c.set(req)
		resp := agentOpen(h, cid, req)
		if resp.Status != protocol.OpenInteractiveStatus_ResumeExactMismatch || !strings.Contains(string(resp.ErrorMsg), c.flag) {
			t.Errorf("%s: status %v msg %q, want resume_exact_mismatch naming it", c.flag, resp.Status, resp.ErrorMsg)
		}
	}
}

func TestListCarriesDescendants(t *testing.T) {
	h, p, _, _, _ := limitFixture(t, authority.Unbounded(), authority.LimitOf(5), 2)
	conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9970-1"), nextSendStreamID: 10}
	recordOperator(h, conn.ConnectionID())
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_List}}
	req.SetList(defaultListQuery())
	h.Handle(conn, encodeTaskControlRequest(t, req))
	if len(conn.sendStreams) != 1 {
		t.Fatalf("expected 1 send stream, got %d", len(conn.sendStreams))
	}
	body := decodeListBody(t, conn.sendStreams[0].bytes)
	for _, ti := range body.Tasks {
		if hex.EncodeToString(ti.Id.Id[:]) != p {
			continue
		}
		if ti.Descendants != 2 || !sameSpawnLimit(ti.MaxDescendants, authority.LimitOf(5)) {
			t.Errorf("P's row: descendants %d max %s, want 2 and 5", ti.Descendants, authority.LimitLabel(ti.MaxDescendants))
		}
		return
	}
	t.Fatal("P not listed")
}

// An agent resuming a task re-grants its descendant limit only downward: the
// limit it would otherwise widen may be the very one bounding it. A is ended
// and holds max_descendants=1; its child R (spawn, resume, scope naming A) is
// refused a spawn, resumes A asking for unbounded, and must still be refused.
func TestResumeRegrantCannotWidenAncestorLimit(t *testing.T) {
	h := newTestHandler(t)
	openRunner(t, h)
	a := h.Tasks.Create("/r", "a", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{MaxDescendants: authority.LimitOf(1)}, "")
	h.Tasks.Assign(a, testRunnerID("R"), RunnerHost{}, "/wt/a", nil, false)
	h.Tasks.Finish(a, 0, nil)
	r := h.Tasks.Create("/r", "r", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent), hexToTaskID(t, a), "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: delegHeld, Scope: authority.Scope{IDs: []string{a}}}, "")
	cid := bindPrincipal(t, h, r)

	if resp := agentOpen(h, cid, openReq(delegReq{})); resp.Status != protocol.OpenInteractiveStatus_SpawnLimit {
		t.Fatalf("spawn under a full A: %v, want spawn_limit", resp.Status)
	}
	req := openReq(delegReq{})
	req.ResumeTaskId = hexToTaskID(t, a)
	req.Grant.PutMaxDescendants(authority.Unbounded())
	if resp := agentOpen(h, cid, req); resp.Status != protocol.OpenInteractiveStatus_Ok {
		t.Fatalf("resume of A: %v %s", resp.Status, resp.ErrorMsg)
	}
	if e, _ := h.Tasks.Get(a); !sameSpawnLimit(e.MaxDescendants, authority.LimitOf(1)) {
		t.Errorf("an agent's resume widened A's limit to %s", authority.LimitLabel(e.MaxDescendants))
	}
	if resp := agentOpen(h, cid, openReq(delegReq{})); resp.Status != protocol.OpenInteractiveStatus_SpawnLimit {
		t.Errorf("spawn after the resume: %v, want spawn_limit", resp.Status)
	}
}

// The same re-grant onto a task BELOW the resumer is written as asked: each
// ancestor's limit is checked on every creation, so what D is given cannot
// widen the one bounding R. D is ended and holds max_descendants=1; its parent
// R resumes it asking for unbounded and D then holds unbounded. (It used to be
// held to min(asked, 1), so an agent could not raise a descendant's limit.)
func TestResumeRegrantMayWidenADescendantsLimit(t *testing.T) {
	h := newTestHandler(t)
	openRunner(t, h)
	r := h.Tasks.Create("/r", "r", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: delegHeld, MaxDescendants: authority.LimitOf(3)}, "")
	d := h.Tasks.Create("/r", "d", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent), hexToTaskID(t, r), "",
		protocol.RunnerSelector{}, nil, authority.Grant{MaxDescendants: authority.LimitOf(1)}, "")
	h.Tasks.Assign(d, testRunnerID("R"), RunnerHost{}, "/wt/d", nil, false)
	h.Tasks.Finish(d, 0, nil)
	cid := bindPrincipal(t, h, r)
	req := openReq(delegReq{})
	req.ResumeTaskId = hexToTaskID(t, d)
	req.Grant.PutMaxDescendants(authority.Unbounded())
	if resp := agentOpen(h, cid, req); resp.Status != protocol.OpenInteractiveStatus_Ok {
		t.Fatalf("resume of D: %v %s", resp.Status, resp.ErrorMsg)
	}
	if e, _ := h.Tasks.Get(d); e.MaxDescendants.Limited() {
		t.Errorf("D's limit is %s, want unbounded: the parent's re-grant was held to the old value", authority.LimitLabel(e.MaxDescendants))
	}
	// R's own limit still bounds the whole subtree, D's new one notwithstanding.
	if e, _ := h.Tasks.Get(r); !sameSpawnLimit(e.MaxDescendants, authority.LimitOf(3)) {
		t.Errorf("R's own limit changed to %s", authority.LimitLabel(e.MaxDescendants))
	}
}

// A creation the limits refuse is refused before runner resolution: a full
// or depth-0 agent hears spawn_limit, not no_runner or a runner picker.
func TestSpawnLimitBeforeRunnerResolution(t *testing.T) {
	h := newTestHandler(t) // no runner registered
	p := h.Tasks.Create("/r", "p", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: delegHeld, SpawnDepth: authority.LimitOf(0)}, "")
	cid := bindPrincipal(t, h, p)
	if resp, _ := h.handleOpenInteractive(pOf(h, cid), heldOf(h, cid, delegHeld), nil, detachedOpen(0, 0), protocol.CallerOf(protocol.CallerKind_Agent), ""); resp.Status != protocol.OpenInteractiveStatus_SpawnLimit {
		t.Errorf("open: %v, want spawn_limit", resp.Status)
	}
}

// Through the handler, generation by generation: operator→A(3)→B→C→D, and D
// may create nothing.
func TestHandlerDepthChain(t *testing.T) {
	h := newTestHandler(t)
	openRunner(t, h)
	cur := h.Tasks.Create("/r", "a", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: delegHeld, DelegateCaps: delegHeld, SpawnDepth: authority.LimitOf(3)}, "")
	for gen, want := range []uint32{2, 1, 0} {
		cid := bindPrincipal(t, h, cur)
		rearmRunner(t, h)
		resp := agentOpen(h, cid, openReq(delegReq{caps: delegHeld, dcaps: delegHeld}.named()))
		if resp.Status != protocol.OpenInteractiveStatus_Ok {
			t.Fatalf("generation %d: %v %s", gen+1, resp.Status, resp.ErrorMsg)
		}
		e := entryOf(t, h, resp.TaskId)
		if !sameSpawnLimit(e.SpawnDepth, authority.LimitOf(want)) {
			t.Fatalf("generation %d depth %s, want %d", gen+1, authority.LimitLabel(e.SpawnDepth), want)
		}
		cur = e.ID
	}
	cid := bindPrincipal(t, h, cur)
	if resp := agentOpen(h, cid, openReq(delegReq{})); resp.Status != protocol.OpenInteractiveStatus_SpawnLimit {
		t.Errorf("D at depth 0: %v, want spawn_limit", resp.Status)
	}
}
