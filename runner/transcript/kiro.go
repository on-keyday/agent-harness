package transcript

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
)

// kiroSessionMetaMax bounds how much of a session.json is read. Measured
// files are under 2 KiB; the bound only keeps a hostile one from being read
// whole.
const kiroSessionMetaMax = 1 << 20

// KiroHome is where kiro-cli keeps its state: $KIRO_HOME, else ~/.kiro.
func KiroHome(getenv func(string) string) (string, error) {
	if d := getenv("KIRO_HOME"); d != "" {
		return d, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".kiro"), nil
}

// newKiro reads kiro-cli's V3 sessions (3.8.0, measured 2026-12-02):
// <home>/sessions/<16-hex>/<session id>/ holds session.json — one JSON
// object over several lines, naming the session's id, its workspacePaths and
// createdAt — and messages.jsonl, the conversation. The 16-hex directory is
// a key kiro derives from the working directory and does not document, so
// every session.json is a candidate and its recorded workspace decides
// (B-D3). A session's files are everything in its directory.
//
// Not read: V2 sessions, which kiro keeps in a SQLite database. The presets
// pin --v3, so a harness task writes none.
func newKiro(getenv func(string) string) (Store, error) {
	home, err := KiroHome(getenv)
	if err != nil {
		return nil, err
	}
	sessions := filepath.Join(home, "sessions")
	return &lineStore{
		agent:        "kiro",
		messages:     kiroMessages,
		conversation: func(main string) string { return filepath.Join(filepath.Dir(main), "messages.jsonl") },
		candidates: func(string) ([]string, error) {
			ms, err := filepath.Glob(filepath.Join(sessions, "*", "*", "session.json"))
			var out []string
			for _, m := range ms {
				if isRegular(m) {
					out = append(out, m)
				}
			}
			return out, err
		},
		header: func(path string) (header, bool) {
			f, _, err := openRegular(filepath.Dir(path), filepath.Base(path))
			if err != nil {
				return header{}, false
			}
			defer f.Close()
			var meta struct {
				ID             string          `json:"id"`
				WorkspacePaths []string        `json:"workspacePaths"`
				CreatedAt      json.RawMessage `json:"createdAt"`
			}
			if json.NewDecoder(io.LimitReader(f, kiroSessionMetaMax)).Decode(&meta) != nil {
				return header{}, false
			}
			// One workspace per session as the harness starts kiro (a task's
			// worktree is its cwd); a multi-root session is matched by its
			// first, the one kiro lists it under.
			if meta.ID == "" || len(meta.WorkspacePaths) == 0 || meta.ID != filepath.Base(filepath.Dir(path)) {
				return header{}, false
			}
			return header{cwd: meta.WorkspacePaths[0], id: meta.ID, created: jsonTime(meta.CreatedAt)}, true
		},
		companions: func(main, _ string) (string, []string) {
			base := filepath.Dir(main)
			return base, walkRegular(base, ".")
		},
	}, nil
}
