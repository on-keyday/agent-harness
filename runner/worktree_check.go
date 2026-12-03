package runner

import (
	"path/filepath"
	"strings"

	"github.com/on-keyday/agent-harness/runner/hostcmd"
)

// worktreeRootProblem says why root cannot give a task a git worktree, or ""
// when it can: it must be the top of a git work tree whose HEAD is a commit
// (roots-file spec D12). A root inside another repo would get a worktree of
// the enclosing repo, and an empty repo fails in `git worktree add`. Asked at
// every open, never cached, so a root made a repo later works without a
// restart.
func worktreeRootProblem(root string) string {
	out, err := hostcmd.Command("git", "-C", root, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return root + " is not a git repository"
	}
	top := strings.TrimSpace(string(out))
	if !samePath(top, root) {
		return root + " is inside the git repository " + top + ", not its top"
	}
	if err := hostcmd.Command("git", "-C", root, "rev-parse", "--verify", "--quiet", "HEAD^{commit}").Run(); err != nil {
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
