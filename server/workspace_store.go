package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/datadir"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/wsconfig"
)

// The workspace store (docs/superpowers/specs/2026-12-14-workspace-server-copy-design.md):
// per name, the text of one client workspace, so another PC can pull it. The
// server never applies one — a client's .harness/config stays the only thing a
// client applies. Persisted as <data-dir>/workspaces.json, rewritten whole and
// atomically (writeFileAtomic) and not in the WAL (W4), in IssueStore's shape:
// Load refuses a file it cannot read, a failed save rolls memory back.
//
// rev comes from one server-wide counter, never per name (W5): a copy removed
// and pushed again under the same name gets a rev no client has seen, so a
// stale PC's expected_rev cannot match it by accident.

const workspaceFileVersion = 1

var (
	ErrWorkspaceNotFound = errors.New("no such workspace")
	ErrWorkspaceFull     = fmt.Errorf("the server keeps its maximum of %d workspace copies", protocol.WorkspaceCopiesMax)
)

// ErrWorkspaceRevMismatch is Push's refusal of a stale expected rev. Cur is the
// server's copy, nil when it has none (expected was non-zero for a name the
// server does not keep).
type ErrWorkspaceRevMismatch struct{ Cur *WorkspaceCopy }

func (e *ErrWorkspaceRevMismatch) Error() string { return "the server copy changed" }

// ErrWorkspaceExists is Rename's refusal of a taken name; Cur is that copy.
type ErrWorkspaceExists struct{ Cur WorkspaceCopy }

func (e *ErrWorkspaceExists) Error() string { return "a workspace copy with that name exists" }

// ErrWorkspaceBadText is a text or a name the store refuses to keep.
type ErrWorkspaceBadText struct{ Err error }

func (e *ErrWorkspaceBadText) Error() string { return e.Err.Error() }

// WorkspaceCopy is one stored workspace.
type WorkspaceCopy struct {
	Name      string
	Text      string
	Rev       uint64
	TaskCount int
	UpdatedAt time.Time
	UpdatedBy string // the pushing / renaming task's hex id, "" = the operator
}

// WorkspaceStore is the set of copies, persisted as <data-dir>/workspaces.json.
type WorkspaceStore struct {
	mu      sync.Mutex
	path    string // "" = memory only
	m       map[string]WorkspaceCopy
	nextRev uint64
	writeFn func(path string, data []byte) error
	now     func() time.Time
}

// LoadWorkspaceStore reads path (absent = empty). A file that does not parse,
// has another version, or holds a text the file grammar refuses is an error:
// starting empty would drop every copy silently, and the next push would then
// pass every client's rev check against an empty store.
func LoadWorkspaceStore(path string) (*WorkspaceStore, error) {
	st := &WorkspaceStore{path: path, m: map[string]WorkspaceCopy{}, nextRev: 1, writeFn: writeFileAtomic, now: time.Now}
	if path == "" {
		return st, nil
	}
	data, err := datadir.At(path).ReadFile()
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, fmt.Errorf("workspaces %s: %w", path, err)
	}
	var f workspaceFileJSON
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("workspaces %s: %w", path, err)
	}
	if f.Version != workspaceFileVersion {
		return nil, fmt.Errorf("workspaces %s: version %d is not supported (this server reads version %d)", path, f.Version, workspaceFileVersion)
	}
	st.nextRev = f.NextRev
	for _, j := range f.Workspaces {
		ws, err := wsconfig.ParseStored(j.Name, j.Text)
		if err != nil {
			return nil, fmt.Errorf("workspaces %s: %q: %w", path, j.Name, err)
		}
		if _, dup := st.m[j.Name]; dup {
			return nil, fmt.Errorf("workspaces %s: %q appears twice", path, j.Name)
		}
		st.m[j.Name] = WorkspaceCopy{Name: j.Name, Text: j.Text, Rev: j.Rev, TaskCount: len(ws.Tasks),
			UpdatedAt: j.UpdatedAt, UpdatedBy: j.UpdatedBy}
		if j.Rev >= st.nextRev {
			st.nextRev = j.Rev + 1
		}
	}
	if st.nextRev == 0 {
		st.nextRev = 1
	}
	return st, nil
}

// Get returns the named copy.
func (st *WorkspaceStore) Get(name string) (WorkspaceCopy, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	c, ok := st.m[name]
	return c, ok
}

// List returns every copy, by name.
func (st *WorkspaceStore) List() []WorkspaceCopy {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make([]WorkspaceCopy, 0, len(st.m))
	for _, c := range st.m {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Push stores text under name. Unless force, expected must be the copy's rev
// (0 = there is no copy); the comparison and the write happen under one lock,
// so of two PCs pushing against the same rev exactly one passes.
func (st *WorkspaceStore) Push(name, text string, expected uint64, force bool, by string) (WorkspaceCopy, error) {
	if err := wsconfig.ValidateName(name); err != nil {
		return WorkspaceCopy{}, &ErrWorkspaceBadText{err}
	}
	ws, err := wsconfig.ParseStored(name, text)
	if err != nil {
		return WorkspaceCopy{}, &ErrWorkspaceBadText{err}
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	prev, had := st.m[name]
	if !force {
		var cur uint64
		if had {
			cur = prev.Rev
		}
		if cur != expected {
			if had {
				c := prev
				return WorkspaceCopy{}, &ErrWorkspaceRevMismatch{Cur: &c}
			}
			return WorkspaceCopy{}, &ErrWorkspaceRevMismatch{}
		}
	}
	if !had && len(st.m) >= protocol.WorkspaceCopiesMax {
		return WorkspaceCopy{}, ErrWorkspaceFull
	}
	c := WorkspaceCopy{Name: name, Text: text, Rev: st.nextRev, TaskCount: len(ws.Tasks), UpdatedAt: st.now().UTC(), UpdatedBy: by}
	st.m[name] = c
	st.nextRev++
	if err := st.saveLocked(); err != nil {
		st.nextRev--
		if had {
			st.m[name] = prev
		} else {
			delete(st.m, name)
		}
		return WorkspaceCopy{}, err
	}
	return c, nil
}

// Remove deletes the named copy and returns it.
func (st *WorkspaceStore) Remove(name string) (WorkspaceCopy, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	prev, ok := st.m[name]
	if !ok {
		return WorkspaceCopy{}, ErrWorkspaceNotFound
	}
	delete(st.m, name)
	if err := st.saveLocked(); err != nil {
		st.m[name] = prev
		return WorkspaceCopy{}, err
	}
	return prev, nil
}

// Rename moves the copy `from` to `to`, re-rendering its text so every header
// names `to`, and gives it the next rev: a client holding `from`'s rev pushes
// against a copy that no longer exists under that name, and one that pulls
// `to` must see a rev it has never seen.
func (st *WorkspaceStore) Rename(from, to, by string) (WorkspaceCopy, error) {
	if err := wsconfig.ValidateName(to); err != nil {
		return WorkspaceCopy{}, &ErrWorkspaceBadText{err}
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	prev, ok := st.m[from]
	if !ok {
		return WorkspaceCopy{}, ErrWorkspaceNotFound
	}
	if cur, taken := st.m[to]; taken {
		return WorkspaceCopy{}, &ErrWorkspaceExists{Cur: cur}
	}
	ws, err := wsconfig.ParseStored(from, prev.Text)
	if err != nil {
		return WorkspaceCopy{}, &ErrWorkspaceBadText{err}
	}
	c := WorkspaceCopy{Name: to, Text: string(wsconfig.Block(wsconfig.WithName(ws, to))), Rev: st.nextRev,
		TaskCount: prev.TaskCount, UpdatedAt: st.now().UTC(), UpdatedBy: by}
	delete(st.m, from)
	st.m[to] = c
	st.nextRev++
	if err := st.saveLocked(); err != nil {
		st.nextRev--
		delete(st.m, to)
		st.m[from] = prev
		return WorkspaceCopy{}, err
	}
	return c, nil
}

func (st *WorkspaceStore) saveLocked() error {
	if st.path == "" {
		return nil
	}
	f := workspaceFileJSON{Version: workspaceFileVersion, NextRev: st.nextRev, Workspaces: []workspaceJSON{}}
	names := make([]string, 0, len(st.m))
	for n := range st.m {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		c := st.m[n]
		f.Workspaces = append(f.Workspaces, workspaceJSON{Name: c.Name, Rev: c.Rev, Text: c.Text, UpdatedAt: c.UpdatedAt, UpdatedBy: c.UpdatedBy})
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("workspaces: %w", err)
	}
	return st.writeFn(st.path, append(data, '\n'))
}

// The JSON shape: a file-only DTO with snake_case keys. task_count is not
// stored; it is the text's, recomputed on load.
type workspaceFileJSON struct {
	Version    int             `json:"version"`
	NextRev    uint64          `json:"next_rev"`
	Workspaces []workspaceJSON `json:"workspaces"`
}

type workspaceJSON struct {
	Name      string    `json:"name"`
	Rev       uint64    `json:"rev"`
	Text      string    `json:"text"`
	UpdatedAt time.Time `json:"updated_at"`
	UpdatedBy string    `json:"updated_by,omitempty"`
}
