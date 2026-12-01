package server

import (
	"encoding/hex"
	"errors"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// handleSessionMode switches a running session task between foreground and
// background (pillar A spec, A-D19). The gate admitted the cancel bit and the
// target in cancel's scope, as for cancel: an out-of-scope task answers
// not_found. A task may not switch its own run mode
// (below).
func (h *TaskHandler) handleSessionMode(c *call) {
	p, conn, req := c.Principal, c.Conn(), c.Req()
	respond := func(st protocol.SessionModeStatus, msg string) {
		r := protocol.SessionModeResponse{Status: st}
		if msg != "" {
			r.SetErrorMsg([]byte(msg))
		}
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_SessionMode, RequestId: req.Header.RequestId}
		resp.SetSessionMode(r)
		conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
	}
	sm := req.SessionMode()
	if sm == nil {
		respond(protocol.SessionModeStatus_InternalError, "session_mode: empty request")
		return
	}
	taskID := hex.EncodeToString(sm.TaskId.Id[:])
	t, ok := taskFor(h, c.TargetPermit())
	if !ok {
		respond(protocol.SessionModeStatus_NotFound, "")
		return
	}

	// A task may not switch itself, in either direction: to foreground it
	// would drop its own deadline, to background it could replace it.
	if self := p.Actor(); self == sm.TaskId && self.Id != ([16]byte{}) {
		respond(protocol.SessionModeStatus_SelfSwitchRefused, "a task may not switch its own run mode")
		return
	}

	// S-D15: switching a bound task to foreground unbinds it, which needs the
	// schedule bit as well as cancel, and the task within the schedule bit's
	// reach. (A task switching itself is refused above.)
	unbinds := !sm.Background() && boundScheduleOf(h, c.TargetPermit()) != ""
	var unbind gate.Permit[gate.ScheduleBinding]
	if unbinds {
		var hasBit, reach bool
		unbind, hasBit, reach = p.RequireUnbind(p.Held(), taskID)
		if !hasBit {
			h.denyTaskControl(conn, req.Header.Kind, req.Header.RequestId, authority.UnbindCap)
			return
		}
		if !reach {
			respond(protocol.SessionModeStatus_NotFound, "")
			return
		}
	}

	mode := protocol.RunMode_Foreground
	var cond RunConditions
	if sm.Background() {
		mode = protocol.RunMode_Background
		wc := sm.Conditions()
		if !sm.ConditionsPresent() || wc == nil || wc.DeadlineMs == 0 {
			respond(protocol.SessionModeStatus_DeadlineRequired, "a switch to background must state its deadline")
			return
		}
		switch p, msg := checkConditions(wc, t.Kind); p {
		case condBadDuration:
			respond(protocol.SessionModeStatus_DeadlineRequired, msg)
			return
		case condBadTurnEnd:
			respond(protocol.SessionModeStatus_TurnEndUnsupported, msg)
			return
		}
		cond = ConditionsFromWire(wc).WithDefaults(t.Kind)
		cond.Rows, cond.Cols = t.Cond.Rows, t.Cond.Cols
	}

	// The store write and the watcher arm/disarm happen together, so two
	// concurrent switches cannot leave a background run unwatched (or a
	// foreground one watched).
	h.runModeMu.Lock()
	defer h.runModeMu.Unlock()
	if _, err := h.Tasks.SwitchRunMode(c.TargetPermit(), taskID, mode, cond, time.Now().UnixNano()); err != nil {
		switch {
		case errors.Is(err, ErrSwitchQueued):
			respond(protocol.SessionModeStatus_Queued, "the task is queued: cancel it and resume it in the other mode")
		case errors.Is(err, ErrSwitchNotFound):
			respond(protocol.SessionModeStatus_NotFound, "")
		case errors.Is(err, ErrSwitchNotSession):
			respond(protocol.SessionModeStatus_NotSession, "a oneshot task has no session to switch")
		case errors.Is(err, ErrSwitchNotActive):
			respond(protocol.SessionModeStatus_NotSession, "the task is not running")
		default:
			respond(protocol.SessionModeStatus_InternalError, err.Error())
		}
		return
	}
	if mode == protocol.RunMode_Background {
		if mux := h.sessionMux(taskID); mux != nil {
			h.armRunWatcher(taskID, mux)
		}
	} else {
		h.disarmRunWatcher(c.TargetPermit(), taskID)
	}
	if unbinds {
		h.unbindSchedule(unbind, taskID, h.lookupClientKind(conn.ConnectionID()), p.Actor())
	}
	respond(protocol.SessionModeStatus_Ok, "")
	if h.OnChange != nil {
		h.OnChange()
	}
}
