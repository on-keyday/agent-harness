package runner

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
)

// Root is one repo root a runner serves, with how a task's directory is made
// there: a git worktree of its own (Worktree) or the repo itself, and whether
// .claude/settings.json and the skills are written into it (Inject). See
// docs/superpowers/specs/2026-12-04-runner-roots-file-design.md.
type Root struct {
	Path     string // cleaned, '/'-separated, as on the wire
	Worktree bool
	Inject   bool
}

// maxRoots is RunnerHello.allowed_roots_len's range.
const maxRoots = 255

type rootsFileJSON struct {
	Roots *[]rootEntryJSON `json:"roots"`
}

type rootEntryJSON struct {
	Path     *string `json:"path"`
	Worktree *bool   `json:"worktree,omitempty"`
	Inject   *bool   `json:"inject,omitempty"`
}

// ParseRootsFile reads a roots file (spec §5.1). Every problem is an error
// naming it; nothing falls back to a default root.
func ParseRootsFile(data []byte) ([]Root, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var f rootsFileJSON
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("roots file: %w (want {\"roots\": [{\"path\": ...}, ...]})", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("roots file: more than one JSON value")
	}
	if f.Roots == nil || len(*f.Roots) == 0 {
		return nil, errors.New("roots file: \"roots\" must list at least one root")
	}
	if len(*f.Roots) > maxRoots {
		return nil, fmt.Errorf("roots file: %d roots, at most %d", len(*f.Roots), maxRoots)
	}
	seen := map[string]bool{}
	out := make([]Root, 0, len(*f.Roots))
	for i, e := range *f.Roots {
		if e.Path == nil || *e.Path == "" {
			return nil, fmt.Errorf("roots file: root %d has no \"path\"", i)
		}
		if !filepath.IsAbs(*e.Path) {
			return nil, fmt.Errorf("roots file: root %q is not an absolute path", *e.Path)
		}
		p := cleanRoot(*e.Path)
		if seen[p] {
			return nil, fmt.Errorf("roots file: root %q is listed twice", p)
		}
		seen[p] = true
		r := Root{Path: p, Worktree: true}
		if e.Worktree != nil {
			r.Worktree = *e.Worktree
		}
		r.Inject = r.Worktree
		if e.Inject != nil {
			r.Inject = *e.Inject
		}
		out = append(out, r)
	}
	return out, nil
}

// cleanRoot is what --roots does to an entry once it is absolute: the wire
// is '/'-paths (cmd/agent-runner, the --roots parse).
func cleanRoot(p string) string {
	return filepath.ToSlash(filepath.Clean(p))
}

// RootsFromFlags is the roots --roots, --no-worktree and
// --force-inject-harness-settings describe: one mode for every path, the
// injection today's runner-wide rule (!no-worktree || force-inject).
func RootsFromFlags(paths []string, noWorktree, forceInject bool) []Root {
	out := make([]Root, len(paths))
	for i, p := range paths {
		out[i] = Root{Path: p, Worktree: !noWorktree, Inject: !noWorktree || forceInject}
	}
	return out
}

// MarshalRootsFile writes roots in the file's shape, naming a mode only where
// it differs from the default, so the file reads as the exceptions it holds.
func MarshalRootsFile(roots []Root) []byte {
	entries := make([]rootEntryJSON, len(roots))
	for i, r := range roots {
		p := r.Path
		entries[i].Path = &p
		if !r.Worktree {
			f := false
			entries[i].Worktree = &f
		}
		if r.Inject != r.Worktree {
			v := r.Inject
			entries[i].Inject = &v
		}
	}
	b, err := json.MarshalIndent(rootsFileJSON{Roots: &entries}, "", "  ")
	if err != nil {
		panic("runner: roots file does not marshal: " + err.Error()) // plain structs; cannot fail
	}
	return append(b, '\n')
}

// LookupRoot is the root repoPath equals; roots match exactly (grand design G9).
func LookupRoot(roots []Root, repoPath string) (Root, bool) {
	for _, r := range roots {
		if r.Path == repoPath {
			return r, true
		}
	}
	return Root{}, false
}
