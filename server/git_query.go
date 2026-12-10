package server

import (
	"encoding/hex"
	"log/slog"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// handleGitQuery fans a read-only git request out to the task's runner and
// bridges the two trsf streams, exactly like handleListFiles. The git
// invocation itself happens entirely on the runner end; this function is a
// routing primitive.
//
// The one deliberate difference from handleOpenFileTransfer / handleListFiles:
// there is no Running/Detached gate. Those two need a live worktree; a git
// query does not, because the runner keeps branch harness/<taskID> after a
// clean task end and falls back to it. Reviewing what a finished task did is
// exactly what that gate would otherwise make impossible.
//
// The repo path travels from the server's task record rather than being
// resolved runner-side: the runner drops its own per-task entry when the task
// ends, so worktreeDirFor cannot answer for a terminal task. The runner
// re-validates the path against its --roots before running anything.
//
// Statuses here cover only what the server can decide alone. Everything the
// runner determines (repo not allowed, no source, bad rev, git failed) arrives
// in-band as a GitQueryResult on the spliced stream.
func (h *TaskHandler) handleGitQuery(conn ConnHandle, target gate.TaskPermit, req *protocol.GitQueryRequest) protocol.GitQueryResponse {
	errResp := func(s protocol.GitQueryStatus) protocol.GitQueryResponse {
		return protocol.GitQueryResponse{Status: s}
	}
	taskIDHex := hex.EncodeToString(req.TaskId.Id[:])
	task, ok := taskFor(h, target)
	if !ok {
		return errResp(protocol.GitQueryStatus_NoSuchTask)
	}
	// The task's runner, or the one runner on its host once that has
	// restarted: the repo and its retained branch are the host's.
	runner, answer := readRunnerOf(h, target, task)
	switch answer {
	case ReadOffline:
		return errResp(protocol.GitQueryStatus_RunnerOffline)
	case ReadAmbiguous:
		return errResp(protocol.GitQueryStatus_RunnerAmbiguous)
	}
	if conn == nil {
		slog.Error("git_query: nil client conn (programmer error)")
		return errResp(protocol.GitQueryStatus_InternalError)
	}
	clientStream := conn.CreateBidirectionalStream()
	if clientStream == nil {
		return errResp(protocol.GitQueryStatus_InternalError)
	}
	runnerStream := runner.Conn.CreateBidirectionalStream()
	if runnerStream == nil {
		_ = clientStream.CloseBoth()
		return errResp(protocol.GitQueryStatus_InternalError)
	}

	rreq := protocol.RunnerRequest{Kind: protocol.RunnerRequestType_GitQuery}
	rreq.SetGitQuery(runnerGitRequest(req, task.RepoPath, uint64(runnerStream.ID()), task.recordedMode()))
	if err := sendRunnerRequest(runner.Conn, &rreq); err != nil {
		_ = clientStream.CloseBoth()
		_ = runnerStream.CloseBoth()
		slog.Error("git_query: send to runner failed", "task_id", taskIDHex, "err", err)
		return errResp(protocol.GitQueryStatus_InternalError)
	}
	go spliceBidiHalfClose(clientStream, runnerStream, taskIDHex)
	return protocol.GitQueryResponse{
		Status:     protocol.GitQueryStatus_Ok,
		StreamId:   uint64(clientStream.ID()),
		AnsweredBy: answeredBy(answer, runner),
	}
}

// runnerGitRequest relays a client's GitQueryRequest to the runner, adding the
// stream id and the repo path the server holds.
//
// It is a separate function so a test can assert that EVERY field survives:
// this is one relay site for a growing struct, which is exactly the shape that
// has silently dropped a new field on this project before.
//
// mode is the task's recorded mode (roots-file spec D8), a parameter for the
// reason runnerExecRunMessages gives for its ticket: it is not relayed from
// the client, so a caller that forgets it is a compile error.
func runnerGitRequest(req *protocol.GitQueryRequest, repoPath string, streamID uint64, mode *WorkMode) protocol.RunnerGitQueryRequest {
	body := protocol.RunnerGitQueryRequest{
		TaskId:     req.TaskId,
		StreamId:   streamID,
		Kind:       req.Kind,
		Target:     req.Target,
		MaxCommits: req.MaxCommits,
		MaxBytes:   req.MaxBytes,
	}
	body.SetRepoPath([]byte(repoPath))
	present, noWorktree, _ := modeBits(mode)
	body.SetModePresent(present)
	body.SetNoWorktree(noWorktree)
	body.SetBaseRev(req.BaseRev)
	body.SetTargetRev(req.TargetRev)
	body.SetPath(req.Path)
	body.SetSubrepo(req.Subrepo)
	body.SetSubmoduleDiff(req.SubmoduleDiff())
	return body
}
