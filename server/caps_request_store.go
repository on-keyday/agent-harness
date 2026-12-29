package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/datadir"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The caps-request record (docs/superpowers/specs/2026-12-10-caps-request-design.md):
// one entry per (task, bit), fed by a task's own request and by every
// PermissionDenied the task receives. Nothing here grants a bit; approving
// is a caps set the decider runs (D9).
//
// Persisted as <data-dir>/caps_requests.json, rewritten whole and atomically
// as issues.json is (D11), on every change a reader would see: a new entry,
// a state, a reason. A repeat that only counts is written with the next such
// change, so a crash can lose counts and never an entry's state.

// CapsRequestState is an entry's state (D6); the wire enum.
type CapsRequestState = protocol.CapsRequestState

const (
	CapsRequestPending  = protocol.CapsRequestState_Pending
	CapsRequestApproved = protocol.CapsRequestState_Approved
	CapsRequestRejected = protocol.CapsRequestState_Rejected
)

// CapsRequestSource says what fed an entry; an entry fed by both has both.
type CapsRequestSource uint8

const (
	CapsRequestFromRequest CapsRequestSource = 1 << iota // the task asked
	CapsRequestFromDenial                                // the server refused it
)

// CapsRequestEntry is one (task, bit).
type CapsRequestEntry struct {
	Task    string
	Bit     protocol.Capability
	State   CapsRequestState
	Sources CapsRequestSource
	Count   uint32
	FirstAt time.Time
	LastAt  time.Time
	// LastKind is the request kind of the latest refusal; zero until one.
	LastKind protocol.TaskControlKind
	// Reason is the task's latest reason: its words, never an instruction.
	Reason string
	// DecidedAt is when the entry was approved or rejected; zero while
	// pending. A decided entry is kept for protocol.CapsRequestRejectedKeep /
	// ApprovedKeep after it (expired).
	DecidedAt time.Time
}

// expired reports whether a decided entry has outlived its keep period at now.
func (e *CapsRequestEntry) expired(now time.Time) bool {
	switch e.State {
	case CapsRequestRejected:
		return now.Sub(e.DecidedAt) > protocol.CapsRequestRejectedKeep
	case CapsRequestApproved:
		return now.Sub(e.DecidedAt) > protocol.CapsRequestApprovedKeep
	}
	return false
}

// CapsNoteOutcome is what Note did.
type CapsNoteOutcome uint8

const (
	// CapsNoteRecorded: the entry is pending, new or merged.
	CapsNoteRecorded CapsNoteOutcome = iota
	// CapsNoteRejected: the entry was rejected and stays so; counted.
	CapsNoteRejected
	// CapsNoteApproved: the entry is approved and the task holds the bit;
	// counted, nothing to ask for.
	CapsNoteApproved
	// CapsNoteTooMany: the task already has its bound of pending entries.
	CapsNoteTooMany
	// CapsNoteFull: the server-wide list holds only pending entries.
	CapsNoteFull
)

type capsRequestKey struct {
	task string
	bit  protocol.Capability
}

// CapsRequestStore is the record. Its mutex is taken after no other lock;
// exists and onChanged run outside it.
type CapsRequestStore struct {
	mu          sync.Mutex
	path        string // "" = memory only
	m           map[capsRequestKey]*CapsRequestEntry
	dropped     uint32
	taskDropped map[string]uint32
	now         func() time.Time
	writeFn     func(path string, data []byte) error

	// exists reports whether a task is still in the task store; an entry
	// whose task is gone (pruned) is dropped on the next read. nil = all are.
	exists func(task string) bool
	// onChanged is told the task whose entries a reader would see changed.
	onChanged func(task string)
}

// NewCapsRequestStore is a memory-only store.
func NewCapsRequestStore() *CapsRequestStore {
	return &CapsRequestStore{m: map[capsRequestKey]*CapsRequestEntry{}, taskDropped: map[string]uint32{},
		now: time.Now, writeFn: writeFileAtomic}
}

const capsRequestFileVersion = 1

type capsRequestFileJSON struct {
	Version int                    `json:"version"`
	Dropped uint32                 `json:"dropped"`
	Entries []capsRequestEntryJSON `json:"entries"`
}

type capsRequestEntryJSON struct {
	Task        string `json:"task"`
	Bit         string `json:"bit"`
	State       string `json:"state"`
	Requested   bool   `json:"requested,omitempty"`
	Denied      bool   `json:"denied,omitempty"`
	Count       uint32 `json:"count"`
	FirstAt     int64  `json:"first_at"`
	LastAt      int64  `json:"last_at"`
	LastKind    string `json:"last_kind,omitempty"`
	Reason      string `json:"reason,omitempty"`
	TaskDropped uint32 `json:"task_dropped,omitempty"`
	DecidedAt   int64  `json:"decided_at,omitempty"`
}

// LoadCapsRequestStore reads path (absent = empty, "" = memory only). A file
// that does not parse, has another version, or names a bit, state or kind it
// does not know is an error: starting empty would drop every entry silently.
func LoadCapsRequestStore(path string) (*CapsRequestStore, error) {
	st := NewCapsRequestStore()
	st.path = path
	if path == "" {
		return st, nil
	}
	data, err := datadir.At(path).ReadFile()
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, fmt.Errorf("caps requests %s: %w", path, err)
	}
	var f capsRequestFileJSON
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("caps requests %s: %w", path, err)
	}
	if f.Version != capsRequestFileVersion {
		return nil, fmt.Errorf("caps requests %s: version %d is not supported (this server reads version %d)", path, f.Version, capsRequestFileVersion)
	}
	st.dropped = f.Dropped
	for _, j := range f.Entries {
		e, err := j.entry()
		if err != nil {
			return nil, fmt.Errorf("caps requests %s: task %s: %w", path, j.Task, err)
		}
		st.m[capsRequestKey{e.Task, e.Bit}] = &e
		if j.TaskDropped != 0 {
			st.taskDropped[e.Task] = j.TaskDropped
		}
	}
	return st, nil
}

func (j capsRequestEntryJSON) entry() (CapsRequestEntry, error) {
	bit, ok := authority.BitByName(j.Bit)
	if !ok {
		return CapsRequestEntry{}, fmt.Errorf("bit %q is not one capability", j.Bit)
	}
	var state CapsRequestState
	switch j.State {
	case "pending":
		state = CapsRequestPending
	case "approved":
		state = CapsRequestApproved
	case "rejected":
		state = CapsRequestRejected
	default:
		return CapsRequestEntry{}, fmt.Errorf("state %q", j.State)
	}
	var kind protocol.TaskControlKind
	if j.LastKind != "" {
		k, ok := taskControlKindByName(j.LastKind)
		if !ok {
			return CapsRequestEntry{}, fmt.Errorf("last_kind %q", j.LastKind)
		}
		kind = k
	}
	e := CapsRequestEntry{Task: j.Task, Bit: bit, State: state, Count: j.Count,
		FirstAt: time.Unix(0, j.FirstAt), LastAt: time.Unix(0, j.LastAt), LastKind: kind, Reason: j.Reason}
	if state != CapsRequestPending {
		// A file written before decided_at existed: its last activity is the
		// nearest time known, and a later one only keeps the entry longer.
		e.DecidedAt = time.Unix(0, j.LastAt)
		if j.DecidedAt != 0 {
			e.DecidedAt = time.Unix(0, j.DecidedAt)
		}
	}
	if j.Requested {
		e.Sources |= CapsRequestFromRequest
	}
	if j.Denied {
		e.Sources |= CapsRequestFromDenial
	}
	return e, nil
}

// capsRequestStateName is the file's spelling of a state, the inverse of
// the switch in entry.
func capsRequestStateName(st CapsRequestState) string {
	switch st {
	case CapsRequestApproved:
		return "approved"
	case CapsRequestRejected:
		return "rejected"
	}
	return "pending"
}

// taskControlKindByName is the inverse of TaskControlKind.String over every
// u8 value, the file's spelling of a kind.
func taskControlKindByName(name string) (protocol.TaskControlKind, bool) {
	for k := 0; k < 256; k++ {
		if protocol.TaskControlKind(k).String() == name {
			return protocol.TaskControlKind(k), true
		}
	}
	return 0, false
}

func (st *CapsRequestStore) saveLocked() {
	if st.path == "" {
		return
	}
	f := capsRequestFileJSON{Version: capsRequestFileVersion, Dropped: st.dropped, Entries: []capsRequestEntryJSON{}}
	for _, e := range st.listLocked() {
		j := capsRequestEntryJSON{Task: e.Task, Bit: authority.CapsLabel(e.Bit), State: capsRequestStateName(e.State),
			Requested: e.Sources&CapsRequestFromRequest != 0, Denied: e.Sources&CapsRequestFromDenial != 0,
			Count: e.Count, FirstAt: e.FirstAt.UnixNano(), LastAt: e.LastAt.UnixNano(), Reason: e.Reason,
			TaskDropped: st.taskDropped[e.Task]}
		if !e.DecidedAt.IsZero() {
			j.DecidedAt = e.DecidedAt.UnixNano()
		}
		if e.LastKind != 0 {
			j.LastKind = e.LastKind.String()
		}
		f.Entries = append(f.Entries, j)
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err == nil {
		err = st.writeFn(st.path, append(data, '\n'))
	}
	if err != nil {
		// A refusal is answered whether or not its record reached the disk:
		// the record is the operator's view, not the gate.
		slog.Error("caps requests: save failed; the list in memory is ahead of the file", "path", st.path, "err", err)
	}
}

// SetHooks sets exists and onChanged (see the fields).
func (st *CapsRequestStore) SetHooks(exists func(string) bool, onChanged func(string)) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.exists, st.onChanged = exists, onChanged
}

// finish saves when a reader would see the change and tells onChanged, after
// the lock is released.
func (st *CapsRequestStore) finish(changed bool, task string) {
	if !changed {
		st.mu.Unlock()
		return
	}
	st.saveLocked()
	cb := st.onChanged
	st.mu.Unlock()
	if cb != nil {
		cb(task)
	}
}

// Note records one occurrence of task wanting bit (a single bit). held says
// whether the task holds bit now: an approved entry whose bit was removed
// since reopens (D6). kind is the refused request's kind, or zero for the
// task's own request; reason is kept only when non-empty.
func (st *CapsRequestStore) Note(task string, bit protocol.Capability, src CapsRequestSource, kind protocol.TaskControlKind, reason string, held bool) CapsNoteOutcome {
	st.mu.Lock()
	_, known := st.m[capsRequestKey{task, bit}]
	full := !known && len(st.m) >= protocol.CapsRequestMaxEntries
	st.mu.Unlock()
	if full {
		st.sweep()
	}
	st.mu.Lock()
	out, changed := st.noteLocked(task, bit, src, kind, reason, held)
	st.finish(changed, task)
	return out
}

func (st *CapsRequestStore) noteLocked(task string, bit protocol.Capability, src CapsRequestSource, kind protocol.TaskControlKind, reason string, held bool) (CapsNoteOutcome, bool) {
	now := st.now()
	k := capsRequestKey{task, bit}
	e, ok := st.m[k]
	if ok && e.expired(now) {
		// Past its keep period: gone, whether or not a read has swept it yet,
		// so this occurrence asks again.
		delete(st.m, k)
		ok = false
	}
	if ok {
		visible := (e.Sources|src) != e.Sources || (reason != "" && reason != e.Reason)
		switch {
		case e.State == CapsRequestRejected:
			st.touch(e, src, kind, reason, now)
			return CapsNoteRejected, visible
		case e.State == CapsRequestApproved && held:
			st.touch(e, src, kind, reason, now)
			return CapsNoteApproved, visible
		case e.State == CapsRequestApproved:
			if st.pendingOf(task) >= protocol.CapsRequestPendingPerTask {
				st.taskDropped[task]++
				return CapsNoteTooMany, false
			}
			e.State = CapsRequestPending
			e.DecidedAt = time.Time{}
			visible = true
		}
		st.touch(e, src, kind, reason, now)
		return CapsNoteRecorded, visible
	}
	if st.pendingOf(task) >= protocol.CapsRequestPendingPerTask {
		st.taskDropped[task]++
		return CapsNoteTooMany, false
	}
	if len(st.m) >= protocol.CapsRequestMaxEntries && !st.evictOldestDecided() {
		st.dropped++
		return CapsNoteFull, false
	}
	e = &CapsRequestEntry{Task: task, Bit: bit, State: CapsRequestPending, FirstAt: now}
	st.m[k] = e
	st.touch(e, src, kind, reason, now)
	return CapsNoteRecorded, true
}

func (st *CapsRequestStore) touch(e *CapsRequestEntry, src CapsRequestSource, kind protocol.TaskControlKind, reason string, now time.Time) {
	if e.Count < ^uint32(0) {
		e.Count++
	}
	e.Sources |= src
	e.LastAt = now
	if kind != 0 {
		e.LastKind = kind
	}
	if reason != "" {
		e.Reason = reason
	}
}

func (st *CapsRequestStore) pendingOf(task string) int {
	n := 0
	for k, e := range st.m {
		if k.task == task && e.State == CapsRequestPending {
			n++
		}
	}
	return n
}

// sweep drops the entries whose task is gone and the decided entries past
// their keep period (expired). exists is asked with the store's mutex
// released, so the task store's lock is never taken under it.
func (st *CapsRequestStore) sweep() {
	st.mu.Lock()
	exists := st.exists
	tasks := map[string]bool{}
	for k := range st.m {
		tasks[k.task] = true
	}
	st.mu.Unlock()
	gone := map[string]bool{}
	if exists != nil {
		for t := range tasks {
			if !exists(t) {
				gone[t] = true
			}
		}
	}
	st.mu.Lock()
	now := st.now()
	touched := map[string]bool{}
	for k, e := range st.m {
		if gone[k.task] || e.expired(now) {
			delete(st.m, k)
			touched[k.task] = true
		}
	}
	for t := range gone {
		delete(st.taskDropped, t)
	}
	if len(touched) == 0 {
		st.mu.Unlock()
		return
	}
	st.saveLocked()
	cb := st.onChanged
	st.mu.Unlock()
	if cb != nil {
		for t := range touched {
			cb(t)
		}
	}
}

// evictOldestDecided removes the decided entry with the oldest LastAt; false
// when every entry is pending.
func (st *CapsRequestStore) evictOldestDecided() bool {
	var oldest *capsRequestKey
	var at time.Time
	for k, e := range st.m {
		if e.State == CapsRequestPending {
			continue
		}
		if oldest == nil || e.LastAt.Before(at) {
			kk := k
			oldest, at = &kk, e.LastAt
		}
	}
	if oldest == nil {
		return false
	}
	delete(st.m, *oldest)
	return true
}

// Decide sets every entry of task whose bit is in bits to state, and returns
// the bits it changed. Only pending entries are approved or rejected, except
// that approve also takes a rejected one (D6).
func (st *CapsRequestStore) Decide(task string, bits protocol.Capability, state CapsRequestState) protocol.Capability {
	st.mu.Lock()
	var changed protocol.Capability
	for k, e := range st.m {
		if k.task != task || k.bit&bits == 0 {
			continue
		}
		if e.State == CapsRequestPending || (state == CapsRequestApproved && e.State == CapsRequestRejected) {
			e.State = state
			e.DecidedAt = st.now()
			changed |= k.bit
		}
	}
	st.finish(changed != 0, task)
	return changed
}

// Decidable is the bits of task's entries a decision naming bits would
// change: its pending entries, and for an approval its rejected ones too.
// bits 0 = every pending entry (never a rejected one: those are named).
func (st *CapsRequestStore) Decidable(task string, bits protocol.Capability, approve bool) protocol.Capability {
	st.mu.Lock()
	defer st.mu.Unlock()
	var out protocol.Capability
	for k, e := range st.m {
		if k.task != task {
			continue
		}
		switch {
		case e.State == CapsRequestPending && (bits == 0 || bits&k.bit != 0):
			out |= k.bit
		case approve && e.State == CapsRequestRejected && bits&k.bit != 0:
			out |= k.bit
		}
	}
	return out
}

// Withdraw removes task's own pending entries whose bit is in bits (0 = every
// pending one) and returns the bits removed. A decided entry is never
// withdrawn: removing a rejection would let the task ask again at once.
func (st *CapsRequestStore) Withdraw(task string, bits protocol.Capability) protocol.Capability {
	st.mu.Lock()
	var removed protocol.Capability
	for k, e := range st.m {
		if k.task == task && e.State == CapsRequestPending && (bits == 0 || bits&k.bit != 0) {
			delete(st.m, k)
			removed |= k.bit
		}
	}
	st.finish(removed != 0, task)
	return removed
}

// Forget removes task's entries whose bit is in bits (0 = every entry of the
// task) in any state, and returns the bits removed: the next refusal of one
// asks again.
func (st *CapsRequestStore) Forget(task string, bits protocol.Capability) protocol.Capability {
	st.mu.Lock()
	var removed protocol.Capability
	for k := range st.m {
		if k.task == task && (bits == 0 || bits&k.bit != 0) {
			delete(st.m, k)
			removed |= k.bit
		}
	}
	st.finish(removed != 0, task)
	return removed
}

// Pending is the bits of task's pending entries.
func (st *CapsRequestStore) Pending(task string) protocol.Capability {
	st.mu.Lock()
	defer st.mu.Unlock()
	var out protocol.Capability
	for k, e := range st.m {
		if k.task == task && e.State == CapsRequestPending {
			out |= k.bit
		}
	}
	return out
}

// Held marks approved every pending entry of task whose bit caps now holds,
// however the bit got there.
func (st *CapsRequestStore) Held(task string, caps protocol.Capability) {
	st.mu.Lock()
	changed := false
	for k, e := range st.m {
		if k.task == task && e.State == CapsRequestPending && caps&k.bit != 0 {
			e.State = CapsRequestApproved
			e.DecidedAt = st.now()
			changed = true
		}
	}
	st.finish(changed, task)
}

// List is every entry whose task still exists, by task and then bit.
func (st *CapsRequestStore) List() []CapsRequestEntry {
	st.sweep()
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.listLocked()
}

func (st *CapsRequestStore) listLocked() []CapsRequestEntry {
	out := make([]CapsRequestEntry, 0, len(st.m))
	for _, e := range st.m {
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Task != out[j].Task {
			return out[i].Task < out[j].Task
		}
		return out[i].Bit < out[j].Bit
	})
	return out
}

// Dropped is the server-wide count of pairs not stored because the list was
// full, and task's count of pairs refused by the per-task bound.
func (st *CapsRequestStore) Dropped(task string) (server, perTask uint32) {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.dropped, st.taskDropped[task]
}
