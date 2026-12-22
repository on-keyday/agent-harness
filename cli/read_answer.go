package cli

import (
	"fmt"
	"strings"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// otherRunnerNote is the line every surface adds to a read the server answered
// from other runners (protocol.ReadRunnerAnswer.other_runner): the runner the
// read named — the task's, or the one a host log asked for — is offline, and
// these runners were asked in its place. For a task, they are where a resume
// would place it (repo root, agent profile, isolation: pillar B spec,
// Amendment 2), and a merged session row names which one it came from. A
// caller not shown runners gets their number only. "" when the named runner
// answered.
func otherRunnerNote(a protocol.ReadRunnerAnswer) string {
	if !a.OtherRunner() {
		return ""
	}
	var named []string
	for _, id := range a.Asked {
		if !id.IsZero() {
			named = append(named, id.Hex()[:8])
		}
	}
	n := len(a.Asked)
	switch {
	case n <= 1 && len(named) == 1:
		return "the original runner is offline; runner " + named[0] + " answered in its place"
	case n <= 1:
		return "the original runner is offline; another runner answered in its place"
	case len(named) == n:
		return fmt.Sprintf("the original runner is offline; asked %d runners in its place (%s); each row names its runner", n, strings.Join(named, ", "))
	case len(named) > 0:
		return fmt.Sprintf("the original runner is offline; asked %d runners in its place (%s, and %d your runner_view does not show); a row names its runner, or its place in the asked list as #N", n, strings.Join(named, ", "), n-len(named))
	default:
		return fmt.Sprintf("the original runner is offline; asked %d runners in its place (not named: your runner_view does not show them); rows are labelled #1..#%d", n, n)
	}
}

// runnerAmbiguousText explains runner_ambiguous, the same for every read. The
// server names no runner: the caller may not be one that sees them.
const runnerAmbiguousText = "the original runner is offline and more runners could answer for it than this read can use (git and file reads take one; a task without a worktree takes runners on one host), so none was asked"

// joinNotes joins the non-empty notes with "; ".
func joinNotes(notes ...string) string {
	out := ""
	for _, n := range notes {
		if n == "" {
			continue
		}
		if out != "" {
			out += "; "
		}
		out += n
	}
	return out
}
