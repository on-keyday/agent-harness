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
	RemoteEdit bool               `json:"remote_edit,omitempty"`
	DataRoutes *string            `json:"file_and_forward_routes,omitempty"`
	MaxTasks   *int               `json:"max_tasks,omitempty"`
	Observer   string             `json:"observer,omitempty"`
	Roots      *[]rootEntryJSON   `json:"roots"`
	Update     *[]updateEntryJSON `json:"update,omitempty"`
}

type updateEntryJSON struct {
	Target   *string   `json:"target"`
	Name     *string   `json:"name,omitempty"`
	Restarts *bool     `json:"restarts,omitempty"`
	Argv     *[]string `json:"argv"`
}

// RootsConfig is what a roots file says: the roots and, when the file has
// the key, max_tasks (0 = the file has none; roots-reload spec R5), the
// update entries (runner-update spec §4), and whether a client may change the
// file (RemoteEdit; runner roots edit spec, E2), and which routes file
// transfers and port forwards may take (DataRoutes; data-route spec). A key
// this struct does not carry would be dropped by an edit, which writes the file back from it.
type RootsConfig struct {
	Roots      []Root
	MaxTasks   int
	Update     []UpdateEntry
	RemoteEdit bool
	DataRoutes protocol.DataRoutePolicy
	// Observer is the host:port at which others reach this runner's udp
	// listener, for telling two ends of a direct route what address they come
	// from; "" = it does not.
	Observer string
}

// UpdateEntry is one `update` entry of a roots file: a maintenance operation
// of the machine Target names ("self", an enrolled key's label, or a key's hex
// prefix, resolved by the server). Name is the operation (default "update"),
// Restarts whether it restarts that machine's runners (default true; the
// operator's statement, which nothing checks). Argv is run as it is, with no
// shell; argv[0] is absolute (maintenance-operations spec §4.1).
type UpdateEntry struct {
	Target   string
	Name     string
	Restarts bool
	Argv     []string
}

// MaxUpdateEntries and MaxUpdateTargetLen bound the entries a runner
// advertises; protocol.MaxMaintenanceListBytes bounds their sum, so the list
// fits one control datagram.
const (
	MaxUpdateEntries   = 16
	MaxUpdateTargetLen = 64
)

// MaintenanceEntries is every entry, in the file's order.
func (c RootsConfig) MaintenanceEntries() []UpdateEntry {
	out := make([]UpdateEntry, len(c.Update))
	for i, e := range c.Update {
		e.Argv = append([]string(nil), e.Argv...)
		out[i] = e
	}
	return out
}

// MaintenanceArgv is the command the file names for target's operation name.
func (c RootsConfig) MaintenanceArgv(target, name string) ([]string, bool) {
	for _, e := range c.Update {
		if e.Target == target && e.Name == name {
			return append([]string(nil), e.Argv...), true
		}
	}
	return nil, false
}

// UpdateTargets is the targets of the entries named "update", in the file's
// order: the list a server that reads only update_targets is told.
func (c RootsConfig) UpdateTargets() []string {
	out := make([]string, 0, len(c.Update))
	for _, e := range c.Update {
		if e.Name == protocol.DefaultMaintenanceName {
			out = append(out, e.Target)
		}
	}
	return out
}

// UpdateArgv is the command the file names for target's "update".
func (c RootsConfig) UpdateArgv(target string) ([]string, bool) {
	return c.MaintenanceArgv(target, protocol.DefaultMaintenanceName)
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
	c := RootsConfig{Roots: out, RemoteEdit: f.RemoteEdit}
	if f.DataRoutes != nil {
		p, err := protocol.ParseDataRoutePolicy(*f.DataRoutes)
		if err != nil {
			return RootsConfig{}, fmt.Errorf("roots file: file_and_forward_routes %w", err)
		}
		c.DataRoutes = p
	}
	if f.Observer != "" {
		if _, _, err := protocol.ParseObserver(f.Observer); err != nil {
			return RootsConfig{}, fmt.Errorf("roots file: observer: %w", err)
		}
		c.Observer = f.Observer
	}
	if f.MaxTasks != nil {
		if *f.MaxTasks < 1 || *f.MaxTasks > maxMaxTasks {
			return RootsConfig{}, fmt.Errorf("roots file: max_tasks %d, want 1..%d", *f.MaxTasks, maxMaxTasks)
		}
		c.MaxTasks = *f.MaxTasks
	}
	if f.Update != nil {
		u, err := parseUpdateEntries(*f.Update)
		if err != nil {
			return RootsConfig{}, err
		}
		c.Update = u
	}
	return c, nil
}

func parseUpdateEntries(in []updateEntryJSON) ([]UpdateEntry, error) {
	if len(in) > MaxUpdateEntries {
		return nil, fmt.Errorf("roots file: %d update entries, at most %d", len(in), MaxUpdateEntries)
	}
	seen := map[[2]string]bool{}
	size := 0
	out := make([]UpdateEntry, 0, len(in))
	for i, e := range in {
		if e.Target == nil || *e.Target == "" {
			return nil, fmt.Errorf("roots file: update entry %d has no \"target\"", i)
		}
		t := *e.Target
		if len(t) > MaxUpdateTargetLen {
			return nil, fmt.Errorf("roots file: update target %q is %d bytes, at most %d", t, len(t), MaxUpdateTargetLen)
		}
		for _, r := range t {
			if r < 0x20 || r == 0x7f {
				return nil, fmt.Errorf("roots file: update target %q holds a control character", t)
			}
		}
		name := protocol.DefaultMaintenanceName
		if e.Name != nil {
			name = *e.Name
		}
		if !protocol.ValidMaintenanceName(name) {
			return nil, fmt.Errorf("roots file: update target %q: name %q is not 1-%d bytes of [a-z0-9-] starting with a letter",
				t, name, protocol.MaxMaintenanceNameLen)
		}
		if seen[[2]string{t, name}] {
			return nil, fmt.Errorf("roots file: update target %q, name %q, is listed twice", t, name)
		}
		seen[[2]string{t, name}] = true
		if size += protocol.MaintenanceEntryBytes(t, name); size > protocol.MaxMaintenanceListBytes {
			return nil, fmt.Errorf("roots file: the update entries' targets and names come to more than %d bytes, "+
				"which a runner cannot advertise in one message; shorten them or drop entries", protocol.MaxMaintenanceListBytes)
		}
		restarts := true
		if e.Restarts != nil {
			restarts = *e.Restarts
		}
		if e.Argv == nil || len(*e.Argv) == 0 || (*e.Argv)[0] == "" {
			return nil, fmt.Errorf("roots file: update target %q has no \"argv\"", t)
		}
		if !filepath.IsAbs((*e.Argv)[0]) {
			return nil, fmt.Errorf("roots file: update target %q: argv[0] %q is not an absolute path", t, (*e.Argv)[0])
		}
		out = append(out, UpdateEntry{Target: t, Name: name, Restarts: restarts, Argv: append([]string(nil), (*e.Argv)...)})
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

// MarshalRootsFile is MarshalRootsConfig without max_tasks.
func MarshalRootsFile(roots []Root) []byte {
	return MarshalRootsConfig(RootsConfig{Roots: roots})
}

// MarshalRootsConfig writes a roots file, naming a mode only where it differs
// from the default, so the file reads as the exceptions it holds; max_tasks,
// remote_edit, file_and_forward_routes and observer only when set.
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
	f := rootsFileJSON{Roots: &entries, RemoteEdit: c.RemoteEdit, Observer: c.Observer}
	if c.DataRoutes != protocol.DataRoutesAny {
		v := c.DataRoutes.String()
		f.DataRoutes = &v
	}
	if c.MaxTasks > 0 {
		n := c.MaxTasks
		f.MaxTasks = &n
	}
	if len(c.Update) > 0 {
		entries := make([]updateEntryJSON, len(c.Update))
		for i, e := range c.Update {
			t, argv := e.Target, append([]string(nil), e.Argv...)
			entries[i] = updateEntryJSON{Target: &t, Argv: &argv}
			if e.Name != "" && e.Name != protocol.DefaultMaintenanceName {
				n := e.Name
				entries[i].Name = &n
			}
			if !e.Restarts {
				r := false
				entries[i].Restarts = &r
			}
		}
		f.Update = &entries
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
