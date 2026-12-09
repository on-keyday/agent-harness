package protocol

import "strings"

// HarnessInjectedPaths lists worktree-relative paths the runner injects on
// behalf of the agent (settings, skills, minimal CLAUDE.md). These are
// excluded from every "did the agent do real work?" check over a task's
// worktree: the runner's own cleanup (WorktreeManager.RemoveIfClean) and the
// server's delivery check at the end of an issue's task. Modifications here are
// always the runner's own doing, not work to preserve or to commit.
//
// Entries that name a directory must end with `/` so prefix-matching
// distinguishes `.claude/skills/foo` (injected) from a hypothetical
// `.claude/skillsmate` (not injected).
//
// Keep this list in sync with the writers in package runner (settings.go,
// agentskill.go) — adding a new injected file without listing it here will
// make worktrees with that file appear "dirty": they stop being cleaned up,
// and an issue's task that committed everything closes as unfinished.
var HarnessInjectedPaths = []string{
	"CLAUDE.md",
	"AGENTS.md",
	"GEMINI.md",
	".claude/settings.json",
	".codex/hooks.json",
	".agents/hooks.json",
	".kiro/hooks/harness.json",
	".kiro/agents/harness.json",
	".claude/skills/",
	".agents/skills/",
}

// PathInList reports whether path matches an entry of list: an entry ending in
// "/" matches every path below it, any other entry matches exactly.
func PathInList(path string, list []string) bool {
	for _, ig := range list {
		if strings.HasSuffix(ig, "/") {
			if strings.HasPrefix(path, ig) {
				return true
			}
			continue
		}
		if path == ig {
			return true
		}
	}
	return false
}
