// Package claudedir holds where claude keeps its sessions: the config
// directory and the name it gives a working directory under projects/.
//
// Two readers need these rules: the transcript store (runner/transcript, run
// by the harness-transcript helper) and the stream adapter's resume replay
// (runner/streamagent). They are kept here, apart from the store, because
// agent-runner builds runner/streamagent for its neutral protocol types: had
// the rules stayed in runner/transcript, agent-runner would build every
// store with them, and a change to any store's format would read as a runner
// restart (scripts/land.py's `go list -deps` hint).
package claudedir

import (
	"os"
	"path/filepath"
	"strings"
)

// ProjectDirNameLimit is the length past which claude truncates a project
// directory name and appends an undocumented hash (B-F2).
const ProjectDirNameLimit = 200

// ProjectDirName is claude's name for a working directory under projects/:
// every character that is not an ASCII letter or digit becomes '-'.
// Documented at code.claude.com/docs/en/agent-sdk/sessions.
func ProjectDirName(absDir string) string {
	var b strings.Builder
	for i := 0; i < len(absDir); i++ {
		c := absDir[i]
		if ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') || ('0' <= c && c <= '9') {
			b.WriteByte(c)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

// ConfigDir is where claude keeps its state: $CLAUDE_CONFIG_DIR, else
// ~/.claude.
func ConfigDir(getenv func(string) string) (string, error) {
	if d := getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude"), nil
}
