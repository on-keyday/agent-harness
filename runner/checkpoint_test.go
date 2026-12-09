package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

const ckTask = "0123456789abcdef0123456789abcdef"

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

// The checkpoint holds tracked edits and untracked files, and taking it moves
// nothing the agent or the operator can see: not HEAD, not the index, not the
// working tree.
func TestTakeCheckpointCapturesWorktreeAndTouchesNothing(t *testing.T) {
	repo := newTestRepo(t)
	gitRun(t, repo, "rm", "-q", "--cached", "a.txt") // a staged deletion
	writeFile(t, filepath.Join(repo, "a.txt"), "one\nedited\n")
	writeFile(t, filepath.Join(repo, "untracked.txt"), "u\n")
	writeFile(t, filepath.Join(repo, ".gitignore"), "*.log\n")
	writeFile(t, filepath.Join(repo, "noise.log"), "ignored\n")

	headBefore := gitOut(t, repo, "rev-parse", "HEAD")
	statusBefore := gitOut(t, repo, "status", "--porcelain", "--untracked-files=all")

	ref, err := takeCheckpoint(context.Background(), repo, ckTask)
	if err != nil {
		t.Fatal(err)
	}
	if want := checkpointRefPrefix + ckTask + "/1"; ref != want {
		t.Fatalf("ref = %q, want %q", ref, want)
	}
	if got := gitOut(t, repo, "show", ref+":a.txt"); got != "one\nedited" {
		t.Fatalf("a.txt in checkpoint = %q", got)
	}
	if got := gitOut(t, repo, "show", ref+":untracked.txt"); got != "u" {
		t.Fatalf("untracked.txt in checkpoint = %q", got)
	}
	if out := gitOut(t, repo, "ls-tree", "--name-only", ref); strings.Contains(out, "noise.log") {
		t.Fatalf("ignored file was captured: %q", out)
	}
	if got := gitOut(t, repo, "rev-parse", ref+"^"); got != headBefore {
		t.Fatalf("checkpoint parent = %s, want HEAD %s", got, headBefore)
	}
	if got := gitOut(t, repo, "rev-parse", "HEAD"); got != headBefore {
		t.Fatal("HEAD moved")
	}
	if got := gitOut(t, repo, "status", "--porcelain", "--untracked-files=all"); got != statusBefore {
		t.Fatalf("index or worktree changed:\nbefore %q\nafter  %q", statusBefore, got)
	}
	if out := gitOut(t, repo, "branch", "--list"); strings.Contains(out, "checkpoint") {
		t.Fatalf("a branch was created: %q", out)
	}
}

func TestTakeCheckpointSequenceAndPruning(t *testing.T) {
	repo := newTestRepo(t)
	n := checkpointKeep + 2
	for i := 1; i <= n; i++ {
		ref, err := takeCheckpoint(context.Background(), repo, ckTask)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(ref, "/"+strconv.Itoa(i)) {
			t.Fatalf("run %d got ref %q", i, ref)
		}
	}
	seqs, err := checkpointSeqs(context.Background(), repo, ckTask)
	if err != nil {
		t.Fatal(err)
	}
	if len(seqs) != checkpointKeep || seqs[0] != 3 || seqs[len(seqs)-1] != uint64(n) {
		t.Fatalf("seqs = %v, want %d..%d", seqs, 3, n)
	}
	// Another task's checkpoints are its own.
	if ref, err := takeCheckpoint(context.Background(), repo, "ff"+ckTask[2:]); err != nil || !strings.HasSuffix(ref, "/1") {
		t.Fatalf("other task: %q %v", ref, err)
	}
}

func TestTakeCheckpointLeavesOutLargeUntrackedFiles(t *testing.T) {
	repo := newTestRepo(t)
	big := filepath.Join(repo, "big.bin")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(checkpointMaxUntrackedBytes + 1); err != nil {
		t.Fatal(err)
	}
	f.Close()
	writeFile(t, filepath.Join(repo, "small.txt"), "s\n")

	ref, err := takeCheckpoint(context.Background(), repo, ckTask)
	if err != nil {
		t.Fatal(err)
	}
	names := gitOut(t, repo, "ls-tree", "--name-only", ref)
	if strings.Contains(names, "big.bin") || !strings.Contains(names, "small.txt") {
		t.Fatalf("tree names = %q", names)
	}
	if msg := gitOut(t, repo, "log", "-1", "--format=%B", ref); !strings.Contains(msg, "big.bin") {
		t.Fatalf("message does not name the skipped file:\n%s", msg)
	}
}

func TestIsCheckpointRev(t *testing.T) {
	for rev, want := range map[string]bool{
		"refs/harness/checkpoints/" + ckTask + "/3":   true,
		"harness/checkpoints/" + ckTask + "/3":        true,
		"refs/harness/checkpoints/" + ckTask + "/3~1": false,
		"refs/harness/checkpoints/" + ckTask:          false,
		"HEAD":                                        false,
	} {
		if got := isCheckpointRev(rev); got != want {
			t.Errorf("isCheckpointRev(%q) = %v, want %v", rev, got, want)
		}
	}
}

// The git view with a checkpoint as base shows what changed since, untracked
// files included on both sides. Plain `git diff <checkpoint>` reports a file
// that was untracked at checkpoint time as deleted and omits new ones.
func TestBuildGitResultDiffAgainstCheckpoint(t *testing.T) {
	repo := newTestRepo(t)
	writeFile(t, filepath.Join(repo, "old_untracked.txt"), "old\n")
	ref, err := takeCheckpoint(context.Background(), repo, ckTask)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, "a.txt"), "one\nby-this-run\n")
	writeFile(t, filepath.Join(repo, "new_untracked.txt"), "brand new\n")

	s := &Session{AllowedRoots: []string{repo}, NoWorktree: true}
	req := &protocol.RunnerGitQueryRequest{Kind: protocol.GitQueryKind_Diff, Target: protocol.GitDiffTarget_Worktree}
	req.SetBaseRev([]byte(ref))
	req.SetRepoPath([]byte(repo))
	res := s.buildGitResult(context.Background(), req)
	if res.Status != protocol.GitRunStatus_Ok {
		t.Fatalf("status = %v stderr %q", res.Status, res.Stderr)
	}
	text := string(res.Diff().Text)
	for _, want := range []string{"+by-this-run", "+brand new"} {
		if !strings.Contains(text, want) {
			t.Errorf("diff missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "old_untracked.txt") {
		t.Errorf("unchanged untracked file appears in the diff:\n%s", text)
	}
	if s := gitOut(t, repo, "status", "--porcelain"); !strings.Contains(s, "?? new_untracked.txt") {
		t.Errorf("the query changed the index: %q", s)
	}
}
