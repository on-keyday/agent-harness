package server

import (
	"encoding/hex"
	"errors"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// runner kick — gated on runner_enroll by authority.CentralCap
// (docs/superpowers/specs/2026-11-04-persistent-reverse-dial-and-runner-kick-design.md §2).
// The runner is asked to leave and exits; the server keeps no ban list (D8).

const defaultKickWait = 10 * time.Second

func (h *TaskHandler) handleRunnerKick(conn ConnHandle, requestID uint32, p gate.Principal, r *protocol.RunnerKickRequest) {
	reply := func(status protocol.RunnerKickStatus, body *protocol.RunnerKickBody) {
		send := func(streamID uint64) {
			resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_RunnerKick, RequestId: requestID}
			resp.SetRunnerKick(protocol.RunnerKickResponse{RequestId: requestID, Status: status, StreamId: streamID})
			respondAgent(conn, resp)
		}
		if body == nil {
			send(0)
			return
		}
		respondWithBody(conn, "runner_kick", body, send)
	}

	prefix := strings.ToLower(string(r.Prefix))
	reach := h.enrollReach(p)
	var matches []RunnerEntry
	if len(prefix) >= 8 && len(prefix) <= 32 {
		// Only runners whose key the caller's runner_enroll scope reaches
		// (bound enrollment, C1): one outside answers not_found, and cannot
		// make a prefix ambiguous either.
		for _, e := range h.reachableRunners(reach) {
			if strings.HasPrefix(e.Identity.Hex(), prefix) {
				matches = append(matches, e)
			}
		}
	}
	switch len(matches) {
	case 0:
		reply(protocol.RunnerKickStatus_NotFound, nil)
		return
	case 1:
	default:
		reply(protocol.RunnerKickStatus_AmbiguousPrefix, nil)
		return
	}
	e := matches[0]

	body := &protocol.RunnerKickBody{}
	user := protocol.RunnerKeyUser{Id: e.Identity}
	user.SetHostname([]byte(e.Hostname))
	body.Runner = user
	// The runners relayed through this one — directly or through a runner that is — end with
	// its connection, and their tasks with them: they are this kick's tasks too, and need
	// --force like its own.
	tasks := activeTaskIDs(e)
	for _, x := range h.reachableRunners(reach) { // through the read accessor, as the match above
		if slices.ContainsFunc(viaChain(&x), func(up *RunnerEntry) bool { return up.Identity == e.Identity }) {
			tasks = append(tasks, activeTaskIDs(x)...)
		}
	}
	body.SetTasks(tasks)

	// D14: a runner with live tasks needs --force, and the answer names them.
	if len(body.Tasks) > 0 && !r.Force() {
		reply(protocol.RunnerKickStatus_InUse, body)
		return
	}

	// D9: every record that would bring the runner back goes first, so no
	// re-dial races the leave.
	var removed []uint32
	if h.Dials != nil && h.RunnerDials != nil {
		for _, id := range h.Dials.RecordsPointingAt(e) {
			removed = append(removed, h.removeDialWithDependents(id)...)
		}
	}
	body.SetRemovedDials(removed)

	by := h.enrolledBy(conn.ConnectionID())
	leave := protocol.LeaveRequest{}
	leave.SetBy([]byte(by))
	req := &protocol.RunnerRequest{Kind: protocol.RunnerRequestType_Leave}
	req.SetLeave(leave)
	if err := sendRunnerRequest(e.Conn, req); err != nil {
		slog.Warn("runner kick: send leave failed", "runner", e.Identity.Hex(), "err", err)
	}
	slog.Warn("runner kicked", "runner", e.Identity.Hex(), "host", e.Hostname, "by", by,
		"tasks", len(body.Tasks), "removed_dials", len(removed))

	// The wait runs off the dispatch goroutine: a runner too old to know
	// `leave` (D15) would otherwise hold this connection's other requests for
	// the whole window.
	wait := h.KickWait
	if wait == 0 {
		wait = defaultKickWait
	}
	go func() {
		deadline := time.Now().Add(wait)
		for time.Now().Before(deadline) {
			if !h.runnerConnected(reach, e.ID) {
				reply(protocol.RunnerKickStatus_Left, body)
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		if h.KickConn != nil {
			h.KickConn(e.ID)
		}
		reply(protocol.RunnerKickStatus_ClosedWithoutLeaving, body)
	}()
}

func activeTaskIDs(e RunnerEntry) []protocol.TaskID {
	hexes := make([]string, 0, len(e.ActiveTasks))
	for id := range e.ActiveTasks {
		hexes = append(hexes, id)
	}
	sort.Strings(hexes)
	out := make([]protocol.TaskID, 0, len(hexes))
	for _, s := range hexes {
		var t protocol.TaskID
		if b, err := hex.DecodeString(s); err == nil && len(b) == len(t.Id) {
			copy(t.Id[:], b)
			out = append(out, t)
		}
	}
	return out
}

// removeDialWithDependents removes record id and every record that reaches its runner
// through it (and theirs, if a deeper chain is ever allowed), in one store call so a
// concurrent `runner dial add --via` cannot slip a new dependent in between: a kick removes
// the records that would bring a runner back, and the ones behind it could not come back
// without it. The ids removed are returned, id first, for the operator to see.
func (h *TaskHandler) removeDialWithDependents(id uint32) []uint32 {
	recs, err := h.RunnerDials.RemoveWithDependents(id)
	if err != nil && !errors.Is(err, ErrDialNotFound) {
		slog.Error("runner kick: removing a dial record failed; it stays", "record", FormatDialRecordID(id), "err", err)
	}
	h.Dials.Stop(id)
	removed := make([]uint32, 0, len(recs))
	for _, r := range recs {
		if r.ID != id {
			h.Dials.Stop(r.ID)
		}
		removed = append(removed, r.ID)
	}
	return removed
}
