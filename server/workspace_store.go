package server

import (
	"bytes"
	"cmp"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/datadir"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/wsconfig"
)

// The workspace store (docs/superpowers/specs/2026-12-14-workspace-server-copy-design.md):
// per owner and name, the text of one client workspace, so another PC can pull
// it. Every method takes whose copies it is about (users spec §6): the operator's
// (zero) or one user's, and reaches no others. The
// server never applies one — a client's .harness/config stays the only thing a
// client applies. Persisted as <data-dir>/workspaces.json, rewritten whole and
// atomically (writeFileAtomic) and not in the WAL (W4), in IssueStore's shape:
// Load refuses a file it cannot read, a failed save rolls memory back.
//
// rev comes from one server-wide counter, never per name (W5): a copy removed
// and pushed again under the same name gets a rev no client has seen, so a
// stale PC's expected_rev cannot match it by accident.

// A file that holds a user's copy is version 2: a server from before owners
// would read that copy as the operator's, and refuses the version instead.
const (
	workspaceFileVersion       = 1
	workspaceFileVersionOwners = 2
)

var (
	ErrWorkspaceNotFound = errors.New("no such workspace")
	ErrWorkspaceFull     = fmt.Errorf("the server keeps at most %d workspace copies for one user, or for the operator", protocol.WorkspaceCopiesMax)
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
	Owner     protocol.TaskID // the user whose copy it is, zero = the operator
	Name      string
	Text      string
	Rev       uint64
	TaskCount int
	UpdatedAt time.Time
	UpdatedBy string // the pushing / renaming task's hex id, "" = the operator
}

// WorkspaceStore is the set of copies, persisted as <data-dir>/workspaces.json.
type workspaceKey struct {
	owner protocol.TaskID
	name  string
}

type WorkspaceStore struct {
	mu      sync.Mutex
	path    string // "" = memory only
	m       map[workspaceKey]WorkspaceCopy
	nextRev uint64
	writeFn func(path string, data []byte) error
	now     func() time.Time
}

// LoadWorkspaceStore reads path (absent = empty). A file that does not parse,
// has another version, or holds a text the file grammar refuses is an error:
// starting empty would drop every copy silently, and the next push would then
// pass every client's rev check against an empty store.
func LoadWorkspaceStore(path string) (*WorkspaceStore, error) {
	st := &WorkspaceStore{path: path, m: map[workspaceKey]WorkspaceCopy{}, nextRev: 1, writeFn: writeFileAtomic, now: time.Now}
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
	if f.Version != workspaceFileVersion && f.Version != workspaceFileVersionOwners {
		return nil, fmt.Errorf("workspaces %s: version %d is not supported (this server reads versions %d and %d)", path, f.Version, workspaceFileVersion, workspaceFileVersionOwners)
	}
	st.nextRev = f.NextRev
	for _, j := range f.Workspaces {
		ws, err := wsconfig.ParseStored(j.Name, j.Text)
		if err != nil {
			return nil, fmt.Errorf("workspaces %s: %q: %w", path, j.Name, err)
		}
		var owner protocol.TaskID
		if j.Owner != "" {
			raw, err := hex.DecodeString(j.Owner)
			if err != nil || len(raw) != len(owner.Id) {
				return nil, fmt.Errorf("workspaces %s: %q: owner %q is not a user's id", path, j.Name, j.Owner)
			}
			copy(owner.Id[:], raw)
		}
		k := workspaceKey{owner, j.Name}
		if _, dup := st.m[k]; dup {
			return nil, fmt.Errorf("workspaces %s: %q appears twice", path, j.Name)
		}
		st.m[k] = WorkspaceCopy{Owner: owner, Name: j.Name, Text: j.Text, Rev: j.Rev, TaskCount: len(ws.Tasks),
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
func (st *WorkspaceStore) Get(owner protocol.TaskID, name string) (WorkspaceCopy, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	c, ok := st.m[workspaceKey{owner, name}]
	return c, ok
}

// List returns every copy of owner, by name.
func (st *WorkspaceStore) List(owner protocol.TaskID) []WorkspaceCopy {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := []WorkspaceCopy{}
	for k, c := range st.m {
		if k.owner == owner {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Push stores text under name. Unless force, expected must be the copy's rev
// (0 = there is no copy); the comparison and the write happen under one lock,
// so of two PCs pushing against the same rev exactly one passes.
func (st *WorkspaceStore) Push(owner protocol.TaskID, name, text string, expected uint64, force bool, by string) (WorkspaceCopy, error) {
	if err := wsconfig.ValidateName(name); err != nil {
		return WorkspaceCopy{}, &ErrWorkspaceBadText{err}
	}
	ws, err := wsconfig.ParseStored(name, text)
	if err != nil {
		return WorkspaceCopy{}, &ErrWorkspaceBadText{err}
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	k := workspaceKey{owner, name}
	prev, had := st.m[k]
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
	if !had && st.countLocked(owner) >= protocol.WorkspaceCopiesMax {
		return WorkspaceCopy{}, ErrWorkspaceFull
	}
	c := WorkspaceCopy{Owner: owner, Name: name, Text: text, Rev: st.nextRev, TaskCount: len(ws.Tasks), UpdatedAt: st.now().UTC(), UpdatedBy: by}
	st.m[k] = c
	st.nextRev++
	if err := st.saveLocked(); err != nil {
		st.nextRev--
		if had {
			st.m[k] = prev
		} else {
			delete(st.m, k)
		}
		return WorkspaceCopy{}, err
	}
	return c, nil
}

func (st *WorkspaceStore) countLocked(owner protocol.TaskID) int {
	n := 0
	for k := range st.m {
		if k.owner == owner {
			n++
		}
	}
	return n
}

// ForgetUser removes every copy of a user whose row is gone.
func (st *WorkspaceStore) ForgetUser(user protocol.TaskID) error {
	if isZeroOwner(user) {
		return errors.New("workspaces: no user named")
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.countLocked(user) == 0 {
		return nil
	}
	prev := maps.Clone(st.m)
	maps.DeleteFunc(st.m, func(k workspaceKey, _ WorkspaceCopy) bool { return k.owner == user })
	if err := st.saveLocked(); err != nil {
		st.m = prev
		return err
	}
	return nil
}

// Remove deletes the named copy and returns it.
func (st *WorkspaceStore) Remove(owner protocol.TaskID, name string) (WorkspaceCopy, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	k := workspaceKey{owner, name}
	prev, ok := st.m[k]
	if !ok {
		return WorkspaceCopy{}, ErrWorkspaceNotFound
	}
	delete(st.m, k)
	if err := st.saveLocked(); err != nil {
		st.m[k] = prev
		return WorkspaceCopy{}, err
	}
	return prev, nil
}

// Rename moves the copy `from` to `to`, re-rendering its text so every header
// names `to`, and gives it the next rev: a client holding `from`'s rev pushes
// against a copy that no longer exists under that name, and one that pulls
// `to` must see a rev it has never seen.
func (st *WorkspaceStore) Rename(owner protocol.TaskID, from, to, by string) (WorkspaceCopy, error) {
	if err := wsconfig.ValidateName(to); err != nil {
		return WorkspaceCopy{}, &ErrWorkspaceBadText{err}
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	kFrom, kTo := workspaceKey{owner, from}, workspaceKey{owner, to}
	prev, ok := st.m[kFrom]
	if !ok {
		return WorkspaceCopy{}, ErrWorkspaceNotFound
	}
	if cur, taken := st.m[kTo]; taken {
		return WorkspaceCopy{}, &ErrWorkspaceExists{Cur: cur}
	}
	ws, err := wsconfig.ParseStored(from, prev.Text)
	if err != nil {
		return WorkspaceCopy{}, &ErrWorkspaceBadText{err}
	}
	c := WorkspaceCopy{Owner: owner, Name: to, Text: string(wsconfig.Block(wsconfig.WithName(ws, to))), Rev: st.nextRev,
		TaskCount: prev.TaskCount, UpdatedAt: st.now().UTC(), UpdatedBy: by}
	delete(st.m, kFrom)
	st.m[kTo] = c
	st.nextRev++
	if err := st.saveLocked(); err != nil {
		st.nextRev--
		delete(st.m, kTo)
		st.m[kFrom] = prev
		return WorkspaceCopy{}, err
	}
	return c, nil
}

func (st *WorkspaceStore) saveLocked() error {
	if st.path == "" {
		return nil
	}
	f := workspaceFileJSON{Version: workspaceFileVersion, NextRev: st.nextRev, Workspaces: []workspaceJSON{}}
	keys := slices.SortedFunc(maps.Keys(st.m), func(a, b workspaceKey) int {
		return cmp.Or(bytes.Compare(a.owner.Id[:], b.owner.Id[:]), cmp.Compare(a.name, b.name))
	})
	for _, k := range keys {
		c := st.m[k]
		if !isZeroOwner(c.Owner) {
			f.Version = workspaceFileVersionOwners
		}
		f.Workspaces = append(f.Workspaces, workspaceJSON{Owner: ownerToWAL(c.Owner), Name: c.Name, Rev: c.Rev, Text: c.Text, UpdatedAt: c.UpdatedAt, UpdatedBy: c.UpdatedBy})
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
	Owner     string    `json:"owner,omitempty"` // the user's task id, absent = the operator
	Name      string    `json:"name"`
	Rev       uint64    `json:"rev"`
	Text      string    `json:"text"`
	UpdatedAt time.Time `json:"updated_at"`
	UpdatedBy string    `json:"updated_by,omitempty"`
}

// forgetWorkspacesOf drops the copies of the users in ids whose row was just
// removed. Not run at startup, as the sweep of identity links is: a user the
// WAL lost would lose their copies for good, and a copy left behind by a stop
// between the two writes is reached by nobody.
func (s *Server) forgetWorkspacesOf(ids []string) {
	for _, id := range ids {
		if s.tasks.IsUser(id) {
			continue
		}
		if err := s.cfg.Workspaces.ForgetUser(taskIDFromHex(id)); err != nil {
			slog.Error("user removed, but their workspace copies stay recorded", "user", id, "err", err)
		}
	}
}
