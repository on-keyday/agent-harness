package server

import (
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// runner roots add / set / rm, runner max-tasks and runner
// file-and-forward-routes — gated on runner_edit by
// authority.CentralCap
// (docs/superpowers/specs/2026-12-24-runner-roots-remote-edit-design.md §5,
// §6). The server hands the operation to the runner, which changes its own
// roots file; nothing about the file is decided here.

const defaultRootsEditWait = 10 * time.Second

// rootsEditPending is the edits sent to runners and not answered yet, by
// request id. An answer is taken only from the connection its request was put
// on. The zero value is ready.
type rootsEditPending struct {
	mu   sync.Mutex
	seq  uint32
	sent map[uint32]rootsEditWaiter
}

type rootsEditWaiter struct {
	conn objproto.ConnectionID
	ch   chan protocol.RootsEditResult // buffered: 1
}

func (p *rootsEditPending) register(conn objproto.ConnectionID) (uint32, <-chan protocol.RootsEditResult) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seq++
	if p.sent == nil {
		p.sent = map[uint32]rootsEditWaiter{}
	}
	w := rootsEditWaiter{conn: conn, ch: make(chan protocol.RootsEditResult, 1)}
	p.sent[p.seq] = w
	return p.seq, w.ch
}

func (p *rootsEditPending) forget(id uint32) {
	p.mu.Lock()
	delete(p.sent, id)
	p.mu.Unlock()
}

func (p *rootsEditPending) awaits(conn objproto.ConnectionID, id uint32) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	w, ok := p.sent[id]
	return ok && w.conn == conn
}

func (p *rootsEditPending) deliver(id uint32, res protocol.RootsEditResult) {
	p.mu.Lock()
	w, ok := p.sent[id]
	delete(p.sent, id)
	p.mu.Unlock()
	if ok {
		w.ch <- res
	}
}

// rootsEdited takes a runner's answer; the runner route has checked that this
// connection was asked.
func (h *TaskHandler) rootsEdited(v protocol.RootsEdited) {
	h.rootsEdits.deliver(v.RequestId, v.Result)
}

// runnerNamed is the one connected runner in reach that name names: 8-32 hex
// of its identity, or the label of its key when one key in reach has it. Both
// are one search, so a label spelled like another runner's id is ambiguous
// rather than preferred.
func (h *TaskHandler) runnerNamed(reach gate.RunnerReach, name string) (RunnerEntry, protocol.RootsEditStatus) {
	runners := h.reachableRunners(reach)
	hit := map[protocol.RunnerID]RunnerEntry{}
	if p := strings.ToLower(name); len(p) >= 8 && len(p) <= 32 {
		for _, e := range runners {
			if strings.HasPrefix(e.Identity.Hex(), p) {
				hit[e.Identity] = e
			}
		}
	}
	if name != "" && h.RunnerKeys != nil {
		labelled := 0
		for _, k := range h.reachableRunnerKeys(reach) {
			if k.Label != name {
				continue
			}
			labelled++
			for _, e := range runners {
				if e.Key != nil && e.Key.Equal(k.Key) {
					hit[e.Identity] = e
				}
			}
		}
		if labelled > 1 && len(hit) > 0 {
			return RunnerEntry{}, protocol.RootsEditStatus_Ambiguous
		}
	}
	switch len(hit) {
	case 0:
		return RunnerEntry{}, protocol.RootsEditStatus_NotFound
	case 1:
		for _, e := range hit {
			return e, protocol.RootsEditStatus_Done
		}
	}
	return RunnerEntry{}, protocol.RootsEditStatus_Ambiguous
}

// handleRunnerRootsEdit answers runner_roots_edit.
func (h *TaskHandler) handleRunnerRootsEdit(conn ConnHandle, requestID uint32, p gate.Principal, r *protocol.RunnerRootsEditRequest) {
	reply := func(status protocol.RootsEditStatus, body *protocol.RunnerRootsEditBody) {
		send := func(streamID uint64) {
			resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_RunnerRootsEdit, RequestId: requestID}
			resp.SetRunnerRootsEdit(protocol.RunnerRootsEditResponse{RequestId: requestID, Status: status, StreamId: streamID})
			respondAgent(conn, resp)
		}
		if body == nil {
			send(0)
			return
		}
		respondWithBody(conn, "runner_roots_edit", body, send)
	}

	reach := p.RunnerReach(requiredCentral(protocol.TaskControlKind_RunnerRootsEdit))
	e, st := h.runnerNamed(reach, string(r.Target))
	if st != protocol.RootsEditStatus_Done {
		reply(st, nil)
		return
	}
	body := &protocol.RunnerRootsEditBody{Runner: keyUser(e)}
	if h.RunnerKeys != nil {
		if l := labelIn(h.reachableRunnerKeys(reach), e.Key, ""); l != "" {
			body.SetLabel([]byte(l))
		}
	}
	by := h.enrolledBy(conn.ConnectionID())
	edit := r.Edit
	before := rootText(e, string(edit.Path))
	finish := func(res protocol.RootsEditResult) {
		if res.Status == protocol.RootsEditStatus_Done && edit.Op == protocol.RootsEditOp_RemoveRoot {
			body.LiveTasks = uint16(min(h.liveTasksInRoot(reach, e.ID, string(res.Path)), 0xffff))
		}
		body.Result = res
		slog.Warn("runner roots edit", "runner", e.Identity.Hex(), "label", string(body.Label), "op", edit.Op.String(),
			"by", by, "status", res.Status.String(), "root", string(edit.Path), "before", before, "after", rootsEditAfter(edit.Op, res),
			"max_tasks_before", e.MaxTasks, "max_tasks", res.MaxTasks,
			"file_and_forward_routes_before", e.DataRoutes.String(), "file_and_forward_routes_asked", edit.DataRoutes().String(), "message", string(res.Message))
		reply(res.Status, body)
	}
	fail := func(status protocol.RootsEditStatus, msg string) {
		res := protocol.RootsEditResult{Status: status}
		res.SetMessage([]byte(msg))
		finish(res)
	}

	switch {
	case !e.EditRoots, edit.Op == protocol.RootsEditOp_SetDataRoutes && !e.DataRoutesKnown:
		// A runner from before edit_roots drops its connection on a request
		// it does not know, so it is sent nothing. One from before the data
		// routes would answer "unknown operation"; this says what to do.
		fail(protocol.RootsEditStatus_Unsupported, "")
		return
	case len(edit.Path) > protocol.MaxRootsEditPathLen:
		fail(protocol.RootsEditStatus_NotSent, fmt.Sprintf("the path is %d bytes, at most %d", len(edit.Path), protocol.MaxRootsEditPathLen))
		return
	}
	// A runner whose file does not say remote_edit is asked too: it is the one
	// that refuses, in words that name its file, which the server does not know.
	id, answer := h.rootsEdits.register(e.ID)
	er := protocol.EditRootsRequest{RequestId: id, Edit: edit}
	er.SetBy([]byte(by))
	req := &protocol.RunnerRequest{Kind: protocol.RunnerRequestType_EditRoots}
	req.SetEditRoots(er)
	if err := sendRunnerRequest(e.Conn, req); err != nil {
		h.rootsEdits.forget(id)
		msg := err.Error()
		fail(protocol.RootsEditStatus_NotSent, msg[:min(len(msg), protocol.MaxRootsEditMessageLen)])
		return
	}

	// The wait runs off the dispatch goroutine, so this connection's other
	// requests are not held for the whole window.
	wait := h.RootsEditWait
	if wait == 0 {
		wait = defaultRootsEditWait
	}
	go func() {
		defer h.rootsEdits.forget(id)
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case res := <-answer:
			finish(res)
		case <-t.C:
			fail(protocol.RootsEditStatus_NoAnswer, "")
		}
	}()
}

// rootText is e's root path as the log shows it, "-" when it is not listed.
func rootText(e RunnerEntry, path string) string {
	for i, root := range e.AllowedRoots {
		if path != "" && protocol.RootMatches(root, path) && i < len(e.RootModes) {
			return rootModeText(e.RootModes[i])
		}
	}
	return "-"
}

func rootModeText(m protocol.TaskWorkMode) string {
	return fmt.Sprintf("worktree=%t inject=%t", !m.NoWorktree(), m.Inject())
}

// rootsEditAfter is what the edit left for the root it names.
func rootsEditAfter(op protocol.RootsEditOp, res protocol.RootsEditResult) string {
	if res.Status != protocol.RootsEditStatus_Done || op == protocol.RootsEditOp_RemoveRoot || op == protocol.RootsEditOp_SetMaxTasks || op == protocol.RootsEditOp_SetDataRoutes {
		return "-"
	}
	return rootModeText(res.Mode)
}
