package runner

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The path checks of a git query describe the moment they ran. The task's
// agent owns the tree and can replace a directory on the path with a symlink
// right after them; these tests make that swap through the same hook the
// file-transfer tests use and require that the SWAP is not followed out of the
// worktree. (What a nested repository's own .git and config point git at is a
// different matter, and not closed: see runner/hostgit.)

// The worktree side of `git file`: d/f.txt is checked, then d becomes a
// symlink to a directory outside that also holds an f.txt.
func TestGitFileSwapAfterCheckStaysInWorktree(t *testing.T) {
	for _, mode := range swapModes {
		t.Run(mode, func(t *testing.T) {
			wt, _, swap := swapSetup(t, mode == "swapped-relative")
			gitRun(t, wt, "init", "-q", "-b", "main")
			s := &Session{AllowedRoots: []string{wt}, NoWorktree: true}
			hooked := false
			s.testHookAfterPathCheck = func() {
				hooked = true
				if mode != "control" {
					swap()
				}
			}
			req := &protocol.RunnerGitQueryRequest{Kind: protocol.GitQueryKind_File, Target: protocol.GitDiffTarget_Worktree}
			req.SetRepoPath([]byte(wt))
			req.SetPath([]byte("d/f.txt"))
			res := s.buildGitResult(context.Background(), req)
			if !hooked {
				t.Fatal("the hook did not run: the request was refused before the swap")
			}
			text := string(res.File().Text)
			if mode == "control" {
				if res.Status != protocol.GitRunStatus_Ok || text != swapInside {
					t.Fatalf("unswapped read: status %v text %q stderr %q", res.Status, text, res.Stderr)
				}
				return
			}
			if strings.Contains(text, swapSecret) || strings.Contains(string(res.Stderr), swapSecret) {
				t.Fatalf("the read followed the swapped-in symlink out of the worktree: %q", text)
			}
			if res.Status == protocol.GitRunStatus_Ok {
				t.Fatalf("a path through a symlink answered Ok with %q", text)
			}
		})
	}
}

// `git log --subrepo evil`: evil is checked to be a repository root inside the
// worktree, then becomes a symlink to a repository outside it.
func TestGitSubrepoSwapAfterCheckStaysInWorktree(t *testing.T) {
	for _, mode := range []string{"control", "swapped"} {
		t.Run(mode, func(t *testing.T) {
			outer := newTestRepo(t)
			newAgentRepo(t, filepath.Join(outer, "evil"))
			outside := filepath.Join(t.TempDir(), "outside")
			newAgentRepo(t, outside)
			gitRun(t, outside, "commit", "-q", "--allow-empty", "-m", "a commit of some other repository")
			if err := os.Symlink(outside, filepath.Join(t.TempDir(), "probe")); err != nil {
				t.Skipf("symlink create failed: %v", err)
			}

			s := &Session{AllowedRoots: []string{outer}, NoWorktree: true}
			hooked := false
			s.testHookAfterPathCheck = func() {
				hooked = true
				if mode == "control" {
					return
				}
				evil := filepath.Join(outer, "evil")
				if err := os.RemoveAll(evil); err != nil {
					t.Errorf("swap: %v", err)
				}
				if err := os.Symlink(outside, evil); err != nil {
					t.Errorf("swap: %v", err)
				}
			}
			res := s.buildGitResult(context.Background(), subrepoQuery(outer, "evil", protocol.GitQueryKind_Log, ""))
			if !hooked {
				t.Fatal("the hook did not run: the request was refused before the swap")
			}
			if mode == "control" {
				if res.Status != protocol.GitRunStatus_Ok || len(res.Log().Commits) != 1 {
					t.Fatalf("unswapped log: status %v commits %d stderr %q", res.Status, len(res.Log().Commits), res.Stderr)
				}
				return
			}
			for _, c := range res.Log().Commits {
				if strings.Contains(string(c.Subject), "some other repository") {
					t.Fatalf("the query answered about a repository outside the worktree: %q", c.Subject)
				}
			}
			if res.Status != protocol.GitRunStatus_SubrepoInvalid {
				t.Fatalf("status = %v, want subrepo_invalid", res.Status)
			}
		})
	}
}

// On Linux git is handed the directory that was opened, not its path, so a
// swap that lands after enterSubrepo returned is not followed either. That
// window is the one the other platforms keep.
func TestEnterSubrepoHoldsTheDirectoryItOpened(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux starts git in a directory descriptor")
	}
	outer := newTestRepo(t)
	evil := filepath.Join(outer, "evil")
	newAgentRepo(t, evil)
	outside := filepath.Join(t.TempDir(), "outside")
	newAgentRepo(t, outside)
	gitRun(t, outside, "commit", "-q", "--allow-empty", "-m", "a commit of some other repository")

	dir, release, err := enterSubrepo(outer, "evil")
	if err != nil {
		t.Fatalf("enterSubrepo: %v", err)
	}
	defer release()
	if dir == evil {
		t.Skip("/proc is not usable here; enterSubrepo fell back to the path")
	}
	// The agent moves the real directory aside and puts a symlink in its place.
	if err := os.Rename(evil, evil+".moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, evil); err != nil {
		t.Fatal(err)
	}
	req := &protocol.RunnerGitQueryRequest{Kind: protocol.GitQueryKind_Log}
	argv, _ := gitArgv(req, "HEAD", true)

	// Control: the path now leads outside.
	out, stderr, _, st := runGitQuery(context.Background(), evil, argv, 1<<20)
	if st != protocol.GitRunStatus_Ok || !strings.Contains(string(out), "some other repository") {
		t.Fatalf("control: git at the swapped path did not reach the outside repository: %v %q", st, stderr)
	}
	out, stderr, _, st = runGitQuery(context.Background(), dir, argv, 1<<20)
	if st != protocol.GitRunStatus_Ok {
		t.Fatalf("git in the held directory: %v %q", st, stderr)
	}
	if strings.Contains(string(out), "some other repository") || !strings.Contains(string(out), "agent commit") {
		t.Fatalf("git in the held directory answered about another repository:\n%s", out)
	}
}
