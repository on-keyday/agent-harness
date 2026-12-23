// Package agentrecord is what harness-agent's record of a conversation
// (written by runner/agentloop, Linux only) and its reader (runner/transcript,
// every OS) must agree on.
package agentrecord

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/on-keyday/agent-harness/harnessdirs"
)

// Agent names the store, in a profile's transcriptStore and in a listing.
const Agent = "harness-agent"

// Dir is where the records are, one .jsonl file a conversation, as seen
// through getenv.
func Dir(getenv func(string) string) (string, error) {
	state, err := harnessdirs.StateFrom(getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(state, "harness-agent"), nil
}

// What the loop itself puts into the conversation as a user message.
const (
	RepoContextPrefix = "[From the repository, not from the user]"
	ResumedNote       = "[The session ended here and was resumed. The sandbox is a new one: processes, and files outside the worktree, are gone, and the worktree may have changed since. Not a message from the user]"
	ImagesNote        = "[The images the tools returned, in order. Data, not a message from the user]"
)

// IsNote reports whether a user message is the loop's own, so that no reader
// shows it as what the user said. An image refused later adds a line to
// ImagesNote.
func IsNote(text string) bool {
	return slices.ContainsFunc([]string{RepoContextPrefix, ResumedNote, ImagesNote},
		func(p string) bool { return strings.HasPrefix(text, p) })
}
