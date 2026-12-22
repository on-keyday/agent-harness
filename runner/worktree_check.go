package runner

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/on-keyday/agent-harness/runner/hostgit"
)

// worktreeRootProblem says why root cannot give a task a git worktree, or ""
// when it can: it must be the top of a git work tree, or a bare repository
// itself, whose HEAD is a commit (roots-file spec D12; bare: its §9). A root
// inside another repo would get a worktree of the enclosing repo, and an
// empty repo fails in `git worktree add`. Asked at every open, never cached,
// so a root made a repo later works without a restart.
//
// A bare repo has no work tree, so --show-toplevel fails in it; its top is
// its git dir. git also finds a bare repo from a directory inside it, which
// is why the git dir is compared with root rather than the answer trusted.
func worktreeRootProblem(root string) string {
	out, err := hostgit.RootCommand(context.Background(), root, "rev-parse", "--is-bare-repository", "--absolute-git-dir").Output()
	if err != nil {
		return root + " is not a git repository"
	}
	bare, gitDir, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	top := gitDir
	if bare != "true" {
		out, err := hostgit.RootCommand(context.Background(), root, "rev-parse", "--show-toplevel").Output()
		if err != nil {
			// Inside a work tree's .git directory: a repository, but no
			// work tree to make worktrees of.
			return root + " is not a git work tree or a bare repository"
		}
		top = strings.TrimSpace(string(out))
	}
	if !samePath(top, root) {
		return root + " is inside the git repository " + top + ", not its top"
	}
	if err := hostgit.RootCommand(context.Background(), root, "rev-parse", "--verify", "--quiet", "HEAD^{commit}").Run(); err != nil {
		return root + " has no commit yet"
	}
	return ""
}

// samePath compares two paths after resolving symlinks, the way git reports
// its top level (a temp dir under a symlinked /tmp would otherwise differ).
func samePath(a, b string) bool {
	ra, errA := filepath.EvalSymlinks(filepath.Clean(a))
	rb, errB := filepath.EvalSymlinks(filepath.Clean(b))
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return ra == rb
}

// WorktreeRootProblems is worktreeRootProblem for every worktree root, for
// the runner's startup warning.
func WorktreeRootProblems(roots []Root) []string {
	var out []string
	for _, r := range roots {
		if !r.Worktree {
			continue
		}
		if p := worktreeRootProblem(r.Path); p != "" {
			out = append(out, p)
		}
	}
	return out
}
