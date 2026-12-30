package server

import (
	"log/slog"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// forwardVisibleTo reports whether p may be told about pf: gate's
// ForwardListed, the scope of the forward's direction bit or of forward_tap,
// not task visibility. Factored out of visiblePortForwards so the listing and
// the forwards.status stream decide with one predicate rather than two that
// can drift apart. (The tap itself checks forward_tap's scope below, which is
// narrower than this.)
func (h *TaskHandler) forwardVisibleTo(p gate.Principal, pf *portForward) bool {
	return p.ForwardListed(forwardFacts(pf))
}

// handleOpenForwardTap attaches a tap to one forward and answers with the
// stream its records arrive on.
//
// Two gates:
//
//  1. Holding forward_tap at all — checked before dispatch, off authority.CentralCap,
//     answered with a PermissionDenied response rather than a status here.
//  2. Its scope (tappableForward) — a forward of a task outside it answers
//     no_such_forward, the same answer an unknown id gets.
//
// The caller's visibility of tasks decides nothing here.
func (h *TaskHandler) handleOpenForwardTap(conn ConnHandle, req *protocol.OpenForwardTapRequest, p gate.Principal) protocol.OpenForwardTapResponse {
	errResp := func(s protocol.OpenForwardTapStatus) protocol.OpenForwardTapResponse {
		return protocol.OpenForwardTapResponse{Status: s}
	}
	pf, ok := h.tappableForward(p, req.ForwardId)
	if !ok {
		return errResp(protocol.OpenForwardTapStatus_NoSuchForward)
	}
	if !pf.readHere() {
		return errResp(protocol.OpenForwardTapStatus_NotReadHere)
	}
	if conn == nil {
		slog.Error("forward tap: nil client conn (programmer error)")
		return errResp(protocol.OpenForwardTapStatus_InternalError)
	}
	stream := conn.CreateBidirectionalStream()
	if stream == nil {
		return errResp(protocol.OpenForwardTapStatus_InternalError)
	}

	tap := newForwardTap(&streamRecordSink[*protocol.ForwardTapRecord]{stream: stream}, req.DirectionFilter, req.MaxRecordBytes)
	pf.addTap(tap)
	serveTapStream(stream, tap.run, func() { pf.removeTap(tap) })

	slog.Info("forward tap: attached", "forward_id", pf.forwardID, "task_id", pf.taskIDHex,
		"filter", req.DirectionFilter, "max_record_bytes", req.MaxRecordBytes)
	return protocol.OpenForwardTapResponse{
		Status:   protocol.OpenForwardTapStatus_Ok,
		StreamId: uint64(stream.ID()),
	}
}
