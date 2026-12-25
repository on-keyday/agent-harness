package server

import (
	"log/slog"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// handleOpenExecTap attaches a tap to one exec and answers with the stream its
// records arrive on.
//
// The two gates of handleOpenForwardTap, for the same reasons:
//
//  1. Holding exec_tap — checked before dispatch off authority.CentralCap, answered with
//     PermissionDenied rather than a status here.
//  2. Its scope (tappableExec) — an exec of a task outside it answers
//     no_such_exec, the same answer an unknown id gets.
func (h *TaskHandler) handleOpenExecTap(conn ConnHandle, req *protocol.OpenExecTapRequest, p gate.Principal) protocol.OpenExecTapResponse {
	errResp := func(s protocol.OpenExecTapStatus) protocol.OpenExecTapResponse {
		return protocol.OpenExecTapResponse{Status: s}
	}
	e, ok := h.tappableExec(p, req.ExecId)
	if !ok {
		return errResp(protocol.OpenExecTapStatus_NoSuchExec)
	}
	if conn == nil {
		slog.Error("exec tap: nil client conn (programmer error)")
		return errResp(protocol.OpenExecTapStatus_InternalError)
	}
	stream := conn.CreateBidirectionalStream()
	if stream == nil {
		return errResp(protocol.OpenExecTapStatus_InternalError)
	}

	tap := newExecTap(&streamRecordSink[*protocol.ExecTapRecord]{stream: stream}, req.ChannelFilter, req.MaxRecordBytes)
	e.addTap(tap)
	serveTapStream(stream, tap.run, func() { e.removeTap(tap) })

	slog.Info("exec tap: attached", "exec_id", e.execID, "task_id", e.taskIDHex,
		"filter", req.ChannelFilter, "max_record_bytes", req.MaxRecordBytes)
	return protocol.OpenExecTapResponse{
		Status:   protocol.OpenExecTapStatus_Ok,
		StreamId: uint64(stream.ID()),
	}
}
