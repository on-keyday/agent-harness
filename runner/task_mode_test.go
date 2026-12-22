package runner

import (
	"bytes"
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/trsf"
)

// Roots-file spec D12: a worktree root must be the top of a git work tree
// with a commit, checked at each open (no cache).
func TestWorktreeRootProblem(t *testing.T) {
	plain := t.TempDir()
	if p := worktreeRootProblem(plain); !strings.Contains(p, "not a git repository") {
		t.Fatalf("plain dir: %q", p)
	}
	gitRun(t, plain, "init", "-q", "-b", "main")
	if p := worktreeRootProblem(plain); !strings.Contains(p, "no commit") {
		t.Fatalf("repo without a commit: %q", p)
	}
	if err := os.WriteFile(filepath.Join(plain, "a"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, plain, "add", "a")
	gitRun(t, plain, "commit", "-q", "-m", "x")
	if p := worktreeRootProblem(plain); p != "" {
		t.Fatalf("repo with a commit, after git init without a restart: %q", p)
	}
	sub := filepath.Join(plain, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if p := worktreeRootProblem(sub); !strings.Contains(p, "not its top") {
		t.Fatalf("subdirectory of a repo: %q", p)
	}
	if p := worktreeRootProblem(filepath.Join(plain, ".git")); !strings.Contains(p, "not a git work tree or a bare repository") {
		t.Fatalf("a work tree's .git directory: %q", p)
	}

	// A bare repo has no work tree, so --show-toplevel fails in it; it is
	// still a repo `git worktree add` serves.
	bare := filepath.Join(t.TempDir(), "bare.git")
	gitRun(t, filepath.Dir(bare), "clone", "-q", "--bare", plain, bare)
	if p := worktreeRootProblem(bare); p != "" {
		t.Fatalf("bare repo with a commit: %q", p)
	}
	// git finds a bare repo from a directory inside it too.
	if p := worktreeRootProblem(filepath.Join(bare, "refs")); !strings.Contains(p, "not its top") {
		t.Fatalf("subdirectory of a bare repo: %q", p)
	}
	emptyBare := filepath.Join(t.TempDir(), "empty.git")
	gitRun(t, filepath.Dir(emptyBare), "init", "-q", "--bare", "-b", "main", emptyBare)
	if p := worktreeRootProblem(emptyBare); !strings.Contains(p, "no commit") {
		t.Fatalf("bare repo without a commit: %q", p)
	}
}

func TestOpenExecOnBareRepoRoot(t *testing.T) {
	bare := filepath.ToSlash(filepath.Join(t.TempDir(), "bare.git"))
	gitRun(t, filepath.Dir(bare), "clone", "-q", "--bare", newTestRepo(t), bare)
	s := &Session{Roots: []Root{{Path: bare, Worktree: true, Inject: true}}}
	ms, _ := openOn(t, s, bare, nil)
	var started string
	for _, raw := range ms.sent {
		msg := decodeRunnerMsg(t, raw)
		switch msg.Kind {
		case protocol.RunnerMessageType_TaskStarted:
			started = string(msg.TaskStarted().WorktreeDir)
		case protocol.RunnerMessageType_TaskFinished:
			// The agent's own exit through the test's no-op stream is not
			// this test's; only a refusal of the root is.
			if em := msg.TaskFinished().ErrorMessage; bytes.Contains(em, []byte("worktree")) {
				t.Fatalf("open on a bare repo root ended with %q", em)
			}
		}
	}
	if want := filepath.Join(bare, ".harness-worktrees"); filepath.Dir(started) != want {
		t.Fatalf("TaskStarted dir = %q, want one under %s", started, want)
	}
}

func TestModeForFallsBackToRoot(t *testing.T) {
	s := &Session{Roots: []Root{{Path: "/w", Worktree: true, Inject: true}, {Path: "/n", Worktree: false, Inject: true}}}
	if m := s.modeFor("/n", false, false, false); !m.noWorktree || !m.inject {
		t.Fatalf("no presence bit on /n: %+v, want the root's", m)
	}
	if m := s.modeFor("/w", true, true, false); !m.noWorktree || m.inject {
		t.Fatalf("presence bit on /w: %+v, want the request's", m)
	}
	// A session configured the old way: one mode for every root.
	old := &Session{AllowedRoots: []string{"/r"}, NoWorktree: true}
	if m := old.modeFor("/r", false, false, false); !m.noWorktree || m.inject {
		t.Fatalf("--no-worktree session: %+v", m)
	}
}

func TestGitSourceFollowsRequestMode(t *testing.T) {
	repo := newTestRepo(t)
	s := &Session{Roots: []Root{{Path: repo, Worktree: true, Inject: true}}}
	req := &protocol.RunnerGitQueryRequest{Kind: protocol.GitQueryKind_Status}
	req.SetRepoPath([]byte(repo))
	// The root makes worktrees and this task has none: nothing to read.
	if res := s.buildGitResult(context.Background(), req); res.Status != protocol.GitRunStatus_NoSource {
		t.Fatalf("worktree mode without a worktree: %v", res.Status)
	}
	// The task's recorded mode says it ran in the repo itself.
	req.SetModePresent(true)
	req.SetNoWorktree(true)
	if res := s.buildGitResult(context.Background(), req); res.Status != protocol.GitRunStatus_Ok {
		t.Fatalf("recorded no-worktree: %v %q", res.Status, res.Stderr)
	}
}

func TestTranscriptSharedFollowsRequestMode(t *testing.T) {
	f := newTranscriptFixture(t)
	f.s.Roots = []Root{{Path: f.repo, Worktree: true, Inject: true}}
	f.claudeSession(t, f.repo, "s1", "")
	r := f.req(protocol.TranscriptOp_Sessions, "", "")
	r.SetModePresent(true)
	r.SetNoWorktree(true)
	res, _ := f.s.transcriptAnswer(context.Background(), r)
	if rows := res.Sessions(); rows == nil || len(rows.Sessions) != 1 || !rows.Sessions[0].Shared() {
		t.Fatalf("a task recorded worktree-less is not read in the repo itself: %v %q %+v", res.Status, res.Message, rows)
	}
}

func TestExecRunDirFollowsRequestMode(t *testing.T) {
	repo := t.TempDir()
	s := &Session{Roots: []Root{{Path: repo, Worktree: true, Inject: true}}}
	if dir, ok := s.execRunDir(repo, "ab", true); !ok || dir != repo {
		t.Fatalf("recorded no-worktree: %q %v, want the repo", dir, ok)
	}
	if _, ok := s.execRunDir(repo, "ab", false); ok {
		t.Fatal("worktree mode found a worktree that does not exist")
	}
}

func TestFileTransferUsesOpenedMode(t *testing.T) {
	s := &Session{Roots: []Root{{Path: "/r", Worktree: true, Inject: true}}, reg: NewTaskRegistry()}
	s.reg.putUnlessCancelled("t1", &taskEntry{repoPath: "/r", mode: taskMode{noWorktree: true}})
	if got := s.worktreeDirFor("t1"); got != "/r" {
		t.Fatalf("worktreeDirFor = %q, want the repo (the task opened without a worktree)", got)
	}
}

// Review Focus 5: a root taken out of the file refuses requests for it, with
// or without a recorded mode.
func TestRemovedRootRefused(t *testing.T) {
	repo := newTestRepo(t)
	s := &Session{Roots: []Root{{Path: "/elsewhere", Worktree: true, Inject: true}}}
	req := &protocol.RunnerGitQueryRequest{Kind: protocol.GitQueryKind_Status}
	req.SetRepoPath([]byte(repo))
	req.SetModePresent(true)
	req.SetNoWorktree(true)
	if res := s.buildGitResult(context.Background(), req); res.Status != protocol.GitRunStatus_RepoNotAllowed {
		t.Fatalf("status = %v, want repo_not_allowed", res.Status)
	}
}

func openOn(t *testing.T, s *Session, repo string, mode *protocol.TaskWorkMode) (*mockSender, *noopBidiStream) {
	t.Helper()
	ms := &mockSender{}
	const streamID trsf.StreamID = 77
	stream := &noopBidiStream{streamID: streamID}
	s.Sender = ms
	s.Streams = &fakeBidiLookup{streams: map[trsf.StreamID]trsf.BidirectionalStream{streamID: stream}}
	s.Now = time.Now
	s.Profiles = singleProfile(t, "/bin/true")
	oer := &protocol.OpenExecRunnerRequest{TaskId: protocol.TaskID{Id: [16]byte{0x77}}, StreamId: uint64(streamID)}
	oer.SetRepoPath([]byte(repo))
	if mode != nil {
		oer.SetModePresent(true)
		oer.SetMode(*mode)
	}
	s.handleOpenExec(context.Background(), oer)
	return ms, stream
}

func TestOpenExecRefusesBadWorktreeRoot(t *testing.T) {
	repo := filepath.ToSlash(t.TempDir()) // not a repository
	s := &Session{Roots: []Root{{Path: repo, Worktree: true, Inject: true}}}
	ms, _ := openOn(t, s, repo, nil)
	tf := lastFinished(t, ms)
	if !bytes.Contains(tf.ErrorMessage, []byte("worktree_unavailable")) || !bytes.Contains(tf.ErrorMessage, []byte("not a git repository")) {
		t.Fatalf("ErrorMessage = %q", tf.ErrorMessage)
	}
	if _, err := os.Stat(filepath.Join(repo, ".harness-worktrees")); !os.IsNotExist(err) {
		t.Fatalf(".harness-worktrees was created before the refusal: %v", err)
	}
}

func TestOpenExecFollowsRequestMode(t *testing.T) {
	repo := newTestRepo(t)
	s := &Session{Roots: []Root{{Path: repo, Worktree: true, Inject: true}}}
	var m protocol.TaskWorkMode
	m.SetNoWorktree(true)
	ms, _ := openOn(t, s, repo, &m)
	var started string
	for _, raw := range ms.sent {
		if msg := decodeRunnerMsg(t, raw); msg.Kind == protocol.RunnerMessageType_TaskStarted {
			started = string(msg.TaskStarted().WorktreeDir)
		}
	}
	if started != repo {
		t.Fatalf("TaskStarted dir = %q, want the repo (the recorded mode says no worktree)", started)
	}
	if _, err := os.Stat(filepath.Join(repo, ".claude", "settings.json")); !os.IsNotExist(err) {
		t.Fatalf("settings written although the recorded mode does not inject: %v", err)
	}
}

func TestHelloDeclaresRootModes(t *testing.T) {
	cfg := Config{Roots: []Root{{Path: "/a", Worktree: true, Inject: true}, {Path: "/b", Worktree: false, Inject: true}}}
	h := buildRunnerHello(cfg)
	modes := h.RootModes()
	if !h.RootModesPresent() || modes == nil || len(*modes) != 2 {
		t.Fatalf("root modes = %v", modes)
	}
	if (*modes)[0].NoWorktree() || !(*modes)[0].Inject() || !(*modes)[1].NoWorktree() || !(*modes)[1].Inject() {
		t.Fatalf("root modes = %+v", *modes)
	}
	if !h.SkillsInjected() {
		t.Fatal("every root injects, but the hello says the runner does not")
	}
	cfg.Roots[1].Inject = false
	if h2 := buildRunnerHello(cfg); h2.SkillsInjected() {
		t.Fatal("a root that does not inject, but the hello says every root does")
	}
	// A --roots runner declares the same modes for every root.
	old := buildRunnerHello(Config{AllowedRoots: []string{"/r"}, NoWorktree: true})
	if m := old.RootModes(); !old.RootModesPresent() || m == nil || !(*m)[0].NoWorktree() || (*m)[0].Inject() {
		t.Fatalf("--no-worktree runner's root modes = %v", m)
	}
}

// Every runner-wide reader of the worktree flags is one of the functions
// that turn them into roots; anything else would decide a task's mode by the
// runner instead of by the task (roots-file spec D8).
func TestNoRunnerWideModeReaders(t *testing.T) {
	allowed := map[string]bool{"roots": true, "modeFor": true, "rootsOf": true}
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi os.FileInfo) bool { return !strings.HasSuffix(fi.Name(), "_test.go") }, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, pkg := range pkgs {
		for name, f := range pkg.Files {
			for _, d := range f.Decls {
				fd, ok := d.(*ast.FuncDecl)
				if !ok || fd.Body == nil {
					continue
				}
				ast.Inspect(fd.Body, func(n ast.Node) bool {
					sel, ok := n.(*ast.SelectorExpr)
					if !ok || (sel.Sel.Name != "NoWorktree" && sel.Sel.Name != "ForceInjectHarnessSettings") {
						return true
					}
					if id, ok := sel.X.(*ast.Ident); ok && (id.Name == "req" || id.Name == "m" || id.Name == "oer") {
						return true // the request's own field accessor
					}
					if !allowed[fd.Name.Name] {
						t.Errorf("%s: %s reads %s; decide by the task's mode (modeFor) or the roots (roots/rootsOf)", name, fd.Name.Name, sel.Sel.Name)
					}
					return true
				})
			}
		}
	}
}
