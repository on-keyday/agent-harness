package server

import (
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The workspace verbs (docs/superpowers/specs/2026-12-14-workspace-server-copy-design.md):
// push, pull, list, rm, rename of the server-kept copies. The central gate has
// already checked the bit (workspace_view for pull and list, workspace_edit
// for the rest); no task scope applies (W3). What is left is whose copies the
// caller reaches: its owner's, and no request can name another's.

// workspaceBodyReadMax bounds a push's body stream: the text plus WorkspaceText's
// u32 length.
const workspaceBodyReadMax = protocol.WorkspaceTextMax + 4

func workspaceRowOf(c WorkspaceCopy) protocol.WorkspaceRow {
	r := protocol.WorkspaceRow{Rev: c.Rev, TaskCount: uint16(min(c.TaskCount, 0xffff)), UpdatedAt: uint64(c.UpdatedAt.UnixNano())}
	r.SetName([]byte(c.Name))
	if raw, err := hex.DecodeString(c.UpdatedBy); err == nil && len(raw) == len(r.UpdatedBy.Id) {
		copy(r.UpdatedBy.Id[:], raw)
	}
	return r
}

func workspaceRefusal(st protocol.WorkspaceStatus, row *WorkspaceCopy, format string, args ...any) protocol.WorkspaceResponse {
	r := protocol.WorkspaceResponse{Status: st}
	if format != "" {
		r.SetMessage([]byte(fmt.Sprintf(format, args...)))
	}
	if row != nil {
		r.SetRowPresent(true)
		r.SetRow(workspaceRowOf(*row))
	}
	return r
}

func workspaceOK(c WorkspaceCopy) protocol.WorkspaceResponse {
	return workspaceRefusal(protocol.WorkspaceStatus_Ok, &c, "")
}

// workspaceAnswer maps a store error to its response.
func workspaceAnswer(c WorkspaceCopy, err error) protocol.WorkspaceResponse {
	var mismatch *ErrWorkspaceRevMismatch
	var exists *ErrWorkspaceExists
	var bad *ErrWorkspaceBadText
	switch {
	case err == nil:
		return workspaceOK(c)
	case errors.As(err, &mismatch):
		return workspaceRefusal(protocol.WorkspaceStatus_RevMismatch, mismatch.Cur, "")
	case errors.As(err, &exists):
		return workspaceRefusal(protocol.WorkspaceStatus_Exists, &exists.Cur, "")
	case errors.As(err, &bad):
		return workspaceRefusal(protocol.WorkspaceStatus_BadText, nil, "%v", bad.Err)
	case errors.Is(err, ErrWorkspaceNotFound):
		return workspaceRefusal(protocol.WorkspaceStatus_NoSuchWorkspace, nil, "")
	case errors.Is(err, ErrWorkspaceFull):
		return workspaceRefusal(protocol.WorkspaceStatus_TooMany, nil, "%v", err)
	}
	return workspaceRefusal(protocol.WorkspaceStatus_InternalError, nil, "%v", err)
}

// workspaceActor is who a push or rename is recorded as: the caller's task,
// "" for the operator.
func workspaceActor(who caller) string {
	if who.IsOperator() {
		return ""
	}
	id := who.Actor()
	return hex.EncodeToString(id.Id[:])
}

// handleWorkspace dispatches the five kinds. A push reads its text from the
// payload stream off the receive loop, as an issue body is read.
func (h *TaskHandler) handleWorkspace(c *call) {
	who, conn, req := callerOf(c), c.Conn(), c.Req()
	kind := req.Header.Kind
	send := func(r protocol.WorkspaceResponse) {
		resp := protocol.TaskControlResponse{Kind: kind, RequestId: req.Header.RequestId}
		switch kind {
		case protocol.TaskControlKind_WorkspacePush:
			resp.SetWorkspacePush(r)
		case protocol.TaskControlKind_WorkspacePull:
			resp.SetWorkspacePull(r)
		case protocol.TaskControlKind_WorkspaceList:
			resp.SetWorkspaceList(r)
		case protocol.TaskControlKind_WorkspaceRm:
			resp.SetWorkspaceRm(r)
		case protocol.TaskControlKind_WorkspaceRename:
			resp.SetWorkspaceRename(r)
		}
		conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
	}
	empty := func() {
		discardPayloadStreams(conn, req)
		send(workspaceRefusal(protocol.WorkspaceStatus_InternalError, nil, "empty request"))
	}
	st := h.Workspaces
	if st == nil {
		discardPayloadStreams(conn, req)
		send(workspaceRefusal(protocol.WorkspaceStatus_InternalError, nil, "this server keeps no workspaces"))
		return
	}
	owner, ok := who.Owner()
	if !ok {
		// Its record went away after the gate read it.
		discardPayloadStreams(conn, req)
		send(workspaceRefusal(protocol.WorkspaceStatus_InternalError, nil, "the caller's task is gone"))
		return
	}
	switch kind {
	case protocol.TaskControlKind_WorkspacePush:
		r := req.WorkspacePush()
		if r == nil {
			empty()
			return
		}
		name, expected, force, streamID := string(r.Name), r.ExpectedRev, r.Force(), r.BodyStreamId
		if streamID == 0 {
			send(workspaceRefusal(protocol.WorkspaceStatus_BadText, nil, "a push carries the workspace text"))
			return
		}
		go func() {
			raw, err := readAgentPayloadStream(conn, streamID, workspaceBodyReadMax)
			if errors.Is(err, errPayloadTooLarge) {
				send(workspaceRefusal(protocol.WorkspaceStatus_TooLong, nil, "the text exceeds %d bytes", protocol.WorkspaceTextMax))
				return
			}
			if err != nil {
				send(workspaceRefusal(protocol.WorkspaceStatus_BadText, nil, "text stream: %v", err))
				return
			}
			var t protocol.WorkspaceText
			if err := t.DecodeExactCopy(raw); err != nil {
				send(workspaceRefusal(protocol.WorkspaceStatus_BadText, nil, "text: %v", err))
				return
			}
			if len(t.Text) > protocol.WorkspaceTextMax {
				send(workspaceRefusal(protocol.WorkspaceStatus_TooLong, nil, "the text is %d bytes (at most %d)", len(t.Text), protocol.WorkspaceTextMax))
				return
			}
			send(workspaceAnswer(st.Push(owner, name, string(t.Text), expected, force, workspaceActor(who))))
		}()
	case protocol.TaskControlKind_WorkspacePull:
		r := req.WorkspacePull()
		if r == nil {
			empty()
			return
		}
		cp, ok := st.Get(owner, string(r.Name))
		if !ok {
			send(workspaceRefusal(protocol.WorkspaceStatus_NoSuchWorkspace, nil, ""))
			return
		}
		body := protocol.WorkspacePullBody{Row: workspaceRowOf(cp)}
		body.Text.SetText([]byte(cp.Text))
		respondWithBody(conn, "workspace pull", &body, func(streamID uint64) {
			resp := workspaceOK(cp)
			resp.StreamId = streamID
			send(resp)
		})
	case protocol.TaskControlKind_WorkspaceList:
		var body protocol.WorkspaceListBody
		for _, cp := range st.List(owner) {
			body.Rows = append(body.Rows, workspaceRowOf(cp))
		}
		body.RowsLen = uint16(len(body.Rows))
		respondWithBody(conn, "workspace list", &body, func(streamID uint64) {
			send(protocol.WorkspaceResponse{Status: protocol.WorkspaceStatus_Ok, StreamId: streamID})
		})
	case protocol.TaskControlKind_WorkspaceRm:
		r := req.WorkspaceRm()
		if r == nil {
			empty()
			return
		}
		send(workspaceAnswer(st.Remove(owner, string(r.Name))))
	case protocol.TaskControlKind_WorkspaceRename:
		r := req.WorkspaceRename()
		if r == nil {
			empty()
			return
		}
		send(workspaceAnswer(st.Rename(owner, string(r.Name), string(r.NewName), workspaceActor(who))))
	}
}
