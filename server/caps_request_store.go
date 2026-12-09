package server

import (
	"sort"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The caps-request record (docs/superpowers/specs/2026-12-10-caps-request-design.md):
// one entry per (task, bit), fed by a task's own request and by every
// PermissionDenied the task receives. Nothing here grants a bit; approving
// is a caps set the decider runs (D9).
//
// Memory only so far: D11's caps_requests.json is not written yet.

// CapsRequestState is an entry's state (D6).
type CapsRequestState uint8

const (
	CapsRequestPending CapsRequestState = iota
	CapsRequestApproved
	CapsRequestRejected
)

// CapsRequestSource says what fed an entry; an entry fed by both has both.
type CapsRequestSource uint8

const (
	CapsRequestFromRequest CapsRequestSource = 1 << iota // the task asked
	CapsRequestFromDenial                                // the server refused it
)

// The bounds of D7.
const (
	capsRequestPendingPerTask = 8
	capsRequestMaxEntries     = 256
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

// CapsRequestStore is the record. Its mutex is taken after no other lock.
type CapsRequestStore struct {
	mu          sync.Mutex
	m           map[capsRequestKey]*CapsRequestEntry
	dropped     uint32
	taskDropped map[string]uint32
	now         func() time.Time
}

func NewCapsRequestStore() *CapsRequestStore {
	return &CapsRequestStore{m: map[capsRequestKey]*CapsRequestEntry{}, taskDropped: map[string]uint32{}, now: time.Now}
}

// Note records one occurrence of task wanting bit (a single bit). held says
// whether the task holds bit now: an approved entry whose bit was removed
// since reopens (D6). kind is the refused request's kind, or zero for the
// task's own request; reason is kept only when non-empty.
func (st *CapsRequestStore) Note(task string, bit protocol.Capability, src CapsRequestSource, kind protocol.TaskControlKind, reason string, held bool) CapsNoteOutcome {
	st.mu.Lock()
	defer st.mu.Unlock()
	now := st.now()
	k := capsRequestKey{task, bit}
	e, ok := st.m[k]
	if ok {
		switch {
		case e.State == CapsRequestRejected:
			st.touch(e, src, kind, reason, now)
			return CapsNoteRejected
		case e.State == CapsRequestApproved && held:
			st.touch(e, src, kind, reason, now)
			return CapsNoteApproved
		case e.State == CapsRequestApproved:
			if st.pendingOf(task) >= capsRequestPendingPerTask {
				st.taskDropped[task]++
				return CapsNoteTooMany
			}
			e.State = CapsRequestPending
		}
		st.touch(e, src, kind, reason, now)
		return CapsNoteRecorded
	}
	if st.pendingOf(task) >= capsRequestPendingPerTask {
		st.taskDropped[task]++
		return CapsNoteTooMany
	}
	if len(st.m) >= capsRequestMaxEntries && !st.evictOldestDecided() {
		st.dropped++
		return CapsNoteFull
	}
	e = &CapsRequestEntry{Task: task, Bit: bit, State: CapsRequestPending, FirstAt: now}
	st.m[k] = e
	st.touch(e, src, kind, reason, now)
	return CapsNoteRecorded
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
	defer st.mu.Unlock()
	var changed protocol.Capability
	for k, e := range st.m {
		if k.task != task || k.bit&bits == 0 {
			continue
		}
		if e.State == CapsRequestPending || (state == CapsRequestApproved && e.State == CapsRequestRejected) {
			e.State = state
			changed |= k.bit
		}
	}
	return changed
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
	defer st.mu.Unlock()
	for k, e := range st.m {
		if k.task == task && e.State == CapsRequestPending && caps&k.bit != 0 {
			e.State = CapsRequestApproved
		}
	}
}

// RemoveTask forgets task's entries and its dropped count (the task was pruned).
func (st *CapsRequestStore) RemoveTask(task string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for k := range st.m {
		if k.task == task {
			delete(st.m, k)
		}
	}
	delete(st.taskDropped, task)
}

// List is every entry, by task and then bit.
func (st *CapsRequestStore) List() []CapsRequestEntry {
	st.mu.Lock()
	defer st.mu.Unlock()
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
