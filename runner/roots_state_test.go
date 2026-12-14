package runner

import (
	"context"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func rootsAt(paths ...string) RootsConfig {
	var c RootsConfig
	for _, p := range paths {
		c.Roots = append(c.Roots, Root{Path: p, Worktree: true, Inject: true})
	}
	return c
}

// Roots-reload spec §5.2: every connection's hello reads the current
// configuration, not the one the process started with.
func TestHelloFollowsRootsState(t *testing.T) {
	st := NewRootsState(rootsAt("/a"), 4)
	cfg := Config{RootsState: st}
	if h := buildRunnerHello(cfg); len(h.AllowedRoots) != 1 || h.MaxTasks != 4 {
		t.Fatalf("first hello: roots %d max %d", len(h.AllowedRoots), h.MaxTasks)
	}
	next := rootsAt("/a", "/b")
	next.MaxTasks = 9
	st.Store(next)
	if h := buildRunnerHello(cfg); len(h.AllowedRoots) != 2 || h.MaxTasks != 9 {
		t.Fatalf("after Store: roots %d max %d", len(h.AllowedRoots), h.MaxTasks)
	}
	st.Store(rootsAt("/a"))
	if h := buildRunnerHello(cfg); h.MaxTasks != 4 {
		t.Fatalf("a file without max_tasks: max %d, want the flag's 4", h.MaxTasks)
	}
}

func TestSessionGatesFollowRootsState(t *testing.T) {
	st := NewRootsState(rootsAt("/a"), 1)
	s := &Session{rootsState: st}
	if s.repoAllowed("/b") {
		t.Fatal("/b allowed before it is a root")
	}
	st.Store(rootsAt("/a", "/b"))
	if !s.repoAllowed("/b") {
		t.Fatal("/b refused after it was added")
	}
	st.Store(rootsAt("/b"))
	if s.repoAllowed("/a") {
		t.Fatal("/a allowed after it was removed")
	}
}

// Roots-reload R11: a removed root stops new work only; a task the runner
// still holds keeps its requests, a task it does not hold is refused.
func TestRemovedRootHeldTaskKeepsRequests(t *testing.T) {
	repo := newTestRepo(t)
	st := NewRootsState(rootsAt(repo, "/other"), 1)
	s := &Session{rootsState: st, reg: NewTaskRegistry()}
	held := protocol.TaskID{Id: [16]byte{0xaa}}
	other := protocol.TaskID{Id: [16]byte{0xbb}}
	s.reg.putUnlessCancelled(hex.EncodeToString(held.Id[:]), &taskEntry{repoPath: repo, mode: taskMode{noWorktree: true}})
	st.Store(rootsAt("/other"))

	git := func(id protocol.TaskID) protocol.GitRunStatus {
		req := &protocol.RunnerGitQueryRequest{Kind: protocol.GitQueryKind_Status, TaskId: id}
		req.SetRepoPath([]byte(repo))
		req.SetModePresent(true)
		req.SetNoWorktree(true)
		return s.buildGitResult(context.Background(), req).Status
	}
	if st := git(held); st != protocol.GitRunStatus_Ok {
		t.Fatalf("held task's git query on a removed root: %v", st)
	}
	if st := git(other); st != protocol.GitRunStatus_RepoNotAllowed {
		t.Fatalf("a task not held on a removed root: %v, want repo_not_allowed", st)
	}
	if !s.heldOrRoot(repo, hex.EncodeToString(held.Id[:])) || s.heldOrRoot(repo, hex.EncodeToString(other.Id[:])) {
		t.Fatal("heldOrRoot (the exec gate) disagrees")
	}
	tr := func(id protocol.TaskID) string {
		r := &protocol.RunnerTranscriptRequest{Op: protocol.TranscriptOp_Sessions, TaskId: id}
		r.SetRepoPath([]byte(repo))
		res, _ := s.transcriptAnswer(context.Background(), r)
		return string(res.Message)
	}
	if m := tr(held); strings.Contains(m, "not one of this runner's roots") {
		t.Fatalf("held task's transcript refused: %q", m)
	}
	if m := tr(other); !strings.Contains(m, "not one of this runner's roots") {
		t.Fatalf("a task not held: %q, want the not-a-root refusal", m)
	}
}
