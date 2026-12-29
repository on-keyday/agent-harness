package server

import (
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"unicode/utf8"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// taskNameProblem is why a display name may not be stored, "" when it may: at
// most credentialNameMax bytes of UTF-8 with no C0, DEL or C1 control
// character — the name reaches operators' terminals (credential D21). Shared
// by credential issue and session rename so the two cannot drift.
func taskNameProblem(name []byte) string {
	switch {
	case len(name) > credentialNameMax:
		return fmt.Sprintf("a name is at most %d bytes, this one is %d", credentialNameMax, len(name))
	case !utf8.Valid(name):
		return "a name must be UTF-8"
	}
	for _, r := range string(name) {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return fmt.Sprintf("a name may not hold the control character %U", r)
		}
	}
	return ""
}

// SetName stores a task's display name and records it as task_renamed
// (delegated-regrant R10). ErrNoSuchTask when it does not exist, or p (the
// re-grant permit, RequireRegrant) does not cover it.
// ErrUserNameTaken when it is a user's row and another user has the name.
func (s *TaskStore) SetName(p gate.Permit[gate.Regrant], id, name string) error {
	if !p.Covers(id, 0) {
		return ErrNoSuchTask
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.tasks[id]
	if !ok {
		return ErrNoSuchTask
	}
	if e.IsUser && s.userNameTakenLocked(name, id) {
		return ErrUserNameTaken
	}
	e.Name = name
	if s.wal != nil {
		if err := s.wal.Write(WALEvent{Type: "task_renamed", TaskID: id, Name: name}); err != nil {
			slog.Error("WAL write failed", "op", "task_renamed", "task_id", id, "err", err)
		}
	}
	return nil
}

// handleTaskRename is session rename (delegated-regrant R3). The operator may
// rename any task. A task may rename a strict descendant inside its resume
// scope (RequireRegrant, R1) and never itself: the name is the board sender
// label, so a self-rename would let a task pose as another to readers who go
// by the name. Every refusal of the gate is not_found, so the answer is no
// existence oracle.
func (h *TaskHandler) handleTaskRename(conn ConnHandle, requestID uint32, cid objproto.ConnectionID, p gate.Principal, req *protocol.TaskRenameRequest) {
	respond := func(status protocol.TaskRenameStatus) {
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_TaskRename, RequestId: requestID}
		resp.SetTaskRename(protocol.TaskRenameResponse{Status: status})
		conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
	}
	targetHex := hex.EncodeToString(req.TaskId.Id[:])
	if !(gateFacts{h}).TaskExists(targetHex) {
		respond(protocol.TaskRenameStatus_NotFound)
		return
	}
	permit, ok := p.RequireRegrant(targetHex)
	if !ok {
		respond(protocol.TaskRenameStatus_NotFound)
		return
	}
	why := taskNameProblem(req.Name)
	if h.Tasks.IsUser(targetHex) {
		// A user's name is the operator's to choose (users U4), and `runner
		// serves` and `ls --user` read it.
		if !p.IsOperator() {
			respond(protocol.TaskRenameStatus_NotFound)
			return
		}
		why = userNameProblem(string(req.Name))
	}
	if why != "" {
		slog.Warn("task_rename refused", "cid", cid, "task", targetHex, "why", why)
		respond(protocol.TaskRenameStatus_BadName)
		return
	}
	switch err := h.Tasks.SetName(permit, targetHex, string(req.Name)); {
	case errors.Is(err, ErrUserNameTaken):
		respond(protocol.TaskRenameStatus_UserNameTaken)
		return
	case err != nil:
		respond(protocol.TaskRenameStatus_NotFound)
		return
	}
	respond(protocol.TaskRenameStatus_Ok)
	if h.OnChange != nil {
		h.OnChange()
	}
}
