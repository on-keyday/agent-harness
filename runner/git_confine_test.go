package runner

import (
	"context"
	"debug/elf"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/internal/landlock"
	"github.com/on-keyday/agent-harness/runner/hostgit"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// What no command-line override reaches: a filter or diff driver is named by
// the repository, and git's own child in a submodule takes no flag from here.
// These tests are about the confinement the runner's git runs in
// (runner/hostgit/confine_linux.go). As in git_untrusted_config_test.go each
// has a control: plain git, on the same fixture, does run the command or does
// answer with the outside file.

// needConfinement skips where the host cannot confine git: what is tested is
// then documented not to hold (docs/sandbox-security.md). Where the kernel can
// and the confinement still is not had, that is the defect: skipping then
// would turn every test here green on the day it breaks.
func needConfinement(t *testing.T) {
	t.Helper()
	exec, reads := hostgit.Confinement()
	if exec != "" || reads != "" {
		if landlock.ABI() > 0 && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64") {
			t.Fatalf("this kernel has Landlock, but git is not confined: %s / %s", exec, reads)
		}
		t.Skipf("git cannot be confined on this host: %s / %s", exec, reads)
	}
}

// plantCleanFilter makes every path of repo go through script as a clean
// filter, from files only the repository's own git directory holds.
func plantCleanFilter(t *testing.T, repo, key, script string) {
	t.Helper()
	gitRun(t, repo, "config", "filter.planted."+key, script)
	if err := os.MkdirAll(filepath.Join(repo, ".git", "info"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".git", "info", "attributes"), []byte("* filter=planted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// plantInside copies script into dir. The agent's files are inside its
// worktree; one outside would be refused for where it is.
func plantInside(t *testing.T, dir, script string) string {
	t.Helper()
	b, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(dir, "planted.sh")
	if err := os.WriteFile(inside, b, 0o755); err != nil {
		t.Fatal(err)
	}
	return inside
}

// A repository nested in the worktree, asked about with --subrepo.
func TestSubrepoStatusRunsNoFilterDriver(t *testing.T) {
	needConfinement(t)
	for _, key := range []string{"clean", "process"} {
		t.Run(key, func(t *testing.T) {
			script, fired := plantedCommand(t)
			outer := newTestRepo(t)
			sub := filepath.Join(outer, "evil")
			newAgentRepo(t, sub)
			plantCleanFilter(t, sub, key, plantInside(t, filepath.Join(sub, ".git"), script))

			staleStat(t, sub)
			fired()
			plainGit(sub, "status", "--porcelain")
			if !fired() {
				t.Fatal("control: plain `git status` did not run the filter driver")
			}

			staleStat(t, sub)
			s := &Session{AllowedRoots: []string{outer}, NoWorktree: true}
			res := s.buildGitResult(context.Background(), subrepoQuery(outer, "evil", protocol.GitQueryKind_Status, ""))
			if fired() {
				t.Fatalf("the query ran the filter driver (status %v)", res.Status)
			}
			if res.Status != protocol.GitRunStatus_Ok {
				t.Fatalf("status = %v stderr %q", res.Status, res.Stderr)
			}
			if n := len(res.StatusBody().Entries); n != 0 {
				t.Fatalf("an unchanged file is reported changed: %+v", res.StatusBody().Entries)
			}
		})
	}
}

// The same driver through a gitlink: a status of the worktree, and the one the
// runner makes by itself when the task ends. What the agent left uncommitted
// inside the nested repository must survive that.
func TestTaskEndRunsNoFilterDriverOfAStagedNestedRepo(t *testing.T) {
	needConfinement(t)
	for _, committed := range []bool{false, true} {
		name := map[bool]string{false: "staged", true: "committed"}[committed]
		t.Run(name, func(t *testing.T) {
			script, fired := plantedCommand(t)
			repo, wt, idHex := newTaskWorktree(t, 0x41)
			evil := filepath.Join(wt, "evil")
			newAgentRepo(t, evil)
			gitRun(t, wt, "add", "evil")
			if committed {
				gitRun(t, wt, "commit", "-q", "-m", "gitlink")
			}
			plantCleanFilter(t, evil, "clean", script)

			staleStat(t, evil)
			fired()
			plainGit(wt, "status", "--porcelain")
			if !fired() {
				t.Fatal("control: plain `git status` in the worktree did not run the nested repository's filter driver")
			}

			staleStat(t, evil)
			s := &Session{AllowedRoots: []string{repo}}
			if res := statusOf(s, repo, idHex); res.Status != protocol.GitRunStatus_Ok {
				t.Fatalf("status = %v stderr %q", res.Status, res.Stderr)
			}
			if fired() {
				t.Fatal("the status query ran the nested repository's filter driver")
			}

			// Uncommitted work in the nested repository, and nowhere else.
			work := filepath.Join(evil, "f.txt")
			if err := os.WriteFile(work, []byte("one\nnot committed\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			wm := s.getWorktreeManager(repo)
			r := wm.RemoveIfClean(idHex, nil)
			if fired() {
				t.Fatal("RemoveIfClean ran the nested repository's filter driver")
			}
			if r.Removed {
				t.Fatal("RemoveIfClean removed uncommitted work inside a nested repository")
			}
			if b, err := os.ReadFile(work); err != nil || !strings.Contains(string(b), "not committed") {
				t.Fatalf("the uncommitted work is gone: %q %v", b, err)
			}

			if committed {
				// Control for the cleanup: with that work gone the worktree is
				// clean, gitlink and planted driver included, and is removed.
				if err := os.WriteFile(work, []byte("one\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				if r := wm.RemoveIfClean(idHex, nil); !r.Removed {
					t.Fatalf("a clean worktree holding a gitlink was not removed: %+v", r)
				}
			}
		})
	}
}

// newGitlinkRepo is a repository whose committed submodule "sub" has since
// gained the file d/evil, holding evil and one more line that is not committed.
// That line matters: git gives a diff driver the file itself only when the
// submodule's work tree is what it compares. From a clean submodule it would
// write a temporary file first, and the confinement refuses that write, so a
// driver that is let start would not be seen to.
func newGitlinkRepo(t *testing.T, evil []byte) (outer, sub string) {
	t.Helper()
	outer = newTestRepo(t)
	sub = filepath.Join(outer, "sub")
	newAgentRepo(t, sub)
	gitRun(t, outer, "add", "sub")
	gitRun(t, outer, "commit", "-q", "-m", "gitlink")
	if err := os.MkdirAll(filepath.Join(sub, "d"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "d", "evil"), evil, 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, sub, "add", "d/evil")
	gitRun(t, sub, "commit", "-q", "-m", "evil")
	if err := os.WriteFile(filepath.Join(sub, "d", "evil"), append(evil[:len(evil):len(evil)], "dirty\n"...), 0o755); err != nil {
		t.Fatal(err)
	}
	return outer, sub
}

func submoduleDiff(repo string) *protocol.RunnerGitQueryRequest {
	req := &protocol.RunnerGitQueryRequest{Kind: protocol.GitQueryKind_Diff, Target: protocol.GitDiffTarget_Worktree}
	req.SetRepoPath([]byte(repo))
	req.SetSubmoduleDiff(true)
	return req
}

// diff --submodule=diff starts a second git inside the submodule, which gets
// neither --no-ext-diff nor --no-textconv.
func TestSubmoduleDiffRunsNoDiffDriver(t *testing.T) {
	needConfinement(t)
	for _, key := range []string{"diff.external", "diff.planted.command", "diff.planted.textconv"} {
		t.Run(key, func(t *testing.T) {
			script, fired := plantedCommand(t)
			outer, sub := newGitlinkRepo(t, []byte("text\n"))
			gitRun(t, sub, "config", key, plantInside(t, filepath.Join(sub, ".git"), script))
			if err := os.WriteFile(filepath.Join(sub, ".git", "info", "attributes"), []byte("* diff=planted\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			fired()
			plainGit(outer, "diff", "--no-ext-diff", "--no-textconv", "--submodule=diff")
			if !fired() {
				t.Fatal("control: plain git did not run the submodule's diff driver")
			}
			s := &Session{AllowedRoots: []string{outer}, NoWorktree: true}
			res := s.buildGitResult(context.Background(), submoduleDiff(outer))
			if fired() {
				t.Fatalf("the diff ran the submodule's driver (status %v)", res.Status)
			}
		})
	}
}

// The ELF interpreter has to be executable for any dynamically linked git to
// start, and run by name it loads whatever file it is given. git starts a diff
// driver without a shell and with the changed path as its first argument, so
// "diff.external = <the interpreter>" runs a program out of the submodule.
func TestSubmoduleDiffDoesNotRunTheInterpreterOnAnAgentsFile(t *testing.T) {
	needConfinement(t)
	echo, err := exec.LookPath("echo")
	if err != nil {
		t.Skip("no echo to plant")
	}
	program, err := os.ReadFile(echo)
	if err != nil {
		t.Fatal(err)
	}
	interp := elfInterpreter(echo)
	if interp == "" {
		t.Skipf("%s has no interpreter", echo)
	}
	outer, sub := newGitlinkRepo(t, program)
	gitRun(t, sub, "config", "diff.external", interp)
	// The planted echo prints the arguments git gives a driver for a new file.
	const ran = "/dev/null . . d/evil "

	cmd := exec.Command("git", "diff", "--no-ext-diff", "--submodule=diff")
	cmd.Dir = outer
	if out, _ := cmd.Output(); !strings.Contains(string(out), ran) {
		t.Skipf("control: the interpreter did not run the planted program here:\n%q", out)
	}
	s := &Session{AllowedRoots: []string{outer}, NoWorktree: true}
	res := s.buildGitResult(context.Background(), submoduleDiff(outer))
	if text := string(res.Diff().Text) + string(res.Stderr); strings.Contains(text, ran) {
		t.Fatalf("the diff ran a program out of the submodule: %q", text)
	}
}

func elfInterpreter(path string) string {
	f, err := elf.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	for _, p := range f.Progs {
		if p.Type == elf.PT_INTERP {
			b, _ := io.ReadAll(p.Open())
			return strings.TrimRight(string(b), "\x00")
		}
	}
	return ""
}

const outsideSecret = "SECRET-OUTSIDE-THE-WORKTREE"

// A nested repository says where its work tree, its git directory and its
// objects are. A query about it must not answer with files the worktree does
// not hold.
func TestNestedRepoCannotPointAQueryOutsideTheWorktree(t *testing.T) {
	needConfinement(t)
	// outside is a directory of the host with a file and a repository in it.
	setup := func(t *testing.T) (outer, sub, outside string) {
		outer = newTestRepo(t)
		sub = filepath.Join(outer, "evil")
		newAgentRepo(t, sub)
		outside = t.TempDir()
		newAgentRepo(t, outside)
		if err := os.WriteFile(filepath.Join(outside, "f.txt"), []byte(outsideSecret+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		gitRun(t, outside, "add", "f.txt")
		gitRun(t, outside, "commit", "-q", "-m", outsideSecret)
		return outer, sub, outside
	}
	query := func(outer string, kind protocol.GitQueryKind, rev string) protocol.GitQueryResult {
		s := &Session{AllowedRoots: []string{outer}, NoWorktree: true}
		return s.buildGitResult(context.Background(), subrepoQuery(outer, "evil", kind, rev))
	}
	leaks := func(t *testing.T, what string, res protocol.GitQueryResult) {
		t.Helper()
		text := string(res.Stderr)
		switch {
		case res.Status != protocol.GitRunStatus_Ok:
		case res.Kind == protocol.GitQueryKind_Log:
			for _, c := range res.Log().Commits {
				text += string(c.Subject)
			}
		case res.Kind == protocol.GitQueryKind_Show:
			text += string(res.Show().Text)
		default:
			text += string(res.Diff().Text)
		}
		if strings.Contains(text, outsideSecret) {
			t.Fatalf("%s: the answer holds what is outside the worktree: %q", what, text)
		}
	}
	control := func(t *testing.T, dir string, args ...string) {
		t.Helper()
		if out := gitIn(t, dir, args...); !strings.Contains(out, outsideSecret) {
			t.Fatalf("control: plain git did not reach outside: %q", out)
		}
	}

	t.Run("core.worktree", func(t *testing.T) {
		outer, sub, outside := setup(t)
		gitRun(t, sub, "config", "core.worktree", outside)
		control(t, sub, "diff")
		leaks(t, "diff", query(outer, protocol.GitQueryKind_Diff, ""))
	})
	t.Run("core.worktree through a gitlink", func(t *testing.T) {
		outer, sub, outside := setup(t)
		gitRun(t, outer, "add", "evil")
		gitRun(t, sub, "config", "core.worktree", outside)
		control(t, outer, "diff", "--submodule=diff")
		s := &Session{AllowedRoots: []string{outer}, NoWorktree: true}
		leaks(t, "diff --submodule=diff", s.buildGitResult(context.Background(), submoduleDiff(outer)))

		// A plain diff does not enter the gitlink because a config prefers it.
		gitRun(t, outer, "config", "diff.submodule", "diff")
		control(t, outer, "diff")
		plain := submoduleDiff(outer)
		plain.SetSubmoduleDiff(false)
		leaks(t, "diff under diff.submodule=diff", s.buildGitResult(context.Background(), plain))
	})
	t.Run("a .git file", func(t *testing.T) {
		outer, sub, outside := setup(t)
		if err := os.RemoveAll(filepath.Join(sub, ".git")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sub, ".git"), []byte("gitdir: "+filepath.Join(outside, ".git")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		control(t, sub, "log", "--format=%s")
		leaks(t, "log", query(outer, protocol.GitQueryKind_Log, ""))
	})
	t.Run("alternates", func(t *testing.T) {
		outer, sub, outside := setup(t)
		alt := filepath.Join(sub, ".git", "objects", "info", "alternates")
		if err := os.MkdirAll(filepath.Dir(alt), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(alt, []byte(filepath.Join(outside, ".git", "objects")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		rev := gitHead(t, outside)
		control(t, sub, "show", rev)
		leaks(t, "show", query(outer, protocol.GitQueryKind_Show, rev))
	})
	t.Run("control: a file of its own", func(t *testing.T) {
		outer, sub, _ := setup(t)
		if err := os.WriteFile(filepath.Join(sub, "f.txt"), []byte("one\nedited\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		res := query(outer, protocol.GitQueryKind_Diff, "")
		if res.Status != protocol.GitRunStatus_Ok || !strings.Contains(string(res.Diff().Text), "+edited") {
			t.Fatalf("status %v text %q stderr %q", res.Status, res.Diff().Text, res.Stderr)
		}
	})
}

// What the confinement costs: the operator's own filter does not run either.
// Where the index does not vouch for a file's stat information, a required
// filter (git-lfs is one) fails the status and an optional one makes the file
// read as modified. The worktree is kept in both, never removed for it, and
// HARNESS_HOST_GIT_UNCONFINED=1 gives the filter back.
func TestAnOperatorsFilterMakesAWorktreeKeptNotRemoved(t *testing.T) {
	needConfinement(t)
	for _, required := range []string{"true", "false"} {
		t.Run("required="+required, func(t *testing.T) {
			repo := newTestRepo(t)
			gitRun(t, repo, "config", "filter.upper.clean", "tr a-z A-Z")
			gitRun(t, repo, "config", "filter.upper.smudge", "tr A-Z a-z")
			gitRun(t, repo, "config", "filter.upper.required", required)
			for name, body := range map[string]string{".gitattributes": "big.bin filter=upper\n", "big.bin": "content\n"} {
				if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			gitRun(t, repo, "add", ".")
			gitRun(t, repo, "commit", "-q", "-m", "filtered")
			_, idHex := newTaskID(0x42)
			s := &Session{AllowedRoots: []string{repo}}
			wm := s.getWorktreeManager(repo)
			wt, err := wm.Create(idHex)
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			big := filepath.Join(wt, "big.bin")
			if b, _ := os.ReadFile(big); string(b) != "content\n" {
				t.Fatalf("the smudge filter did not run when the worktree was made: %q", b)
			}

			staleStatOf(t, big)
			res := statusOf(s, repo, idHex)
			r := wm.RemoveIfClean(idHex, nil)
			if r.Removed {
				t.Fatal("the worktree was removed on a status whose filter was refused")
			}
			if required == "true" {
				if res.Status != protocol.GitRunStatus_GitFailed || !strings.Contains(string(res.Stderr), "tr a-z A-Z") ||
					!strings.Contains(string(res.Stderr), "HARNESS_HOST_GIT_UNCONFINED") {
					t.Fatalf("status = %v stderr %q, want a failure naming the filter and the way to allow it", res.Status, res.Stderr)
				}
				if r.StatusErr == nil {
					t.Fatalf("RemoveIfClean: %+v, want a status error", r)
				}
			} else if !statusHasPath(res, "big.bin") || len(r.DirtyPaths) != 1 {
				t.Fatalf("status = %v %+v, RemoveIfClean %+v, want big.bin modified", res.Status, res.StatusBody().Entries, r)
			}

			t.Setenv("HARNESS_HOST_GIT_UNCONFINED", "1")
			if r := wm.RemoveIfClean(idHex, nil); !r.Removed {
				t.Fatalf("unconfined: %+v, want the worktree removed", r)
			}
		})
	}
}

// enterSubrepo hands git a descriptor, but git asks the kernel for its path
// and works from that string: a symlink put there during git's start is
// followed. Under the read limit it leads nowhere.
func TestASubrepoSwappedForALinkWhileGitStartsIsNotRead(t *testing.T) {
	needConfinement(t)
	outer := newTestRepo(t)
	outside := t.TempDir()
	newAgentRepo(t, outside)
	evil := filepath.Join(outer, "evil")
	if err := os.Symlink(outside, evil); err != nil {
		t.Fatal(err)
	}
	argv, _ := gitArgv(&protocol.RunnerGitQueryRequest{Kind: protocol.GitQueryKind_Log}, "HEAD", true)
	place := gitPlace{cwd: evil}
	if out, stderr, _, st := runGitAt(context.Background(), place, argv, 1<<20); st != protocol.GitRunStatus_Ok || !strings.Contains(string(out), "agent commit") {
		t.Fatalf("control: without the limit git does not follow the link: %v %q", st, stderr)
	}
	place.readable = []string{outer}
	if out, _, _, st := runGitAt(context.Background(), place, argv, 1<<20); st == protocol.GitRunStatus_Ok {
		t.Fatalf("git read the repository the link leads to: %q", out)
	}
}
