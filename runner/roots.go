package runner

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/on-keyday/agent-harness/runner/protocol"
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
	MaxTasks *int             `json:"max_tasks,omitempty"`
	Roots    *[]rootEntryJSON `json:"roots"`
}

// RootsConfig is what a roots file says: the roots and, when the file has
// the key, max_tasks (0 = the file has none; roots-reload spec R5).
type RootsConfig struct {
	Roots    []Root
	MaxTasks int
}

// maxMaxTasks is the most tasks one runner may run: the answer to its hello
// carries one bit per held task in a single datagram (bodies-streamed spec
// B10).
const maxMaxTasks = protocol.MaxRunnerTasks

// EffectiveMaxTasks is the runner's max_tasks: the file's when it has one,
// else --max-tasks (roots-reload spec R5).
func EffectiveMaxTasks(c RootsConfig, flag int) int {
	if c.MaxTasks > 0 {
		return c.MaxTasks
	}
	return flag
}

type rootEntryJSON struct {
	Path     *string `json:"path"`
	Worktree *bool   `json:"worktree,omitempty"`
	Inject   *bool   `json:"inject,omitempty"`
}

// ParseRootsFile is ParseRootsConfig's roots.
func ParseRootsFile(data []byte) ([]Root, error) {
	c, err := ParseRootsConfig(data)
	return c.Roots, err
}

// ParseRootsConfig reads a roots file (roots-file spec §5.1, roots-reload
// §5.1). Every problem is an error naming it; nothing falls back to a default
// root.
func ParseRootsConfig(data []byte) (RootsConfig, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var f rootsFileJSON
	if err := dec.Decode(&f); err != nil {
		return RootsConfig{}, fmt.Errorf("roots file: %w (want {\"roots\": [{\"path\": ...}, ...]})", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return RootsConfig{}, errors.New("roots file: more than one JSON value")
	}
	if f.Roots == nil || len(*f.Roots) == 0 {
		return RootsConfig{}, errors.New("roots file: \"roots\" must list at least one root")
	}
	if len(*f.Roots) > maxRoots {
		return RootsConfig{}, fmt.Errorf("roots file: %d roots, at most %d", len(*f.Roots), maxRoots)
	}
	seen := map[string]bool{}
	out := make([]Root, 0, len(*f.Roots))
	for i, e := range *f.Roots {
		if e.Path == nil || *e.Path == "" {
			return RootsConfig{}, fmt.Errorf("roots file: root %d has no \"path\"", i)
		}
		if !filepath.IsAbs(*e.Path) {
			return RootsConfig{}, fmt.Errorf("roots file: root %q is not an absolute path", *e.Path)
		}
		p := cleanRoot(*e.Path)
		if seen[p] {
			return RootsConfig{}, fmt.Errorf("roots file: root %q is listed twice", p)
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
	c := RootsConfig{Roots: out}
	if f.MaxTasks != nil {
		if *f.MaxTasks < 1 || *f.MaxTasks > maxMaxTasks {
			return RootsConfig{}, fmt.Errorf("roots file: max_tasks %d, want 1..%d", *f.MaxTasks, maxMaxTasks)
		}
		c.MaxTasks = *f.MaxTasks
	}
	return c, nil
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

// MarshalRootsFile is MarshalRootsConfig without max_tasks.
func MarshalRootsFile(roots []Root) []byte {
	return MarshalRootsConfig(RootsConfig{Roots: roots})
}

// MarshalRootsConfig writes a roots file, naming a mode only where it differs
// from the default, so the file reads as the exceptions it holds; max_tasks
// only when set.
func MarshalRootsConfig(c RootsConfig) []byte {
	roots := c.Roots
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
	f := rootsFileJSON{Roots: &entries}
	if c.MaxTasks > 0 {
		n := c.MaxTasks
		f.MaxTasks = &n
	}
	b, err := json.MarshalIndent(f, "", "  ")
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
