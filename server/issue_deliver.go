package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The delivery check: a decision names what its task delivers (IssueDeliver,
// `issue decide --deliver`). For commit and land the server asks the task's
// runner, when the run ends as succeeded, whether the task's worktree still
// holds uncommitted changes; if it does, the issue closes as unfinished rather
// than task_succeeded, and the ended entry of its history names the paths.
// none is an investigation and is not checked. The question is an ordinary
// git_query of kind status, sent by the server itself.

const (
	// issueDeliveryAttempts and issueDeliveryRetry bound how long the check
	// waits for an answer: the runner may be reconnecting (a task found ended at
	// server start), or removing a clean worktree while the query runs (the
	// runner sends TaskFinished before RemoveIfClean), which a second query, on
	// the branch the runner keeps, answers.
	issueDeliveryAttempts = 12
	issueDeliveryRetry    = 5 * time.Second
	// issueDeliveryQueryTimeout bounds one query's round trip.
	issueDeliveryQueryTimeout = 30 * time.Second
	// issueDeliveryPathsShown is how many dirty paths the history entry names.
	issueDeliveryPathsShown = 5
)

// errIssueDeliveryNoWorktree: the task worked in the repository itself
// (--no-worktree), whose uncommitted changes are not the task's alone.
var errIssueDeliveryNoWorktree = errors.New("the task ran without a worktree of its own")

// issueDeliveryChecked reports whether a decision's deliver is checked at the end.
func issueDeliveryChecked(d protocol.IssueDeliver) bool {
	return d == protocol.IssueDeliver_Commit || d == protocol.IssueDeliver_Land
}

// issueNeedsDeliveryCheck reports whether run of taskID is the newest task run
// of an issue whose decision asks for a commit or a land.
func (s *Server) issueNeedsDeliveryCheck(taskID string, run uint32) bool {
	if s.cfg.Issues == nil {
		return false
	}
	id, ok := s.cfg.Issues.IssueOfTask(taskID)
	if !ok {
		return false
	}
	i, ok := s.cfg.Issues.Get(id)
	if !ok || i.Decision == nil || !i.newestFor(taskID, run) {
		return false
	}
	return issueDeliveryChecked(i.Decision.Deliver)
}

// checkIssueDelivery turns a succeeded end into the end the check finds:
// unfinished with the dirty paths, or succeeded with a note saying why nothing
// could be checked. It blocks for up to the retry budget: call it off the
// TaskStore hook's goroutine.
func (s *Server) checkIssueDelivery(end issueTaskEnd) issueTaskEnd {
	check := s.iss.deliveryDirty
	if check == nil {
		check = s.taskDirtyPaths
	}
	retry := s.iss.deliveryRetry
	if retry == 0 {
		retry = issueDeliveryRetry
	}
	var (
		dirty []string
		err   error
	)
	for n := 0; n < issueDeliveryAttempts; n++ {
		if n > 0 {
			time.Sleep(retry)
		}
		dirty, err = check(end.taskID)
		if err == nil || errors.Is(err, errIssueDeliveryNoWorktree) {
			break
		}
	}
	switch {
	case err != nil:
		end.note = "uncommitted changes not checked: " + err.Error()
	case len(dirty) > 0:
		end.reason = protocol.IssueCloseReason_Unfinished
		end.note = issueDirtyNote(dirty)
	}
	return end
}

// issueDirtyNote is the history text for a worktree left with uncommitted
// changes: the count and the first few paths.
func issueDirtyNote(dirty []string) string {
	shown := dirty
	if len(shown) > issueDeliveryPathsShown {
		shown = shown[:issueDeliveryPathsShown]
	}
	note := fmt.Sprintf("uncommitted changes remain (%d): %s", len(dirty), strings.Join(shown, ", "))
	if len(dirty) > len(shown) {
		note += ", ..."
	}
	return note
}

// taskDirtyPaths asks the task's runner for `git status` over the task's
// worktree and returns the paths it lists, less the files the runner injects
// (protocol.HarnessInjectedPaths, the list the runner's own cleanup uses).
// A worktree the runner already removed as clean is answered from the branch
// it keeps, which has nothing uncommitted.
func (s *Server) taskDirtyPaths(taskID string) ([]string, error) {
	t, ok := s.tasks.Get(taskID)
	if !ok {
		return nil, errors.New("the task is no longer in the store")
	}
	mode := t.recordedMode()
	if _, noWorktree, _ := modeBits(mode); noWorktree {
		return nil, errIssueDeliveryNoWorktree
	}
	runner, ok := s.registry.GetByIdentity(t.AssignedTo)
	if !ok || runner.Conn == nil {
		return nil, errors.New("the task's runner is offline")
	}
	stream := runner.Conn.CreateBidirectionalStream()
	if stream == nil {
		return nil, errors.New("no stream to the runner")
	}
	defer stream.CloseBoth()

	q := protocol.GitQueryRequest{TaskId: taskIDFromHex(taskID), Kind: protocol.GitQueryKind_Status}
	rreq := protocol.RunnerRequest{Kind: protocol.RunnerRequestType_GitQuery}
	rreq.SetGitQuery(runnerGitRequest(&q, t.RepoPath, uint64(stream.ID()), mode))
	if err := sendRunnerRequest(runner.Conn, &rreq); err != nil {
		return nil, fmt.Errorf("send to the runner: %w", err)
	}
	// The half-close is what makes the stream visible to the runner, which
	// waits for it (the client of a relayed git_query does the same).
	if err := stream.AppendData(true); err != nil {
		return nil, fmt.Errorf("half-close: %w", err)
	}
	ctx := context.Background()
	if s.taskHandler != nil && s.taskHandler.Ctx != nil {
		ctx = s.taskHandler.Ctx
	}
	ctx, cancel := context.WithTimeout(ctx, issueDeliveryQueryTimeout)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = stream.CloseBoth() })
	defer stop()
	raw, err := io.ReadAll(stream)
	if ctx.Err() != nil {
		return nil, errors.New("the runner did not answer in time")
	}
	if err != nil {
		return nil, fmt.Errorf("read the answer: %w", err)
	}
	var res protocol.GitQueryResult
	if _, err := res.Decode(raw); err != nil {
		return nil, fmt.Errorf("decode the answer: %w", err)
	}
	if res.Status != protocol.GitRunStatus_Ok {
		msg := res.Status.String()
		if len(res.Stderr) > 0 {
			msg += ": " + strings.TrimSpace(string(res.Stderr))
		}
		return nil, errors.New("git status: " + msg)
	}
	body := res.StatusBody()
	if body == nil {
		return nil, errors.New("the answer carries no status")
	}
	var dirty []string
	for _, e := range body.Entries {
		p := string(e.Path)
		if !protocol.PathInList(p, protocol.HarnessInjectedPaths) {
			dirty = append(dirty, p)
		}
	}
	return dirty, nil
}
