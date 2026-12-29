package server

import (
	"encoding/hex"
	"log/slog"
	"slices"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// handleRestoreTasks puts back task records a prune forgot, rebuilt from the
// server's own WAL.
//
// Cap- and scope-gated on prune, the same bit and the same target set the
// destructive half takes. That symmetry is the whole argument: an agent may
// only prune within its scope, so an agent that may not restore within its
// scope cannot undo its own mistake, and the accident this verb exists for is
// exactly the one an agent has. It grants no reach either -- the ids it can
// name are the ids it could already have pruned, and everything it does with a
// restored task afterwards passes the ordinary gate.
//
// Both gates, and separately: the cap says WHETHER (authority.CentralCap, before
// this handler runs), scope says WHICH tasks. Both apply to both halves. The
// listing's rows are not filtered by visibility: like the rows of `forward ls`
// and `exec ls`, they are read through the scope of the bit that acts on them,
// so prune=global lists any pruned task whatever the caller's `ls` shows.
//
// The target set needs the WAL. childIndex is built from the LIVE store, so a
// forgotten task has no parent link there and would fall out of every subtree
// -- the walk would stop at the hole the prune left. walChildIndex adds the
// creator edges from task_created, which is the only place they survive, and
// the SAME scopeSet policy then decides. A second scope implementation reading
// the WAL is the drift shape server/capabilities.go exists to prevent.
func (h *TaskHandler) handleRestoreTasks(conn ConnHandle, requestID uint32, who caller, req *protocol.RestoreTasksRequest) {
	respond := func(body protocol.RestoreTasksResponse) {
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_RestoreTasks, RequestId: requestID}
		resp.SetRestoreTasks(body)
		out := resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})
		conn.SendMessage(out) //nolint:errcheck
	}

	// nil allowed = unrestricted (operator, or a global base), as in PruneFn.
	var allowed map[string]bool
	if all, set := h.restoreScope(who); !all {
		allowed = set
	}

	// A user, and a user's task, restores that user's records only: the tree
	// may have changed hands since the prune (users spec §4.3).
	var only *protocol.TaskID
	if h.actorHasOwner(who.Principal) {
		o := h.Tasks.OwnerOf(actorHex(who.Principal))
		only = &o
	}

	if req.ListOnly != 0 {
		// The half that makes the other half usable: a restore takes ids, and
		// the ids of forgotten tasks are in a file on the server host.
		if h.RestorableFn == nil {
			slog.Error("TaskHandler: RestorableFn is not wired")
			respond(protocol.RestoreTasksResponse{WalStatus: protocol.RestoreWALStatus_Unreadable})
			return
		}
		var body protocol.RestoreTasksResponse
		cands, walStatus := h.RestorableFn()
		if only != nil {
			cands = slices.DeleteFunc(cands, func(c Restorable) bool { return c.Owner != *only })
		}
		body.WalStatus = walStatus
		body.SetCandidates(restorableRows(cands, allowed))
		respond(body)
		return
	}

	if h.RestoreFn == nil {
		slog.Error("TaskHandler: RestoreFn is not wired")
		respond(protocol.RestoreTasksResponse{})
		return
	}
	ids := make([]string, 0, req.TaskIdsLen)
	for i := range req.TaskIds {
		ids = append(ids, hex.EncodeToString(req.TaskIds[i].Id[:]))
	}
	// Out-of-scope ids are dropped before the store is touched, and counted as
	// not_in_wal: indistinguishable from an id that was never written, which
	// is the same answer set_caps gives a target it may not see.
	inScope := make([]string, 0, len(ids))
	outOfScope := 0
	for _, id := range ids {
		if allowed != nil && !allowed[id] {
			outOfScope++
			continue
		}
		inScope = append(inScope, id)
	}
	restored, alreadyPresent, notInWAL := h.RestoreFn(inScope, only)
	slog.Info("restore_tasks", "who.cid", who.cid,
		"restored", len(restored), "already_present", len(alreadyPresent), "not_in_wal", len(notInWAL))
	respond(protocol.RestoreTasksResponse{
		Restored:       uint32(len(restored)),
		AlreadyPresent: uint32(len(alreadyPresent)),
		NotInWal:       uint32(len(notInWAL) + outOfScope),
	})
}

// restoreScope is the caller's target set for a restore: the prune scope,
// widened to see the tasks a prune already removed.
func (h *TaskHandler) restoreScope(who caller) (all bool, allowed map[string]bool) {
	bit := requiredCentral(protocol.TaskControlKind_RestoreTasks)
	if h.RestoreEventsFn == nil {
		// No WAL to widen with. Fall back to the live set rather than to
		// "everything": a restore that could not read the log cannot justify
		// a wider target set than a prune would have had.
		return who.ActionSet(bit)
	}
	return who.ActionSetWith(bit,
		walChildIndex(h.childIndex(), h.RestoreEventsFn(), h.Tasks.Live))
}

// restorableRows is the listing's rows: the caller's scope applied first, then
// the newest protocol.RestoreListMax (cands is newest first), each prompt cut to
// protocol.RestoreListPromptRunes characters. The bound is on what is SENT, so a
// scoped caller still gets its own newest rows however many others were pruned.
func restorableRows(cands []Restorable, allowed map[string]bool) []protocol.RestorableTask {
	var rows []protocol.RestorableTask
	for _, c := range cands {
		if len(rows) >= protocol.RestoreListMax {
			break
		}
		if allowed != nil && !allowed[c.TaskID] {
			continue // out of the caller's scope: not listed, not an oracle
		}
		raw, err := hex.DecodeString(c.TaskID)
		if err != nil || len(raw) != authority.TaskIDHexLen/2 {
			continue
		}
		prompt := c.Prompt
		if rs := []rune(prompt); len(rs) > protocol.RestoreListPromptRunes {
			prompt = string(rs[:protocol.RestoreListPromptRunes])
		}
		var row protocol.RestorableTask
		copy(row.TaskId.Id[:], raw)
		row.PrunedAt = uint64(c.PrunedAt.UnixNano())
		row.CreatedAt = uint64(c.CreatedAt.UnixNano())
		row.SetRepoPath([]byte(c.RepoPath))
		row.SetPrompt([]byte(prompt))
		rows = append(rows, row)
	}
	return rows
}
