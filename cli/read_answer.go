package cli

import "github.com/on-keyday/agent-harness/runner/protocol"

// OtherRunnerNote is the line every surface adds to a read the server answered
// from another runner (protocol.ReadRunnerAnswer.other_runner): the runner the
// read named — the task's, or the one a host log asked for — is offline, and
// the one connected runner with its enrollment key, hostname and isolation
// answered in its place.
const OtherRunnerNote = "answered by another runner on the same host (same enrollment key and isolation); the original runner is offline"

// runnerAmbiguousText explains runner_ambiguous, the same for every read. The
// server names no runner: the caller may not be one that sees them.
const runnerAmbiguousText = "the original runner is offline and more than one runner on its host could answer, so none was asked"

// otherRunnerNote is OtherRunnerNote when a answered from another runner, "" otherwise.
func otherRunnerNote(a protocol.ReadRunnerAnswer) string {
	if a.OtherRunner() {
		return OtherRunnerNote
	}
	return ""
}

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
