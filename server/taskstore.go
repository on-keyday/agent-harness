package server

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// TaskEntry holds the current state of a task throughout its lifecycle.
type TaskEntry struct {
	ID       string
	RepoPath string
	Prompt   string
	Kind     protocol.TaskKind
	// Origin records which kind of caller submitted this task — set by
	// the server from the originating connection's handshake. Stays
	// the zero Caller when the connection didn't issue a hello (e.g.
	// orphan tasks replayed from an older WAL with no origin field).
	Origin protocol.Caller
	// ResumedBy records the Caller of the connection that performed
	// the most recent resume. Stays the zero Caller until the task is
	// first resumed. Origin tracks the original creator and is never
	// changed by resume.
	ResumedBy protocol.Caller
	// CreatorTaskID holds the task id of the agent principal that created this
	// task (kind=agent connection). Zero for operator-created tasks (cli/tui/webui).
	// Set at Create time and never changed on resume.
	CreatorTaskID protocol.TaskID
	// Capabilities is the server-enforced authority set for this task,
	// computed at Create as creatorCaps ∩ requested. Persisted to the WAL and
	// restored on resume; never changed by resume.
	Capabilities protocol.Capability
	// Scope bounds WHICH tasks Capabilities may be pointed at — the axis the
	// bitmask does not carry. Zero value is subtree (self + descendants), the
	// rule the server applied to visibility before scopes existed. See
	// server/scope.go.
	Scope authority.Scope
	// DelegateCaps and DelegateScope are the delegation bound: what this task
	// may write onto the tasks it grants to (authority.Granter). The zero
	// values are the default bound, which delegates no bits — a task recorded
	// before the bound existed included.
	DelegateCaps  protocol.Capability
	DelegateScope authority.Scope
	// SpawnDepth and MaxDescendants are the spawn limits
	// (docs/superpowers/specs/2026-11-09-spawn-limits-design.md), checked by
	// CreateWithinLimits. The zero values are unbounded -- a task recorded
	// before the limits existed included.
	SpawnDepth     protocol.SpawnLimit
	MaxDescendants protocol.SpawnLimit
	// AuthoritySource, AuthorityActor and AuthorityAt are who last wrote this
	// task's authority — its caps or its scope — and when. A parent move is
	// recorded apart, in ParentChangedBy / ParentChangedAt.
	// The zero values are a task recorded before provenance existed.
	AuthoritySource protocol.AuthoritySource
	AuthorityActor  protocol.TaskID
	AuthorityAt     time.Time
	// ParentChangedBy and ParentChangedAt are who last moved this task's parent
	// link (set_parent, plain or swap) and when; zero ParentChangedAt = never
	// moved, and a zero ParentChangedBy with a time is the operator. Kept
	// apart from the Authority* record: moving a parent link grants nothing,
	// so it must not overwrite who granted the caps.
	ParentChangedBy protocol.TaskID
	ParentChangedAt time.Time
	// AgentProfile is the resolved agent profile name for this task, chosen
	// by the spawn-path filter/resolution (server/task_handler.go) from the
	// bound runner's advertised RunnerHello.AgentProfiles. Set at Create time;
	// empty for legacy runners that advertised no profiles (the runner falls
	// back to its AgentBin at exec time; see RunnerEntry.DefaultProfile).
	AgentProfile string
	// SkillsInjected mirrors RunnerEntry.SkillsInjected for the runner this
	// task was ASSIGNED to, snapshotted at Assign so the answer survives that
	// runner disconnecting. It is a DECLARATION (the runner's
	// !--no-worktree || --force-inject-harness-settings config, sent in
	// RunnerHello), not a check that WriteAgentSkills actually succeeded —
	// that write is non-fatal in runner/session.go. False on a Queued task,
	// which means "no runner yet", not "bare agent".
	SkillsInjected bool

	// Usage is what the task used over all its runs (task_usage.go), a row
	// per host and agent; the slice is replaced, never written to. UsageAt is
	// the server's unix-nano time of the last report, 0 = none. A resume keeps
	// both: the runner's readings are of every session in the worktree.
	Usage   []UsageRow
	UsageAt int64
	Status  protocol.TaskStatus
	// AssignedTo is the IDENTITY of the runner this task last ran on, so it
	// still names that runner after it reconnects. Typed rather than a string
	// because BoundRunnerID beside it holds a connection id: both used to be
	// bare strings with different meanings, and passing one where the other was
	// expected compiled fine.
	AssignedTo protocol.RunnerID
	// AssignedHost is the host AssignedTo ran on, recorded with it: once that
	// runner restarts under a new identity, a read-only query about the task
	// is answered by the one connected runner on the same host
	// (Registry.ReadRunner). Zero for a task assigned before it existed, which
	// such a query then finds no runner for, as before.
	AssignedHost RunnerHost
	WorktreeDir  string
	// ExecRunPlace is where an exec admitted through exec_run runs for the
	// current run, as its runner reported after starting it (exec-place spec
	// P10). Unknown until then, and from a runner that sends no report; a
	// resume resets it. Kept after the run ends: it then says where the
	// ended run's agent ran. For display only — the runner decides each exec
	// itself (P3), and no gate reads this.
	ExecRunPlace protocol.ExecRunPlace
	CreatedAt    time.Time
	StartedAt    *time.Time
	EndedAt      *time.Time
	ExitCode     *int32
	ErrorMsg     []byte

	// Selector is the runner-selection constraint supplied at task submission.
	// A zero value (Kind == RunnerSelectorKind_Any) means "any available runner".
	Selector protocol.RunnerSelector
	// BoundRunnerID records the candidate resolved when the task was opened
	// (the registry's string key). It is used for cancel routing and display —
	// it is NOT the pin the scheduler enforces. Selector is: a reconnected
	// runner returns under a new ConnectionID, so enforcing this snapshot would
	// strand queued tasks across a runner restart, while the Selector the
	// operator actually typed still matches. See Scheduler.Tick.
	BoundRunnerID string
	// ExtraArgs are per-task CLI arguments that the runner appends to its
	// runner-global --agent-args baseline before exec'ing the agent.
	// Sourced from OpenInteractiveRequest.ExtraArgs at task creation time and
	// forwarded verbatim through OpenExecRunnerRequest to the runner.
	ExtraArgs []string
	// ResumeConversation asks the runner to resume agent-side conversation
	// state for this run, separate from the harness task/worktree resume.
	ResumeConversation bool

	// IsAttached tracks whether a client is currently attached to the session.
	// True while a client holds the interactive channel; false after
	// SetDetached or before first attach. Updated by MarkAttached.
	IsAttached bool
	// DetachedAt is the unix-nanosecond timestamp of the most recent
	// Running → Detached transition. Zero means the task has never been
	// detached (or has re-attached since). Cleared on Detached → Running.
	DetachedAt uint64
	// HoldID / HoldDeadline describe a hold a deliberate server shutdown
	// arranged for this task (see the held-task spec). Non-empty HoldID with
	// Status == Held means: the runner promised to keep this task's child
	// alive with no server, until HoldDeadline. Both are cleared on
	// re-adoption. Kept in memory only in the sense that the WAL is what
	// restores them — a replayed task_held sets both.
	HoldID       string
	HoldDeadline int64
	// RingBufferBytes is the most-recent cached size of the session's ring
	// buffer as reported by the SessionMux owner. Used for informational
	// display in task listings. Updated via SetRingBufferBytes.
	RingBufferBytes uint64
	// Progress is the task's self-reported line (progress_set), written by
	// the agent about its own task; ProgressAt is the server's unix-nano
	// stamp of the last write, set or clear (0 = never written). Memory
	// only: a deliberate stop hands both to the next server through the
	// progress snapshot (progress_snapshot.go), a crash loses them. They
	// survive a resume and the task's end.
	Progress   string
	ProgressAt int64
	// Lifecycle is the task's state as its agent's hooks report it
	// (lifecycle_set). LifecycleAt is the server's unix-nano stamp of the last
	// accepted write (0 = never); LifecycleReportedAt is the REPORTER's stamp of
	// that write, which orders async hooks that land out of order. Memory only,
	// carried across a deliberate stop by the progress snapshot like Progress.
	Lifecycle           protocol.LifecycleState
	LifecycleAt         int64
	LifecycleReportedAt int64
	// LifecycleWorkingAt is the server stamp of the last accepted `working`
	// report. await-idle counts a non-working state after an input only if a
	// `working` followed that input, which shuts out the previous turn's late
	// async Stop hook (await-idle signal spec D6). Carried across a deliberate
	// stop by the progress snapshot, so a re-adopted background run knows it
	// had worked (pillar A, A-D13); a crash loses it, with the task.
	LifecycleWorkingAt int64

	// Run mode (pillar A, docs/superpowers/specs/2026-11-13-pillar-a-run-modes-design.md).
	// RunMode is the task's current one (A-D1); Cond the current run's
	// conditions (A-D7), written by each create, resume and mode switch and
	// never carried from an earlier run. DeadlineAt / QueueDeadlineAt are
	// absolute unix nanos, 0 = none: the run deadline resolves at Assign (or
	// at a switch to background), the queue deadline when the task is queued.
	RunMode         protocol.RunMode
	Cond            RunConditions
	DeadlineAt      int64
	QueueDeadlineAt int64
	ModeSwitchedAt  int64
	// EndReason is why the latest run ended (A-D11); CancelledBy who
	// cancelled it when EndReason == cancelled (zero = the operator).
	EndReason   protocol.EndReason
	CancelledBy protocol.TaskID
	// Run is the current run's number (A-D20): 1 at create, one more at each
	// resume; a hold and its re-adoption continue the run. A run's PTY record
	// is named by (ID, Run).
	Run uint32
	// Record: the current run's session is to be recorded (A-D22), set by its
	// open and by a switch while it runs.
	Record bool
	// NoPTY: the current run's child has no PTY (A-D33); a queued one is
	// started without one, and an exact resume takes it unless it says.
	NoPTY bool
	// Mode is the task's worktree mode and skill injection (roots-file spec
	// D8): an opener's choice, or its root's at the first assignment; kept
	// across runs until an opener names another. nil = not decided yet, or a
	// task only ever placed on runners from before per-root modes.
	Mode *WorkMode
	// Layout is an opener's choice waiting for the run's assignment, where it
	// is applied over Mode (or the root's) and cleared.
	Layout *LayoutChoice

	// Owner is the user the task belongs to, zero for the operator; a user's own
	// row names itself. IsUser: this credential task is a user (users.go).
	Owner  protocol.TaskID
	IsUser bool
	// Credential tasks (Kind == TaskKind_Credential; credential_store.go).
	// CredentialPubKey is the Ed25519 public key a connection must sign with;
	// the server never holds the private half. ExpiresAt ends the credential
	// (D7, D8); zero = a user without one. Both are written at issue and
	// replaced by a re-key (D18).
	// LastUsedAt is the last accepted use, memory only (D20).
	CredentialPubKey [32]byte
	ExpiresAt        time.Time
	LastUsedAt       time.Time

	// Name is the task's single display name; empty when it has none. Any kind
	// may carry one, but today only a credential issue sets it. Not the
	// backlog's task labels (many per task, inherited). A board message
	// freezes it as from_name.
	Name string
}

// TaskStore is the in-memory authority for task lifecycle.
//
// Read methods (Get, QueuedTasks, List) return value snapshots; callers
// may freely read the returned values. All mutations go through Assign, Finish,
// Cancel, SetWorktreeDir, or Create.
//
// A WAL can be attached via SetWAL; subsequent mutations append events to it.
type TaskStore struct {
	mu    sync.RWMutex
	tasks map[string]*TaskEntry
	order []string // insertion order; used by List and QueuedTasks
	wal   *WAL

	// replaySwept lists the tasks ReplayEvents failed with server_restart, for
	// PersistReplaySweep to write once the WAL is attached.
	replaySwept []string

	OnCreate func(id string)                                         // optional; called after each Create. Server uses this to register pubsub taps.
	OnAssign func(id, runnerID, worktreeDir string)                  // optional; called after Assign transitions a task to Running.
	OnFinish func(id string, exit int32, status protocol.TaskStatus) // optional; called after Finish marks a task terminal.
	OnCancel func(id string)                                         // optional; called after Cancel marks a task Cancelled.
	OnPrune  func(id string)                                         // optional; called (after the store lock is released) for each task removed by PruneByIDs/PruneTerminal.

	// OnCancelRepeated is called when Cancel finds the task ALREADY Cancelled.
	// That state means no TaskFinished has arrived yet (Finish replaces it), so
	// a second cancel is the operator saying the first one did not take: the
	// server wires it to resend the CancelTask, which is one unacknowledged
	// datagram. Separate from OnCancel because the transition — the WAL record
	// and the task_ended event — happened the first time and must not repeat.
	OnCancelRepeated func(id string)
	// RunnerServes, when set, reports whether a runner takes an owner's tasks
	// (Registry.runnerServes); SetParent asks it before a running task changes
	// owner. Called with mu held.
	RunnerServes func(runner protocol.RunnerID, owner protocol.TaskID) bool
	// Logins holds the keys users logged in with through an identity provider;
	// nil has none. It takes its own lock and never this store's.
	Logins *OIDCStore

	// OnHold / OnReadopt are the hold axis's two edges, and they exist because
	// a held task publishes NOTHING otherwise. Every other non-terminal
	// transition without a hook of its own is repaired incidentally — the next
	// busy/idle edge publishes task_activity carrying the task's CURRENT
	// status, which is how Running→Detached has always corrected itself — and
	// that repair needs a live SessionMux to come from. A hold is precisely the
	// state with no mux, so between MarkHold and MarkReadopted nothing at all
	// would be published for the task.
	//
	// OnReadopt is handed the settled status rather than looking it up, so what
	// gets published is the value this call wrote under the lock.
	OnHold    func(id string)
	OnReadopt func(id string, status protocol.TaskStatus)
	// OnDeadlineSet fires, outside the lock, after a write that sets a
	// background deadline: a queue deadline at create or resume, a run
	// deadline at Assign or at a switch to background. The deadline watcher
	// sleeps until the earliest one it knows, so a new one must wake it. Set
	// once in Server.Run before serving, like the hooks above.
	OnDeadlineSet func()
}

// SetWAL attaches a WAL to which subsequent mutations append. nil disables WAL hooks.
// Not concurrency-safe; call once during server startup before Run.
func (s *TaskStore) SetWAL(w *WAL) { s.wal = w }

// PersistReplaySweep writes a task_failed record for each task ReplayEvents
// failed with server_restart, and returns how many it wrote. Call it once,
// right after SetWAL.
//
// Without the record the WAL still says Running, so every boot swept the task
// again and stamped a fresh EndedAt: a task dead for months read as ended a
// minute ago after each restart, and the retention prune never reached it.
func (s *TaskStore) PersistReplaySweep() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	swept := s.replaySwept
	s.replaySwept = nil
	if s.wal == nil {
		return 0
	}
	n := 0
	for _, id := range swept {
		e, ok := s.tasks[id]
		if !ok || e.Status != protocol.TaskStatus_Failed || e.EndedAt == nil {
			continue
		}
		ev := WALEvent{Type: "task_failed", TaskID: id, Reason: string(e.ErrorMsg),
			EndReason: uint8(e.EndReason), Ts: e.EndedAt.UnixNano()}
		if err := s.wal.Write(ev); err != nil {
			slog.Error("WAL write failed", "op", "task_failed", "task_id", id, "err", err)
			continue
		}
		n++
	}
	return n
}

// NewTaskStore creates an empty TaskStore.
func NewTaskStore() *TaskStore {
	return &TaskStore{
		tasks: make(map[string]*TaskEntry),
	}
}

// newTaskID generates a task ID: 16 random bytes hex-encoded to 32 lowercase
// hex characters.
func newTaskID() string {
	var b [16]byte
	_, err := rand.Read(b[:])
	if err != nil {
		panic("crypto/rand.Read failed: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

// Create adds a new Queued task for the given repo, prompt, kind, and
// origin. It returns the new task's ID (32 lowercase hex characters). kind is
// TaskKind_Interactive for a PTY session (a `session new --oneshot` included:
// that is RunSpec.Oneshot, not a kind) or TaskKind_Stream for an event-stream
// one; nothing creates TaskKind_Oneshot since A3. origin records which kind
// of caller (cli / tui / webui) created the task; pass
// the zero Caller when the caller is unknown (e.g. tests, internal
// scheduler bookkeeping).
//
// creatorTaskID is the task id of the principal that created this task
// (non-zero only when origin is an agent or a credential).
// Pass a zero value for operator-created tasks.
//
// boundRunnerID pins the task to a specific runner (empty = no pinning).
// selector is the runner-selection constraint; use a zero value for "any".
// extraArgs are forwarded verbatim to the runner and appended to
// --agent-args at exec time; pass nil for none.
// agentProfile is the resolved agent profile name (see TaskEntry.AgentProfile);
// pass "" when the bound runner advertised no profiles (legacy runner).
func (s *TaskStore) Create(repo, prompt string, kind protocol.TaskKind, origin protocol.Caller, creatorTaskID protocol.TaskID, boundRunnerID string, selector protocol.RunnerSelector, extraArgs []string, g authority.Grant, agentProfile string) string {
	s.mu.Lock()
	id := s.createLocked(repo, prompt, kind, origin, creatorTaskID, boundRunnerID, selector, extraArgs, g, agentProfile, RunSpec{})
	onCreate := s.OnCreate
	s.mu.Unlock()
	if onCreate != nil {
		onCreate(id)
	}
	return id
}

// createLocked inserts a task and writes its task_created record. Caller holds
// s.mu and fires OnCreate after releasing it.
func (s *TaskStore) createLocked(repo, prompt string, kind protocol.TaskKind, origin protocol.Caller, creatorTaskID protocol.TaskID, boundRunnerID string, selector protocol.RunnerSelector, extraArgs []string, g authority.Grant, agentProfile string, run RunSpec) string {
	owner, _ := s.ownerOfLocked(creatorTaskID)
	return s.createLockedID(newTaskID(), repo, prompt, kind, origin, creatorTaskID, owner, boundRunnerID, selector, extraArgs, g, agentProfile, run, nil)
}

// createLockedID is createLocked under a caller-chosen id (a schedule's
// pre-chosen creation id, S-D22). The caller has checked the id is free.
// cred is non-nil for a credential task only (CreateCredential): it is
// created active rather than Queued, and its record carries the key.
func (s *TaskStore) createLockedID(id, repo, prompt string, kind protocol.TaskKind, origin protocol.Caller, creatorTaskID, owner protocol.TaskID, boundRunnerID string, selector protocol.RunnerSelector, extraArgs []string, g authority.Grant, agentProfile string, run RunSpec, cred *credentialFields) string {
	now := time.Now()
	g = boundToOwner(owner, g)
	s.tasks[id] = &TaskEntry{
		ID:             id,
		Owner:          owner,
		RepoPath:       repo,
		Prompt:         prompt,
		Kind:           kind,
		Origin:         origin,
		CreatorTaskID:  creatorTaskID,
		Capabilities:   g.Caps,
		Scope:          g.Scope,
		DelegateCaps:   g.DelegateCaps,
		DelegateScope:  g.DelegateScope,
		SpawnDepth:     g.SpawnDepth,
		MaxDescendants: g.MaxDescendants,
		AgentProfile:   agentProfile,
		Status:         protocol.TaskStatus_Queued,
		CreatedAt:      now,
		Run:            1,
		BoundRunnerID:  boundRunnerID,
		Selector:       selector,
		ExtraArgs:      extraArgs,
	}
	s.tasks[id].applyRunSpec(run, now.UnixNano())
	if cred != nil {
		cred.apply(s.tasks[id], now)
	}
	if creatorTaskID.Id == ([16]byte{}) {
		s.tasks[id].stampAuthority(AuthorityWrite{Source: protocol.AuthoritySource_OperatorSpawn})
	} else {
		s.tasks[id].stampAuthority(AuthorityWrite{Source: protocol.AuthoritySource_Spawn, Actor: creatorTaskID})
	}
	s.order = append(s.order, id)
	if s.wal != nil {
		creatorHex := ""
		if creatorTaskID.Id != ([16]byte{}) {
			creatorHex = hex.EncodeToString(creatorTaskID.Id[:])
		}
		ev := WALEvent{
			Type:       "task_created",
			TaskID:     id,
			Run:        1,
			RepoPath:   repo,
			Prompt:     prompt,
			Kind:       uint8(kind),
			OriginKind: uint8(origin.Kind), OriginSurface: uint8(origin.Surface),
			CreatorTaskID: creatorHex,
			BoundRunnerID: boundRunnerID,
			Selector:      selector,
			ExtraArgs:     extraArgs,
			Capabilities:  uint64(g.Caps),
			AgentProfile:  agentProfile,
			Owner:         ownerToWAL(owner),
		}
		s.tasks[id].runSpecToWAL(&ev)
		applyScopeToWAL(g.Scope, &ev)
		applyDelegationToWAL(g.DelegateCaps, g.DelegateScope, &ev)
		applyLimitsToWAL(g.SpawnDepth, g.MaxDescendants, &ev)
		s.tasks[id].applyAuthorityToWAL(&ev)
		if cred != nil {
			cred.toWAL(&ev, now)
		}
		if err := s.wal.Write(ev); err != nil {
			slog.Error("WAL write failed", "op", "task_created", "task_id", id, "err", err)
		}
	}
	return id
}

// GrantUpdate is a write of some halves of a task's Grant: each flag names a
// half to write from To, and a false one keeps the recorded value. The four
// halves re-grant independently, as the presence bits on the wire do.
type GrantUpdate struct {
	Caps, Scope, DelegateCaps, DelegateScope bool
	SpawnDepth, MaxDescendants               bool
	// TightenLimits writes each named spawn limit as the tighter of To's and
	// the recorded one (authority.MinLimit), read under the store's lock. A
	// schedule's firing sets it: a limit set on the task survives the firing,
	// and the schedule's stored limit still bounds it.
	TightenLimits bool
	To            authority.Grant
	// Unrestorable is what the granter is warned about, not a half to write:
	// the conditions and ranges this update narrows that it could not put back
	// (authority.Granter.Unrestorable).
	Unrestorable []authority.KeptChange
}

// Any reports whether the update writes anything.
func (u GrantUpdate) Any() bool {
	return u.Caps || u.Scope || u.DelegateCaps || u.DelegateScope || u.SpawnDepth || u.MaxDescendants
}

// applyLimits writes the spawn limits u names (only tightening them under
// u.TightenLimits).
func (e *TaskEntry) applyLimits(u GrantUpdate) {
	write := func(dst *protocol.SpawnLimit, to protocol.SpawnLimit) {
		if u.TightenLimits {
			to = authority.MinLimit(*dst, to)
		}
		*dst = to
	}
	if u.SpawnDepth {
		write(&e.SpawnDepth, u.To.SpawnDepth)
	}
	if u.MaxDescendants {
		write(&e.MaxDescendants, u.To.MaxDescendants)
	}
}

// applyBound writes the delegation-bound halves u names.
func (e *TaskEntry) applyBound(u GrantUpdate) {
	if u.DelegateCaps {
		e.DelegateCaps = u.To.DelegateCaps
	}
	if u.DelegateScope {
		e.DelegateScope = u.To.DelegateScope
	}
}

// Grant is the entry's authority as one value.
func (e TaskEntry) Grant() authority.Grant {
	return authority.Grant{Caps: e.Capabilities, Scope: e.Scope, DelegateCaps: e.DelegateCaps, DelegateScope: e.DelegateScope,
		SpawnDepth: e.SpawnDepth, MaxDescendants: e.MaxDescendants}
}

// AuthorityWrite is who is writing a task's authority: the kind of write and
// the acting task (zero for an operator). The store stamps it with the time.
type AuthorityWrite struct {
	Source protocol.AuthoritySource
	Actor  protocol.TaskID
}

// stampAuthority records a write of e's authority, now.
func (e *TaskEntry) stampAuthority(by AuthorityWrite) {
	e.AuthoritySource = by.Source
	e.AuthorityActor = by.Actor
	e.AuthorityAt = time.Now()
}

// applyAuthorityToWAL / authorityFromWAL are the WAL projection of the three
// provenance fields. Every event that carries them is a snapshot, so replay
// assigns rather than merges, and a legacy record replays as unknown.
func (e *TaskEntry) applyAuthorityToWAL(ev *WALEvent) {
	ev.AuthoritySource = uint8(e.AuthoritySource)
	ev.AuthorityActor = ""
	if e.AuthorityActor.Id != ([16]byte{}) {
		ev.AuthorityActor = hex.EncodeToString(e.AuthorityActor.Id[:])
	}
	ev.AuthorityAt = 0
	if !e.AuthorityAt.IsZero() {
		ev.AuthorityAt = e.AuthorityAt.UnixNano()
	}
}

func (e *TaskEntry) authorityFromWAL(ev WALEvent) {
	e.AuthoritySource = protocol.AuthoritySource(ev.AuthoritySource)
	e.AuthorityActor = taskIDFromHex(ev.AuthorityActor)
	e.AuthorityAt = time.Time{}
	if ev.AuthorityAt != 0 {
		e.AuthorityAt = time.Unix(0, ev.AuthorityAt)
	}
}

// writeCapsChangedLocked emits one task_caps_changed record carrying the
// task's post-change authority. Caller holds s.mu.
//
// The record is a snapshot, not a delta: replay assigns both halves from it,
// so a record that named only the field that changed would silently reset the
// other to its zero on the next restart.
func (s *TaskStore) writeCapsChangedLocked(e *TaskEntry) {
	if s.wal == nil {
		return
	}
	id := e.ID
	ev := WALEvent{
		Type: "task_caps_changed", TaskID: id,
		Capabilities: uint64(e.Capabilities),
	}
	applyScopeToWAL(e.Scope, &ev)
	applyDelegationToWAL(e.DelegateCaps, e.DelegateScope, &ev)
	applyLimitsToWAL(e.SpawnDepth, e.MaxDescendants, &ev)
	e.applyAuthorityToWAL(&ev)
	if err := s.wal.Write(ev); err != nil {
		slog.Error("WAL write failed", "op", "task_caps_changed", "task_id", id, "err", err)
	}
}

// SetProgress records a task's self-reported line and the stamp of the write.
// Any status is accepted: a line written just before the task ended is the one
// worth keeping. Nothing goes to the WAL — a progress line is state, not
// history, and a looping agent must not grow the log; a deliberate stop hands
// the lines over in one snapshot (progress_snapshot.go).
//
// The stamp only ever increases: two writes from one task can race, and the
// later clock reading may reach the lock first, while await-progress's
// baseline (since_progress_at) relies on "newer" meaning "written later". The
// returned entry carries the stamp actually stored.
func (s *TaskStore) SetProgress(id, text string, at int64) (TaskEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return TaskEntry{}, false
	}
	if at <= t.ProgressAt {
		at = t.ProgressAt + 1
	}
	t.Progress = text
	t.ProgressAt = at
	return *t, true
}

// SetLifecycle records a lifecycle report. Hooks run async, so two reports
// from one task can land out of order: one whose reporter stamp is older than
// the stored one is stale and changes nothing (an equal stamp is accepted).
// The server stamp only ever increases, as SetProgress's does.
func (s *TaskStore) SetLifecycle(id string, st protocol.LifecycleState, reportedAt, at int64) (TaskEntry, protocol.LifecycleSetStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return TaskEntry{}, protocol.LifecycleSetStatus_NotFound
	}
	if reportedAt < t.LifecycleReportedAt {
		return *t, protocol.LifecycleSetStatus_Stale
	}
	if at <= t.LifecycleAt {
		at = t.LifecycleAt + 1
	}
	t.Lifecycle = st
	t.LifecycleAt = at
	t.LifecycleReportedAt = reportedAt
	if st == protocol.LifecycleState_Working {
		t.LifecycleWorkingAt = at
	}
	return *t, protocol.LifecycleSetStatus_Ok
}

// progressLine is one task's progress line and lifecycle as the snapshot
// carries them.
type progressLine struct {
	TaskID              string `json:"task_id"`
	Progress            string `json:"progress"`
	ProgressAt          int64  `json:"progress_at"`
	Lifecycle           uint8  `json:"lifecycle"`
	LifecycleAt         int64  `json:"lifecycle_at"`
	LifecycleReportedAt int64  `json:"lifecycle_reported_at"`
	// LifecycleWorkingAt crosses a deliberate stop so a re-adopted background
	// run knows it had worked (pillar A, A-D13).
	LifecycleWorkingAt int64 `json:"lifecycle_working_at,omitempty"`
}

// progressLines returns every task that has ever written a line (cleared ones
// included: a clear is a write, with its own stamp) or reported a lifecycle.
func (s *TaskStore) progressLines() []progressLine {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []progressLine
	for id, t := range s.tasks {
		if t.ProgressAt != 0 || t.LifecycleAt != 0 {
			out = append(out, progressLine{TaskID: id, Progress: t.Progress, ProgressAt: t.ProgressAt,
				Lifecycle: uint8(t.Lifecycle), LifecycleAt: t.LifecycleAt, LifecycleReportedAt: t.LifecycleReportedAt,
				LifecycleWorkingAt: t.LifecycleWorkingAt})
		}
	}
	return out
}

// restoreProgress puts back a line the previous server held, verbatim — no
// stamp bump and no event: nothing was written, it is being remembered.
// false when the task is not in the store (pruned, or never replayed).
func (s *TaskStore) restoreProgress(l progressLine) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[l.TaskID]
	if !ok {
		return false
	}
	t.Progress = l.Progress
	t.ProgressAt = l.ProgressAt
	t.Lifecycle = protocol.LifecycleState(l.Lifecycle)
	t.LifecycleAt = l.LifecycleAt
	t.LifecycleReportedAt = l.LifecycleReportedAt
	t.LifecycleWorkingAt = l.LifecycleWorkingAt
	return true
}

// SetCaps rewrites a live task's authority: the capability bitmask, the scope,
// or both, according to the two presence flags.
//
// Unlike Resume it has NO terminal-state precondition — the point is to change
// a task that is still running. Enforcement re-reads the store on every
// request (see TaskHandler.callerCaps / scopeSet), so the new authority is in
// force from the target's next RPC with nothing restarted.
//
// Returns the post-change entry and whether the task existed. p is the
// re-grant permit for id (RequireRegrant, or a cascade's CascadeFrom); a
// task it does not cover is answered as a missing one.
func (s *TaskStore) SetCaps(p gate.Permit[gate.Regrant], id string, u GrantUpdate, by AuthorityWrite) (TaskEntry, bool) {
	if !p.Covers(id, 0) {
		return TaskEntry{}, false
	}
	s.mu.Lock()
	e, ok := s.tasks[id]
	if !ok {
		s.mu.Unlock()
		return TaskEntry{}, false
	}
	s.applyGrantUpdateLocked(e, u, by)
	snapshot := *e
	s.mu.Unlock()
	return snapshot, true
}

// applyGrantUpdateLocked writes u onto e, stamps who wrote it and records the
// result. It is the one authority write set_caps, its cascade and a
// credential's re-key share, so the credential mask (D14) is applied here
// once. Caller holds s.mu.
func (s *TaskStore) applyGrantUpdateLocked(e *TaskEntry, u GrantUpdate, by AuthorityWrite) {
	if e.Kind == protocol.TaskKind_Credential && !e.IsUser {
		u.To.Caps &^= CredentialMaskedCaps
		u.To.DelegateCaps &^= CredentialMaskedCaps
	}
	if u.Caps {
		e.Capabilities = u.To.Caps
	}
	if u.Scope {
		e.Scope = u.To.Scope
	}
	e.applyBound(u)
	e.applyLimits(u)
	e.boundAuthority()
	e.stampAuthority(by)
	s.writeCapsChangedLocked(e)
}

// writeParentChangedLocked emits one task_parent_changed record carrying the
// task's post-change parent. Caller holds s.mu. An all-zero parent marshals
// with the creator_task_id key absent (omitempty); for THIS event type absence
// means "set to zero" — the type itself carries the intent, unlike
// task_created where an absent key means the link was never set.
func (s *TaskStore) writeParentChangedLocked(e *TaskEntry, by protocol.TaskID) {
	e.ParentChangedBy = by
	e.ParentChangedAt = time.Now()
	if s.wal == nil {
		return
	}
	id, parent := e.ID, e.CreatorTaskID
	creatorHex := ""
	if parent.Id != ([16]byte{}) {
		creatorHex = hex.EncodeToString(parent.Id[:])
	}
	ev := WALEvent{Type: "task_parent_changed", TaskID: id, CreatorTaskID: creatorHex, ParentChangedAt: e.ParentChangedAt.UnixNano()}
	if by.Id != ([16]byte{}) {
		ev.ParentChangedBy = hex.EncodeToString(by.Id[:])
	}
	if err := s.wal.Write(ev); err != nil {
		slog.Error("WAL write failed", "op", "task_parent_changed", "task_id", id, "err", err)
	}
}

// SetParent re-points a task's parent link (running or ended); by is who does it (zero = the
// operator), recorded with the time beside the link. The subtree takes the new
// parent's owner with it (users spec §4.3): ErrOwnerRefused when it may not,
// ErrMoveUser for a user's own row. Cycle prevention is the HANDLER's job
// (authority.DescendantsOf) — by the time this runs the request is valid.
//
// p is the reparent permit (RequireReparent); without it nothing moves.
func (s *TaskStore) SetParent(p gate.Permit[gate.Reparent], id string, parent protocol.TaskID, by protocol.TaskID) (TaskEntry, error) {
	if !p.Covers(id, 0) {
		return TaskEntry{}, ErrNoSuchTask
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.tasks[id]
	if !ok {
		return TaskEntry{}, ErrNoSuchTask
	}
	if e.IsUser {
		return TaskEntry{}, ErrMoveUser
	}
	owner, err := s.ownerOfLocked(parent)
	if err != nil {
		owner = e.Owner // the new parent was pruned meanwhile: nothing says otherwise
	}
	if owner != e.Owner {
		if !isZeroOwner(by) {
			return TaskEntry{}, fmt.Errorf("%w: only the operator moves a task between owners", ErrOwnerRefused)
		}
		subtree := s.subtreeLocked(id)
		if err := checkMoveLocked(subtree, owner, s.RunnerServes); err != nil {
			return TaskEntry{}, err
		}
		s.setOwnerLocked(subtree, owner)
	}
	e.CreatorTaskID = parent
	s.writeParentChangedLocked(e, by)
	return *e, nil
}

// Typed errors SwapWithParent returns; the handler maps them to wire-level
// SetParentStatus codes (not_found / no_parent / parent_not_found).
var (
	ErrSwapNotFound      = errors.New("set_parent: task not found")
	ErrSwapNoParent      = errors.New("set_parent: task has no parent to swap with")
	ErrSwapParentMissing = errors.New("set_parent: parent record is gone")
	// ErrMoveUser: the task, or the parent it would swap with, is a user's own
	// row, which stays a root.
	ErrMoveUser = errors.New("set_parent: a user stays at the root of its tasks")
)

// SwapWithParent inverts id with its current parent A: id takes A's own parent
// (possibly the root) and A becomes id's child. Both links are rewritten under
// one hold of s.mu, so the two-cycle the equivalent two-call sequence forms
// transiently is never observable — which is why this path needs no cycle
// check. A's grandparent link is deliberately not validated: a dangling
// creator (pruned) is a state the store already reaches today, and rejecting
// it would make an unrelated prune block a reparent.
//
// op is the reparent permit (RequireReparentSwap); without it, ErrSwapNotFound.
// by is who does it, recorded on both tasks as SetParent records it.
func (s *TaskStore) SwapWithParent(op gate.Permit[gate.Reparent], id string, by protocol.TaskID) (target, former TaskEntry, err error) {
	if !op.Covers(id, 0) {
		return TaskEntry{}, TaskEntry{}, ErrSwapNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return TaskEntry{}, TaskEntry{}, ErrSwapNotFound
	}
	if t.CreatorTaskID.Id == ([16]byte{}) {
		return TaskEntry{}, TaskEntry{}, ErrSwapNoParent
	}
	pHex := hex.EncodeToString(t.CreatorTaskID.Id[:])
	p, ok := s.tasks[pHex]
	if !ok {
		return TaskEntry{}, TaskEntry{}, ErrSwapParentMissing
	}
	if p.IsUser {
		return TaskEntry{}, TaskEntry{}, ErrMoveUser
	}
	tid := taskIDFromHex(id)
	if tid.Id == ([16]byte{}) {
		return TaskEntry{}, TaskEntry{}, ErrSwapNotFound // store keys are valid hex by construction
	}
	t.CreatorTaskID, p.CreatorTaskID = p.CreatorTaskID, tid
	s.writeParentChangedLocked(t, by)
	s.writeParentChangedLocked(p, by)
	return *t, *p, nil
}

// ResumeError is the typed error TaskStore.Resume returns when the resume
// preconditions fail. The handler maps these to wire-level
// OpenInteractiveStatus_ResumeNotFound / _ResumeNotTerminal codes.
type ResumeError uint8

const (
	ResumeErrNotFound ResumeError = iota + 1
	ResumeErrNotTerminal
	// ResumeErrCredential: a credential task is re-keyed, never resumed
	// (credential-tasks D18). Resume would overwrite its kind and queue it
	// for a runner.
	ResumeErrCredential
	// ResumeErrRecordUnauthorized: the run says record, and nothing that may
	// store that flag covers the task (gate.RecordAuth).
	ResumeErrRecordUnauthorized
	// ResumeErrModeChangeWithConversation: the run keeps the agent's
	// conversation and its layout moves the task into or out of a worktree,
	// where that conversation is not (roots-file spec D10). The open handler
	// refuses it first; this is the guard for every other resumer (a
	// schedule's firing).
	ResumeErrModeChangeWithConversation
)

func (e ResumeError) Error() string {
	switch e {
	case ResumeErrNotFound:
		return "resume_not_found"
	case ResumeErrNotTerminal:
		return "resume_not_terminal"
	case ResumeErrCredential:
		return "a credential task is re-keyed, not resumed"
	case ResumeErrRecordUnauthorized:
		return "resume_record_unauthorized"
	case ResumeErrModeChangeWithConversation:
		return "mode_change_with_conversation: the layout switches the worktree mode, and the agent's conversation is not in the other directory; drop resume_conversation or the worktree choice"
	default:
		return "resume_unknown_error"
	}
}

// Resume re-queues an existing terminal TaskEntry under the SAME id with a
// fresh prompt + extra-args + selector + bound-runner. The transition is
// performed under s.mu so two concurrent Resume calls cannot both observe
// the task as terminal — the second caller sees ResumeErrNotTerminal because
// the first has already flipped Status back to Queued. This is the
// multi-resume guard.
//
// Repo path is intentionally NOT mutable on resume: the whole point of
// reusing the id is that the runner re-attaches its worktree to the retained
// `harness/<id>` branch under the original repo, so claude's project key
// matches the previous run. Callers that pass a mismatching repo are wrong;
// the handler validates that before reaching this method.
//
// PeekRepo returns the existing entry's repo so the handler can resolve
// runner candidates without first holding the lock. Use it before Resume.
//
// Returns the post-reset TaskEntry snapshot on success.
//
// newKind and agentProfile make mode (Kind) and profile per-open,
// latest-recorded attributes (spec §4c / §4b): each resume records which
// mode it was invoked as (Interactive or Stream; before A3 a submit resume
// recorded Oneshot) and which profile was resolved for this open, independent of the values
// the task was originally Created with.
//
// by is what may resume id (a request's resume target permit, or a schedule
// firing); a task it does not cover is answered ResumeErrNotFound. rec is
// what may store run.Record on it, and may be nil when the run does not
// record.
func (s *TaskStore) Resume(by gate.ResumeAuth, rec gate.RecordAuth, id, prompt string, extraArgs []string, selector protocol.RunnerSelector, boundRunnerID string, resumedBy protocol.Caller, u GrantUpdate, newKind protocol.TaskKind, agentProfile string, resumer protocol.TaskID, resumeConversation bool, run RunSpec) (TaskEntry, error) {
	if by == nil || !by.CoversResume(id) {
		return TaskEntry{}, ResumeErrNotFound
	}
	if run.Record && (rec == nil || !rec.CoversRecord(id)) {
		return TaskEntry{}, ResumeErrRecordUnauthorized
	}
	if err := by.RefuseStart(authority.AgentStart{Agent: agentProfile, Args: extraArgs, Prompt: prompt}); err != nil {
		return TaskEntry{}, &AgentRefusedError{err}
	}
	s.mu.Lock()
	e, ok := s.tasks[id]
	if !ok {
		s.mu.Unlock()
		return TaskEntry{}, ResumeErrNotFound
	}
	if e.Kind == protocol.TaskKind_Credential {
		s.mu.Unlock()
		return TaskEntry{}, ResumeErrCredential
	}
	switch e.Status {
	case protocol.TaskStatus_Succeeded,
		protocol.TaskStatus_Failed,
		protocol.TaskStatus_Cancelled:
		// terminal — proceed
	default:
		s.mu.Unlock()
		return TaskEntry{}, ResumeErrNotTerminal
	}
	if resumeConversation {
		if base := e.recordedMode(); base != nil && run.Layout.changesWorktree(*base) {
			s.mu.Unlock()
			return TaskEntry{}, ResumeErrModeChangeWithConversation
		}
	}

	// Reset the per-run fields. CreatedAt is preserved (first submission
	// time stays meaningful in List output); StartedAt/EndedAt/ExitCode/
	// DiffInfo/AssignedTo/WorktreeDir all become "fresh run" defaults.
	// CreatorTaskID is intentionally NOT reset — resume never touches the
	// parent link; SetParent/SwapWithParent (operator-only) are the only
	// writers after Create.
	// A task recorded before per-root modes takes the mode it ran under from
	// where it ran, before the fresh run forgets it (roots-file spec §5.4).
	if e.Mode == nil {
		e.Mode = e.recordedMode()
	}
	e.Status = protocol.TaskStatus_Queued
	e.AssignedTo = protocol.RunnerID{}
	e.AssignedHost = RunnerHost{}
	e.WorktreeDir = ""
	e.ExecRunPlace = protocol.ExecRunPlace_Unknown
	e.StartedAt = nil
	e.EndedAt = nil
	e.ExitCode = nil
	e.ErrorMsg = nil
	e.Prompt = prompt
	e.ExtraArgs = extraArgs
	e.ResumeConversation = resumeConversation
	e.Selector = selector
	e.BoundRunnerID = boundRunnerID
	e.ResumedBy = resumedBy
	e.Kind = newKind
	e.AgentProfile = agentProfile
	// The resumed run may report from another runner host whose clock is
	// behind this one's; its first lifecycle report must not read as stale.
	e.LifecycleReportedAt = 0
	// The run mode and conditions are the request's alone (A-D7): nothing of
	// the previous run's carries over, its end included.
	e.applyRunSpec(run, time.Now().UnixNano())
	e.Run++

	if s.wal != nil {
		ev := WALEvent{
			Type:          "task_resumed",
			TaskID:        id,
			Run:           e.Run,
			Prompt:        prompt,
			ExtraArgs:     extraArgs,
			Selector:      selector,
			BoundRunnerID: boundRunnerID,
			ResumedByKind: uint8(resumedBy.Kind), ResumedBySurface: uint8(resumedBy.Surface),
			Kind:         uint8(newKind),
			AgentProfile: agentProfile,
			// Per-open like the prompt: a resume still Queued when the server
			// restarts must come back asking for the same conversation.
			ResumeConversation: resumeConversation,
		}
		e.runSpecToWAL(&ev)
		if err := s.wal.Write(ev); err != nil {
			slog.Error("WAL write failed", "op", "task_resumed", "task_id", id, "err", err)
		}
	}

	if u.Any() {
		if u.Caps {
			e.Capabilities = u.To.Caps
		}
		if u.Scope {
			e.Scope = u.To.Scope
		}
		e.applyBound(u)
		e.applyLimits(u)
		e.boundAuthority()
		// One event carries the post-change state of BOTH halves, whichever was
		// asked for: replay applies what the record says, so writing only the
		// changed half would leave the other reading as its zero on restart.
		e.stampAuthority(AuthorityWrite{Source: protocol.AuthoritySource_Resume, Actor: resumer})
		s.writeCapsChangedLocked(e)
	}

	snapshot := *e
	onCreate := s.OnCreate
	s.mu.Unlock()

	// Reuse OnCreate so downstream wiring (pubsub task_queued) treats the
	// resumed task like a fresh queue arrival. The task is already in s.tasks
	// under the original id, so any per-id state these hooks set up must be
	// idempotent.
	if onCreate != nil {
		onCreate(id)
	}
	s.deadlineSet(snapshot.QueueDeadlineAt != 0)
	return snapshot, nil
}

// PeekRepo returns the RepoPath + Kind for an existing TaskEntry without
// transitioning it. Used by the resume path in handleOpenInteractive
// so candidate resolution runs against the original repo (the request's
// RepoPath is ignored on resume — only the original worktree is meaningful).
// Returns ok=false if the id does not exist.
func (s *TaskStore) PeekRepo(id string) (repo string, kind protocol.TaskKind, ok bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, exists := s.tasks[id]
	if !exists {
		return "", 0, false
	}
	return e.RepoPath, e.Kind, true
}

// Get returns a value snapshot of the TaskEntry for id.
// The returned value is independent of the internal map.
func (s *TaskStore) Get(id string) (TaskEntry, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.tasks[id]
	if !ok {
		return TaskEntry{}, false
	}
	return *e, true
}

// Assign transitions the task to Running, recording the runner and worktree.
// Allowed source states: Queued (initial dispatch) and Detached (re-attach).
// For a Detached → Running transition, DetachedAt is cleared and IsAttached
// is set to true (a new client has taken the session).
// rootMode is the mode of the task's root on the assigned runner (workModeOf;
// nil for an old runner), runnerWideSkills that runner's
// RunnerEntry.SkillsInjected. Parameters rather than a registry lookup inside
// the store so the compiler names every dispatch site when their meaning
// changes; both (scheduler, handleOpenInteractive) already hold the
// RunnerEntry.
func (s *TaskStore) Assign(id string, runner protocol.RunnerID, host RunnerHost, worktreeDir string, rootMode *WorkMode, runnerWideSkills bool) {
	s.assign(id, runner, host, worktreeDir, rootMode, runnerWideSkills, false)
}

// AssignIfQueued is Assign for a task that must still be Queued, checked and
// moved under one hold of the lock: Tick's placement of a background task
// uses it so a cancel (a human's, or a queue timeout's) landing after Tick's
// queue snapshot is not turned back into Running. Reports whether it assigned.
func (s *TaskStore) AssignIfQueued(id string, runner protocol.RunnerID, host RunnerHost, rootMode *WorkMode, runnerWideSkills bool) bool {
	return s.assign(id, runner, host, "", rootMode, runnerWideSkills, true)
}

func (s *TaskStore) assign(id string, runner protocol.RunnerID, host RunnerHost, worktreeDir string, rootMode *WorkMode, runnerWideSkills bool, requireQueued bool) bool {
	now := time.Now()
	s.mu.Lock()
	e, ok := s.tasks[id]
	if !ok || (requireQueued && e.Status != protocol.TaskStatus_Queued) {
		s.mu.Unlock()
		return false
	}
	wasDetached := e.Status == protocol.TaskStatus_Detached
	e.Status = protocol.TaskStatus_Running
	e.AssignedTo = runner
	e.AssignedHost = host
	e.WorktreeDir = worktreeDir
	// The first run decides a task's mode from its root; later runs keep it
	// (roots-file spec D8), and an opener's choice applies over either. A
	// runner that declared no modes (an old one) is sent none and runs in its
	// own runner-wide mode, so nothing is decided here for it: the choice
	// stays pending for a runner that can honour it, the mode is recorded
	// from where the run actually started (SetWorktreeDir), and the skills
	// shown are that runner's — re-stamped on re-attach too, as a Detached
	// task can come back on a different runner.
	skillsInjected := runnerWideSkills
	if rootMode != nil {
		if e.Layout != nil || e.Mode == nil {
			base := *rootMode
			if e.Mode != nil {
				base = *e.Mode
			}
			m := e.Layout.apply(base)
			e.Mode, e.Layout = &m, nil
		}
		skillsInjected = e.Mode.Inject
	}
	e.SkillsInjected = skillsInjected
	if !wasDetached {
		// Initial dispatch: record StartedAt. A background run's deadline
		// counts from here, on the server clock (A-D10).
		e.StartedAt = &now
		if e.RunMode == protocol.RunMode_Background && e.Cond.Deadline > 0 {
			e.DeadlineAt = now.Add(e.Cond.Deadline).UnixNano()
		}
		e.QueueDeadlineAt = 0
	} else {
		// Re-attach: clear the detached-at timestamp and mark as attached.
		e.DetachedAt = 0
		e.IsAttached = true
	}
	var onAssign func(string, string, string)
	if !wasDetached {
		// Initial dispatch only: persist to WAL and fire the pubsub hook.
		// Re-attach (Detached→Running) is a runtime-only state flip; emitting
		// task_assigned would overwrite StartedAt on WAL replay, and the
		// OnAssign hook would publish a duplicate TaskAssigned pubsub event.
		if s.wal != nil {
			if err := s.wal.Write(WALEvent{Type: "task_assigned", TaskID: id, RunnerID: runner.Hex(), RunnerKey: hostKeyToWAL(host), RunnerHostname: host.Hostname, RunnerIsolated: host.IsolatedState, WorktreeDir: worktreeDir, SkillsInjected: skillsInjected, Mode: e.Mode, Layout: e.Layout, DeadlineNs: e.DeadlineAt, Ts: now.UnixNano()}); err != nil {
				slog.Error("WAL write failed", "op", "task_assigned", "task_id", id, "err", err)
			}
		}
		onAssign = s.OnAssign
	}
	deadline := e.DeadlineAt != 0
	s.mu.Unlock()
	if onAssign != nil {
		onAssign(id, runner.Hex(), worktreeDir)
	}
	s.deadlineSet(deadline)
	return true
}

// Finish marks the task terminal. exit==0 → Succeeded; non-zero → Failed.
// It records ExitCode, DiffInfo, and EndedAt.
//
// Allowed source states: Running, Detached, AND Cancelled. Cancelled is a
// "user intent / SIGTERM-in-flight" marker, not a final outcome — when the
// runner's TaskFinished arrives later, that exit code IS the real outcome
// and should overwrite Cancelled so the task list reflects what claude
// actually did. Already-Succeeded/Failed states are skipped (no-op):
// those are real terminal outcomes set by an earlier Finish, and a
// duplicate or late-arriving Finish must not corrupt them.
func (s *TaskStore) Finish(id string, exit int32, errorMsg []byte) {
	now := time.Now()
	s.mu.Lock()
	e, ok := s.tasks[id]
	if !ok {
		s.mu.Unlock()
		return
	}
	switch e.Status {
	case protocol.TaskStatus_Succeeded, protocol.TaskStatus_Failed:
		// Already in a real terminal state — keep it. (Cancelled is
		// intentionally NOT in this list; see the doc comment above.)
		s.mu.Unlock()
		return
	}
	var finalStatus protocol.TaskStatus
	if exit == 0 {
		finalStatus = protocol.TaskStatus_Succeeded
	} else {
		finalStatus = protocol.TaskStatus_Failed
	}
	// A cancel already said why the run ended; the runner's report after it
	// only says how the process answered (A-D11). Otherwise -1 is the runner's
	// own refusal or failure (finishWithError), anything else the process.
	if e.Status != protocol.TaskStatus_Cancelled {
		if exit == -1 {
			e.EndReason = protocol.EndReason_Failed
		} else {
			e.EndReason = protocol.EndReason_ProcessExit
		}
	}
	e.DeadlineAt, e.QueueDeadlineAt = 0, 0
	e.Status = finalStatus
	e.IsAttached = false
	exitCopy := exit
	e.ExitCode = &exitCopy
	e.ErrorMsg = errorMsg
	e.EndedAt = &now
	if s.wal != nil {
		if err := s.wal.Write(WALEvent{Type: "task_finished", TaskID: id, ExitCode: &exitCopy, DiffInfo: errorMsg, EndReason: uint8(e.EndReason), Ts: now.UnixNano()}); err != nil {
			slog.Error("WAL write failed", "op", "task_finished", "task_id", id, "err", err)
		}
	}
	s.writeUsageLocked(id, e)
	onFinish := s.OnFinish
	s.mu.Unlock()
	if onFinish != nil {
		onFinish(id, exit, finalStatus)
	}
}

// Cancel sets the task to Cancelled and records EndedAt. Idempotent: if the
// task is already Succeeded or Failed, the call is a no-op; if it is already
// Cancelled, only OnCancelRepeated fires.
// Allowed source states: Queued, Running, and Detached (non-terminal states).
func (s *TaskStore) Cancel(id string, reason protocol.EndReason, by protocol.TaskID) {
	s.cancel(id, reason, by, nil)
}

// CancelBackgroundRun is the automatic end of a background run (pillar A,
// A-D8): it cancels only if the task is still the same background run the
// decision was made about — background, and not switched since switchedAt —
// checked under the same lock as the cancel, so a deadline or turn-end fire
// that loses a race with a switch to foreground (or a resume) cancels
// nothing. Reports whether it cancelled.
func (s *TaskStore) CancelBackgroundRun(id string, reason protocol.EndReason, switchedAt int64) bool {
	return s.cancel(id, reason, protocol.TaskID{}, func(e *TaskEntry) bool {
		return e.RunMode == protocol.RunMode_Background && e.ModeSwitchedAt == switchedAt
	})
}

// CancelRunningRun cancels the task only if it is still Running and still on
// run, checked under the same lock as the cancel: the end of one run's session
// must not cancel the run a resume started since.
func (s *TaskStore) CancelRunningRun(id string, run uint32, reason protocol.EndReason) bool {
	return s.cancel(id, reason, protocol.TaskID{}, func(e *TaskEntry) bool {
		return e.Run == run && e.Status == protocol.TaskStatus_Running
	})
}

func (s *TaskStore) cancel(id string, reason protocol.EndReason, by protocol.TaskID, still func(*TaskEntry) bool) bool {
	now := time.Now()
	s.mu.Lock()
	e, ok := s.tasks[id]
	if !ok || (still != nil && !still(e)) {
		s.mu.Unlock()
		return false
	}
	// Idempotent: skip if already terminal. Held is deliberately NOT here:
	// cancelling a held task is an operator action the hold design requires,
	// and since CancelTask can never be delivered to a held task's runner, the
	// store transition IS the cancel — what kills the child is its absence
	// from the accepted list when that runner reconnects.
	switch e.Status {
	case protocol.TaskStatus_Succeeded, protocol.TaskStatus_Failed:
		s.mu.Unlock()
		return false
	case protocol.TaskStatus_Cancelled:
		onRepeat := s.OnCancelRepeated
		s.mu.Unlock()
		if onRepeat != nil {
			onRepeat(id)
		}
		return false
	}
	e.Status = protocol.TaskStatus_Cancelled
	e.IsAttached = false
	e.EndedAt = &now
	e.EndReason = reason
	e.CancelledBy = by
	e.DeadlineAt, e.QueueDeadlineAt = 0, 0
	if s.wal != nil {
		ev := WALEvent{Type: "task_cancelled", TaskID: id, EndReason: uint8(reason), Ts: now.UnixNano()}
		if by.Id != ([16]byte{}) {
			ev.CancelledBy = hex.EncodeToString(by.Id[:])
		}
		if err := s.wal.Write(ev); err != nil {
			slog.Error("WAL write failed", "op", "task_cancelled", "task_id", id, "err", err)
		}
	}
	s.writeUsageLocked(id, e)
	onCancel := s.OnCancel
	s.mu.Unlock()
	if onCancel != nil {
		onCancel(id)
	}
	return true
}

// MarkFailed transitions a non-terminal task to Failed, recording reason in DiffInfo.
// Idempotent: if the task is already in a terminal state (Succeeded, Failed, Cancelled),
// the call is a no-op. Emits a "task_failed" WAL event with the reason string.
// This is the preferred path for server-internal failures (e.g. runner disconnected)
// where there is no meaningful exit code.
// Allowed source states: Queued, Running, and Detached (non-terminal states).
//
// It fires OnFinish, which is what puts the transition on tasks.status. Every
// other terminal edge announced itself — Finish through OnFinish, Cancel
// through OnCancel, FailHeld below through OnFinish — and this one wrote the
// store and the WAL and told nobody, so a runner disconnect (failAndRevokeTasksOf
// runs every task it held through here) moved a Detached session to Failed in
// silence and an event-driven client kept the row on Detached.
//
// Two neighbours hid that: OnRemove publishes runner_offline right after, and
// the TUI re-snapshots on any runner event, while the WebUI polls anyway.
// Neither reaches rebindHeldSessions, which fails a task from its own goroutine
// after the runner event has already gone out.
//
// OnFinish rather than a hook of its own, because FailHeld answers this same
// question (a Failed with no exit code) that way, and a second hook would let
// the server wiring grow a publisher for one and not the other. -1 is
// FailHeld's sentinel too, and reaches the EVENT only: e.ExitCode stays nil
// here as it does there, so a listing still reports no exit code for a task
// that never produced one.
func (s *TaskStore) MarkFailed(id, reason string) {
	now := time.Now()
	s.mu.Lock()
	e, ok := s.tasks[id]
	if !ok {
		s.mu.Unlock()
		return
	}
	// Idempotent: skip if already terminal.
	//
	// Held is in this set for a different reason, and it is the reason the
	// guard lives HERE rather than at the one current call site. A held task's
	// child is alive on a runner that agreed to keep it, so the ONLY things
	// entitled to end that hold are the hold's own paths: the runner coming
	// back without the task, the deadline passing, or the operator cancelling
	// it. The disconnect path must not, and neither must the next caller
	// somebody adds — a runner-disconnected failure written over a live hold
	// leaves the WAL saying Failed while the child runs on.
	// FailHeld is the door out of Held to Failed; it is the only one.
	switch e.Status {
	case protocol.TaskStatus_Succeeded, protocol.TaskStatus_Failed,
		protocol.TaskStatus_Cancelled, protocol.TaskStatus_Held:
		s.mu.Unlock()
		return
	}
	e.Status = protocol.TaskStatus_Failed
	e.IsAttached = false
	e.EndedAt = &now
	e.ErrorMsg = []byte(reason)
	e.EndReason = protocol.EndReason_Failed
	e.DeadlineAt, e.QueueDeadlineAt = 0, 0
	if s.wal != nil {
		if err := s.wal.Write(WALEvent{Type: "task_failed", TaskID: id, Reason: reason, EndReason: uint8(protocol.EndReason_Failed), Ts: now.UnixNano()}); err != nil {
			slog.Error("WAL write failed", "op", "task_failed", "task_id", id, "err", err)
		}
	}
	s.writeUsageLocked(id, e)
	onFinish := s.OnFinish
	s.mu.Unlock()
	// Outside the lock, like every other hook here: the publisher reads the
	// store back (publishTaskEvent looks up TaskKind) and would deadlock on
	// s.mu otherwise. Past the terminal check, so the second call on an
	// already-failed task stays the no-op it advertises and cannot make a
	// subscriber's row flap.
	if onFinish != nil {
		onFinish(id, -1, protocol.TaskStatus_Failed)
	}
}

// SetWorktreeDir updates the worktree path for a task (called when the runner reports TaskStarted).
// Returns false if the task is not present.
//
// A task with no recorded mode (it ran on a runner that declared none) gets
// the one it actually started with — in the repo itself or not, its
// injection the runner's — written to the WAL, since WorktreeDir is not
// persisted and a later resume must not take its root's mode instead.
func (s *TaskStore) SetWorktreeDir(id, wt string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return false
	}
	t.WorktreeDir = wt
	if t.Mode == nil && wt != "" {
		t.Mode = t.recordedMode()
		if s.wal != nil {
			if err := s.wal.Write(WALEvent{Type: "task_work_mode", TaskID: id, Mode: t.Mode, Ts: time.Now().UnixNano()}); err != nil {
				slog.Error("WAL write failed", "op", "task_work_mode", "task_id", id, "err", err)
			}
		}
	}
	return true
}

// reportedExecRunPlace is a place a runner may report, as the store keeps it:
// host, sandbox or refused, and unknown for anything else — a value a later
// runner knows and this server does not, or withheld, which only the server
// says (parentRow). Never one of the places this server does know.
func reportedExecRunPlace(p protocol.ExecRunPlace) protocol.ExecRunPlace {
	switch p {
	case protocol.ExecRunPlace_Host, protocol.ExecRunPlace_Sandbox, protocol.ExecRunPlace_Refused:
		return p
	}
	return protocol.ExecRunPlace_Unknown
}

// SetExecRunPlace records where an exec admitted through exec_run runs for
// the task's current run (TaskEntry.ExecRunPlace), from its runner's report
// after the start. Written to the WAL: a server restarted on purpose
// re-adopts the run, and the runner does not report again.
func (s *TaskStore) SetExecRunPlace(id string, place protocol.ExecRunPlace) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return false
	}
	place = reportedExecRunPlace(place)
	if t.ExecRunPlace == place {
		return true
	}
	t.ExecRunPlace = place
	if s.wal != nil {
		if err := s.wal.Write(WALEvent{Type: "task_exec_place", TaskID: id, ExecRunPlace: uint8(place), Ts: time.Now().UnixNano()}); err != nil {
			slog.Error("WAL write failed", "op", "task_exec_place", "task_id", id, "err", err)
		}
	}
	return true
}

// SetResumeConversation records whether this queued/run task should ask the
// runner to resume agent-side conversation state when it starts.
func (s *TaskStore) SetResumeConversation(id string, resumeConversation bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return false
	}
	t.ResumeConversation = resumeConversation
	return true
}

// SetDetached transitions a task from Running → Detached. It records the
// detach timestamp and clears IsAttached.
//
// Detached state is ephemeral (lost on server restart by design — see spec §9).
// No WAL event is written for this transition.
//
// Returns an error if the task is not found or not currently Running.
func (s *TaskStore) SetDetached(id string) error {
	now := time.Now()
	s.mu.Lock()
	t, ok := s.tasks[id]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("task %q not found", id)
	}
	if t.Status != protocol.TaskStatus_Running {
		status := t.Status
		s.mu.Unlock()
		return fmt.Errorf("SetDetached: task %q status is %v, want Running", id, status)
	}
	t.Status = protocol.TaskStatus_Detached
	t.IsAttached = false
	t.DetachedAt = uint64(now.UnixNano())
	s.mu.Unlock()
	return nil
}

// CountByStatus is how many tasks are in one status right now. Used by the
// shutdown path to tell "the hold already ran" from "nobody has run one".
func (s *TaskStore) CountByStatus(st protocol.TaskStatus) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, t := range s.tasks {
		if t.Status == st {
			n++
		}
	}
	return n
}

// FailHeld ends a hold by failing the task, and is the only path that may.
// MarkFailed refuses a Held task on purpose (see its switch), so this exists to
// be the small, greppable set of callers entitled to do it:
//
//   - the deadline passed with no runner coming back ("hold_expired")
//   - the runner reconnected and did NOT report this task
//     ("not_held_by_runner")
//
// Both mean the child is gone or unreachable, which is what separates them from
// a disconnect: a disconnect is the CAUSE of a hold, not a reason to end one.
func (s *TaskStore) FailHeld(id, reason string) {
	now := time.Now()
	s.mu.Lock()
	e, ok := s.tasks[id]
	if !ok {
		s.mu.Unlock()
		return
	}
	if e.Status != protocol.TaskStatus_Held {
		s.mu.Unlock()
		return
	}
	e.Status = protocol.TaskStatus_Failed
	e.IsAttached = false
	e.EndedAt = &now
	e.ErrorMsg = []byte(reason)
	e.HoldID = ""
	e.HoldDeadline = 0
	e.EndReason = protocol.EndReason_Failed
	e.DeadlineAt, e.QueueDeadlineAt = 0, 0
	if s.wal != nil {
		if err := s.wal.Write(WALEvent{Type: "task_failed", TaskID: id, Reason: reason, EndReason: uint8(protocol.EndReason_Failed), Ts: now.UnixNano()}); err != nil {
			slog.Error("WAL write failed", "op", "task_failed", "task_id", id, "err", err)
		}
	}
	s.writeUsageLocked(id, e)
	onFinish := s.OnFinish
	s.mu.Unlock()
	if onFinish != nil {
		onFinish(id, -1, protocol.TaskStatus_Failed)
	}
}

// MarkHold moves a task to Held: a deliberate shutdown asked its runner to keep
// the child alive with no server, and the runner acked it by task id.
//
// It REFUSES anything that is not Running or Detached, and that refusal is the
// point rather than defensiveness: the ack window is wide enough for a
// TaskFinished to land in it, and because WAL replay is order-sensitive a
// task_held written after that task's task_finished would win — the next
// server would then offer a task whose child has already exited. The check
// and the record are made in one hold of the lock, as the finish path makes
// its own, which closes the race with no coordination between the two.
//
// The WAL write happens here, inside the store, the way task_assigned does
// (see Assign): a caller that wrote the record itself could not have made the
// status check and the write atomic.
func (s *TaskStore) MarkHold(id, runnerIdentityHex, holdIDHex string, deadlineNs int64) error {
	s.mu.Lock()
	t, ok := s.tasks[id]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("MarkHold: task %q not found", id)
	}
	if t.Status != protocol.TaskStatus_Running && t.Status != protocol.TaskStatus_Detached {
		status := t.Status
		s.mu.Unlock()
		return fmt.Errorf("MarkHold: task %q status is %v, want Running or Detached", id, status)
	}
	t.Status = protocol.TaskStatus_Held
	t.HoldID = holdIDHex
	t.HoldDeadline = deadlineNs
	if s.wal != nil {
		if err := s.wal.Write(WALEvent{
			Type: "task_held", TaskID: id, RunnerID: runnerIdentityHex,
			HoldID: holdIDHex, HoldDeadlineNs: deadlineNs,
			Ts: time.Now().UnixNano(),
		}); err != nil {
			slog.Error("WAL write failed", "op", "task_held", "task_id", id, "err", err)
		}
	}
	s.writeUsageLocked(id, t)
	onHold := s.OnHold
	s.mu.Unlock()
	// After the WAL write, so a subscriber that reacts to the event cannot
	// observe a hold the log does not yet carry. The event is best-effort by
	// nature — the server publishing it is on its way out — and the ordering
	// costs nothing.
	if onHold != nil {
		onHold(id)
	}
	return nil
}

// MarkReadopted closes a hold: the runner came back still holding this task and
// the server accepted it.
//
// detached picks the status this lands on, and the two are not variants of one
// transition — they are what re-adoption MEANS for the two kinds. A session
// (interactive/stream) comes back with a live child and no client, which is
// Detached; a oneshot (only a runner from before A3 can still hold one) has
// no client to be missing and comes back Running.
//
// It lands there in ONE hold of the lock rather than passing through Running
// and being moved on by SetDetached. The intermediate had no reader — it
// existed only because SetDetached refuses any source but Running — and
// publishing it would have made every re-adopted session announce a Running it
// was never in. DetachedAt is stamped here for the same reason.
//
// The task_readopted record is not an audit trail. Without it task_held stays
// the last word about the task, so a SECOND restart would offer it for
// re-adoption again against the previous hold's id. It carries no status:
// replay lands on Running for both kinds, because Detached is ephemeral by
// design (see SetDetached) and a replay has no session to be detached from.
func (s *TaskStore) MarkReadopted(id, runnerIdentityHex, holdIDHex string, detached bool) error {
	now := time.Now()
	s.mu.Lock()
	t, ok := s.tasks[id]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("MarkReadopted: task %q not found", id)
	}
	if t.Status != protocol.TaskStatus_Held {
		status := t.Status
		s.mu.Unlock()
		return fmt.Errorf("MarkReadopted: task %q status is %v, want Held", id, status)
	}
	t.Status = protocol.TaskStatus_Running
	if detached {
		t.Status = protocol.TaskStatus_Detached
		t.IsAttached = false
		t.DetachedAt = uint64(now.UnixNano())
	}
	t.HoldID = ""
	t.HoldDeadline = 0
	settled := t.Status
	if s.wal != nil {
		if err := s.wal.Write(WALEvent{
			Type: "task_readopted", TaskID: id, RunnerID: runnerIdentityHex,
			HoldID: holdIDHex, Ts: now.UnixNano(),
		}); err != nil {
			slog.Error("WAL write failed", "op", "task_readopted", "task_id", id, "err", err)
		}
	}
	onReadopt := s.OnReadopt
	s.mu.Unlock()
	if onReadopt != nil {
		onReadopt(id, settled)
	}
	return nil
}

// MarkAttached updates the IsAttached field for a task. Called by SessionMux
// hooks when a client attaches or detaches from the interactive session.
// If attached==true and the task is currently Detached, the status is
// transitioned back to Running and DetachedAt is cleared.
// Returns false if the task is not present.
//
// Note: no OnAssign hook fires. The pubsub TaskAssigned event is reserved
// for initial dispatch; re-attach is a runtime-only state change that
// SessionMux owns. Callers expecting pubsub parity with Assign should not
// use this path for the initial Queued→Running transition.
func (s *TaskStore) MarkAttached(id string, attached bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return false
	}
	t.IsAttached = attached
	if attached && t.Status == protocol.TaskStatus_Detached {
		t.Status = protocol.TaskStatus_Running
		t.DetachedAt = 0
	}
	return true
}

// SetRingBufferBytes updates the cached ring-buffer size for a task.
// Called by the SessionMux owner whenever the ring buffer is trimmed or
// resized. Purely informational — used in task-list display.
// Returns false if the task is not present.
func (s *TaskStore) SetRingBufferBytes(id string, n uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return false
	}
	t.RingBufferBytes = n
	return true
}

// ReplayEvents reconstructs in-memory state from a WAL. Must be called BEFORE the TaskStore is used.
// Tasks left in Running state after replay are forced to Failed (the runner is presumed lost across restart).
func (s *TaskStore) ReplayEvents(events []WALEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// A task_restored CANCELS the task_pruned before it. Both records stay in
	// the log -- the WAL is append-only -- so a replay that honoured every
	// prune would undo every restore on the next restart, which is what
	// TestRestoreSurvivesAReplayOfTheWholeWAL found. Per OCCURRENCE, not per
	// id: prune, restore, prune ends pruned, and the last record wins.
	lastRestore := map[string]int{}
	for i, ev := range events {
		if ev.Type == "task_restored" {
			lastRestore[ev.TaskID] = i
		}
	}
	for i, ev := range events {
		switch ev.Type {
		case "task_created":
			// Origin is best-effort: legacy WAL entries (pre-ii) lack
			// the origin_kind field and unmarshal to 0 (Unspecified),
			// which is exactly the desired default.
			// Selector and BoundRunnerID default to zero/empty for pre-3.1
			// WAL entries, which is the correct "any runner" sentinel.
			// CreatorTaskID decodes from hex; empty/invalid → zero value.
			var creatorTaskID protocol.TaskID
			if ev.CreatorTaskID != "" {
				raw, err := hex.DecodeString(ev.CreatorTaskID)
				if err == nil && len(raw) == 16 {
					copy(creatorTaskID.Id[:], raw)
				}
			}
			s.tasks[ev.TaskID] = &TaskEntry{
				ID:            ev.TaskID,
				RepoPath:      ev.RepoPath,
				Prompt:        ev.Prompt,
				Kind:          protocol.TaskKind(ev.Kind),
				Origin:        storedCaller(ev.OriginKind, ev.OriginSurface),
				CreatorTaskID: creatorTaskID,
				Capabilities:  protocol.Capability(ev.Capabilities),
				Scope:         scopeFromWAL(ev),
				AgentProfile:  ev.AgentProfile,
				Status:        protocol.TaskStatus_Queued,
				CreatedAt:     time.Unix(0, ev.Ts),
				BoundRunnerID: ev.BoundRunnerID,
				Selector:      ev.Selector,
				ExtraArgs:     ev.ExtraArgs,
				Owner:         ownerFromWAL(ev.TaskID, ev.Owner),
			}
			s.tasks[ev.TaskID].authorityFromWAL(ev)
			s.tasks[ev.TaskID].DelegateCaps, s.tasks[ev.TaskID].DelegateScope = delegationFromWAL(ev)
			s.tasks[ev.TaskID].SpawnDepth, s.tasks[ev.TaskID].MaxDescendants = limitsFromWAL(ev)
			s.tasks[ev.TaskID].runSpecFromWAL(ev)
			// A record from before A1 carries no run: a create is run 1.
			s.tasks[ev.TaskID].Run = max(ev.Run, 1)
			if t := s.tasks[ev.TaskID]; t.Kind == protocol.TaskKind_Credential {
				// Created active, not Queued (D19). LastUsedAt is not
				// recorded (D20) and stays unknown until the next use.
				t.Status = protocol.TaskStatus_Active
				started := t.CreatedAt
				t.StartedAt = &started
				t.CredentialPubKey = credentialKeyFromWAL(ev.TaskID, ev.CredentialPubKey)
				t.ExpiresAt = expiryFromWAL(ev.ExpiresAtNs)
				t.Name = ev.Name
				t.IsUser = ev.IsUser
			}
			s.order = append(s.order, ev.TaskID)
		case "task_assigned":
			if t, ok := s.tasks[ev.TaskID]; ok {
				t.Status = protocol.TaskStatus_Running
				// A pre-identity WAL record holds a connection id here, which
				// cannot parse as an identity and is not meant to: by replay
				// time such a task is terminal, so a blank assigned_to on it is
				// cosmetic. See the spec's rollout section.
				if rid, err := protocol.RunnerIDFromHex(ev.RunnerID); err == nil {
					t.AssignedTo = rid
				}
				t.AssignedHost = hostFromWAL(ev)
				t.WorktreeDir = ev.WorktreeDir
				t.SkillsInjected = ev.SkillsInjected
				if ev.Layout != nil {
					l := *ev.Layout
					t.Layout = &l
				} else {
					t.Layout = nil // applied by this assignment, or none
				}
				if ev.Mode != nil {
					m := *ev.Mode
					t.Mode = &m
				}
				ts := time.Unix(0, ev.Ts)
				t.StartedAt = &ts
				t.DeadlineAt = ev.DeadlineNs
				t.QueueDeadlineAt = 0
			}
		case "task_finished":
			if t, ok := s.tasks[ev.TaskID]; ok {
				t.Status = protocol.TaskStatus_Succeeded
				if ev.ExitCode != nil {
					t.ExitCode = ev.ExitCode
					if *ev.ExitCode != 0 {
						t.Status = protocol.TaskStatus_Failed
					}
				}
				t.ErrorMsg = ev.DiffInfo
				ts := time.Unix(0, ev.Ts)
				t.EndedAt = &ts
				t.EndReason = protocol.EndReason(ev.EndReason)
				t.DeadlineAt, t.QueueDeadlineAt = 0, 0
			}
		case "task_held":
			// A held task is alive on a runner that has no server to report
			// to. Status and both hold fields come off the record; the
			// deadline is what a later expiry pass compares against.
			if t, ok := s.tasks[ev.TaskID]; ok {
				t.Status = protocol.TaskStatus_Held
				t.HoldID = ev.HoldID
				t.HoldDeadline = ev.HoldDeadlineNs
			}
		case "task_readopted":
			// The hold closed. Running is right for both kinds here: an
			// interactive task's Detached is set by the re-adoption path
			// through SetDetached, and replaying that would need a record
			// this design does not write.
			if t, ok := s.tasks[ev.TaskID]; ok {
				t.Status = protocol.TaskStatus_Running
				t.HoldID = ""
				t.HoldDeadline = 0
			}
		case "task_cancelled":
			if t, ok := s.tasks[ev.TaskID]; ok {
				t.Status = protocol.TaskStatus_Cancelled
				ts := time.Unix(0, ev.Ts)
				t.EndedAt = &ts
				t.EndReason = protocol.EndReason(ev.EndReason)
				t.CancelledBy = protocol.TaskID{}
				if raw, err := hex.DecodeString(ev.CancelledBy); err == nil && len(raw) == 16 {
					copy(t.CancelledBy.Id[:], raw)
				}
				t.DeadlineAt, t.QueueDeadlineAt = 0, 0
			}
		case "task_failed":
			// MarkFailed events: move task to Failed and store reason in DiffInfo.
			if t, ok := s.tasks[ev.TaskID]; ok {
				t.Status = protocol.TaskStatus_Failed
				ts := time.Unix(0, ev.Ts)
				t.EndedAt = &ts
				t.ErrorMsg = []byte(ev.Reason)
				t.EndReason = protocol.EndReason(ev.EndReason)
				t.DeadlineAt, t.QueueDeadlineAt = 0, 0
			}
		case "task_exec_place":
			if t, ok := s.tasks[ev.TaskID]; ok {
				t.ExecRunPlace = reportedExecRunPlace(protocol.ExecRunPlace(ev.ExecRunPlace))
			}
		case "task_usage":
			if t, ok := s.tasks[ev.TaskID]; ok {
				t.Usage, t.UsageAt = ev.Usage, ev.Ts
			}
		case "task_work_mode":
			if t, ok := s.tasks[ev.TaskID]; ok && ev.Mode != nil {
				m := *ev.Mode
				t.Mode = &m
			}
		case "task_record_changed":
			if t, ok := s.tasks[ev.TaskID]; ok {
				t.Record = ev.Record
			}
		case "task_mode_changed":
			if t, ok := s.tasks[ev.TaskID]; ok {
				t.RunMode = protocol.RunMode(ev.RunMode)
				t.Cond = conditionsFromWAL(ev)
				t.DeadlineAt = ev.DeadlineNs
				t.ModeSwitchedAt = ev.SwitchedAtNs
			}
		case "task_resumed":
			// Resume on replay: reset the existing TaskEntry to Queued under
			// the same id, picking up the new prompt + extra args + selector
			// + bound runner + resumer kind from the event. If the entry
			// doesn't exist (corrupt WAL ordering), drop the event silently —
			// the task_created that should precede this would have already
			// failed to apply too. CreatorTaskID is NOT reset — resume never
			// touches the parent link (only a task_parent_changed event,
			// replayed in log order, moves it). Kind and
			// AgentProfile ARE reset unconditionally — mode and profile are
			// per-open, latest-recorded attributes (spec §4c/§4b), not
			// creation-immutable; TaskKind_Oneshot == 0 so legacy WAL entries
			// that pre-date these fields replay as "stayed Oneshot / no
			// profile change", which matches their actual behavior.
			if t, ok := s.tasks[ev.TaskID]; ok {
				t.Status = protocol.TaskStatus_Queued
				t.AssignedTo = protocol.RunnerID{}
				t.AssignedHost = RunnerHost{}
				t.WorktreeDir = ""
				t.ExecRunPlace = protocol.ExecRunPlace_Unknown
				t.StartedAt = nil
				t.EndedAt = nil
				t.ExitCode = nil
				t.ErrorMsg = nil
				t.Prompt = ev.Prompt
				t.ExtraArgs = ev.ExtraArgs
				t.Selector = ev.Selector
				t.BoundRunnerID = ev.BoundRunnerID
				t.ResumedBy = storedCaller(ev.ResumedByKind, ev.ResumedBySurface)
				t.Kind = protocol.TaskKind(ev.Kind)
				t.AgentProfile = ev.AgentProfile
				t.ResumeConversation = ev.ResumeConversation
				t.runSpecFromWAL(ev)
				// Each resume opens the next run; a record from before A1
				// carries none, so it is counted (A-D20).
				if ev.Run != 0 {
					t.Run = ev.Run
				} else {
					t.Run++
				}
			}
		case "task_rekeyed":
			// A credential's re-key (D18). A narrowing that came with it is
			// the task_caps_changed record before this one.
			if t, ok := s.tasks[ev.TaskID]; ok {
				t.rekey(credentialKeyFromWAL(ev.TaskID, ev.CredentialPubKey), expiryFromWAL(ev.ExpiresAtNs))
			}
		case "user_expiry_changed":
			if t, ok := s.tasks[ev.TaskID]; ok {
				t.ExpiresAt = expiryFromWAL(ev.ExpiresAtNs)
			}
		case "task_renamed":
			// session rename (delegated-regrant R10): the event carries the
			// whole new name; an absent key is the empty name, a clear.
			if t, ok := s.tasks[ev.TaskID]; ok {
				t.Name = ev.Name
			}
		case "task_caps_changed":
			if t, ok := s.tasks[ev.TaskID]; ok {
				t.Capabilities = protocol.Capability(ev.Capabilities)
				t.Scope = scopeFromWAL(ev)
				t.DelegateCaps, t.DelegateScope = delegationFromWAL(ev)
				t.SpawnDepth, t.MaxDescendants = limitsFromWAL(ev)
				t.authorityFromWAL(ev)
			}
		case "task_parent_changed":
			// An absent creator_task_id key on THIS event type means "set to
			// zero" (a detach) — the event type carries the intent, unlike
			// task_created where absence means the link was never set.
			if t, ok := s.tasks[ev.TaskID]; ok {
				var p protocol.TaskID
				if ev.CreatorTaskID != "" {
					if raw, err := hex.DecodeString(ev.CreatorTaskID); err == nil && len(raw) == len(p.Id) {
						copy(p.Id[:], raw)
					}
				}
				t.CreatorTaskID = p
				// The mover is a snapshot like the link: a record from before
				// it was kept replays as never moved by anyone known.
				t.ParentChangedBy, t.ParentChangedAt = protocol.TaskID{}, time.Time{}
				if ev.ParentChangedAt != 0 {
					t.ParentChangedAt = time.Unix(0, ev.ParentChangedAt)
					if raw, err := hex.DecodeString(ev.ParentChangedBy); err == nil && len(raw) == len(t.ParentChangedBy.Id) {
						copy(t.ParentChangedBy.Id[:], raw)
					}
				}
			}
		case "task_owner_changed":
			// An absent owner on this event is the operator, as an absent
			// parent on task_parent_changed is the root.
			if t, ok := s.tasks[ev.TaskID]; ok {
				t.Owner = ownerFromWAL(ev.TaskID, ev.Owner)
			}
		case "task_restored":
			// Nothing to apply: the entry is rebuilt by the events this
			// record protects from the prune above it.
		case "task_pruned":
			if at, restored := lastRestore[ev.TaskID]; restored && at > i {
				continue // a restore after this prune puts it back
			}
			if _, ok := s.tasks[ev.TaskID]; ok {
				delete(s.tasks, ev.TaskID)
				// Rebuild order to drop this id.
				kept := s.order[:0]
				for _, oid := range s.order {
					if oid != ev.TaskID {
						kept = append(kept, oid)
					}
				}
				s.order = kept
			}
		}
	}
	// Any task still Running after full replay had no Finished event.
	// Server restart loses the runner connection; Running tasks are forced to
	// Failed with a recorded reason, symmetric with MarkFailed's
	// "runner_disconnected" — both mark a resumable interruption, not a task
	// that errored on its own.
	//
	// Held is deliberately NOT swept. It is the one status that says "this
	// task's child is alive on a runner that agreed to keep it", which is
	// exactly the claim this sweep exists to deny for every other status. A
	// held task leaves Held when its runner comes back with it (MarkReadopted),
	// when the runner comes back WITHOUT it, or when its deadline passes —
	// never by being swept here, or the whole hold would be undone by the
	// replay that was supposed to restore it.
	for id, t := range s.tasks {
		// A foreground session left Queued (a crash between its create or
		// resume and its Assign) has nothing to place it: Tick places only
		// background work. Failed like a Running survivor.
		if t.Status == protocol.TaskStatus_Queued && t.RunMode == protocol.RunMode_Foreground &&
			protocol.IsSessionKind(t.Kind) {
			t.Status = protocol.TaskStatus_Running
		}
		if t.Status == protocol.TaskStatus_Running {
			t.Status = protocol.TaskStatus_Failed
			now := time.Now()
			t.EndedAt = &now
			t.ErrorMsg = []byte("server_restart")
			t.EndReason = protocol.EndReason_Failed
			t.DeadlineAt, t.QueueDeadlineAt = 0, 0
			s.replaySwept = append(s.replaySwept, id)
		}
	}
}

// PruneByIDs removes the tasks listed in ids. Only terminal-status tasks are
// removed; a task that is not terminal is left alone and counted in
// skippedActive. Forgetting a live task's record would leave its agent
// running on a runner with nothing the server could cancel, list or bound it
// by, so there is no override: cancel it first. Ids not present in the store
// are counted in skippedMissing. A task log a pre-A3 server wrote under
// <data-dir>/logs/ is left on disk (A-D30).
func (s *TaskStore) PruneByIDs(allowed map[string]bool, ids []string) (removed, skippedActive, skippedMissing int) {
	s.mu.Lock()
	pruned := make([]string, 0, len(ids))
	toRemove := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		// Out of the caller's scope counts as missing, deliberately the same
		// bucket as a nonexistent id: the count must not distinguish "not
		// yours" from "not there".
		if allowed != nil && !allowed[id] {
			skippedMissing++
			continue
		}
		t, ok := s.tasks[id]
		if !ok {
			skippedMissing++
			continue
		}
		terminal := false
		switch t.Status {
		case protocol.TaskStatus_Succeeded, protocol.TaskStatus_Failed, protocol.TaskStatus_Cancelled:
			terminal = true
		}
		// A user's row stays while a task names it as owner: those tasks would
		// belong to nobody who exists (users spec §4.4).
		// Only the operator (allowed == nil) forgets one.
		if !terminal || (t.IsUser && (allowed != nil || s.ownsOtherLocked(id))) {
			skippedActive++
			continue
		}
		toRemove[id] = struct{}{}
		pruned = append(pruned, id)
		delete(s.tasks, id)
	}
	if len(toRemove) > 0 {
		keepOrder := s.order[:0]
		for _, id := range s.order {
			if _, drop := toRemove[id]; drop {
				continue
			}
			keepOrder = append(keepOrder, id)
		}
		s.order = keepOrder
	}
	if s.wal != nil && len(pruned) > 0 {
		now := time.Now().UnixNano()
		for _, id := range pruned {
			if err := s.wal.Write(WALEvent{Type: "task_pruned", TaskID: id, Ts: now}); err != nil {
				slog.Error("WAL write failed", "op", "task_pruned", "task_id", id, "err", err)
			}
		}
	}
	onPrune := s.OnPrune
	s.mu.Unlock()

	if onPrune != nil {
		for _, id := range pruned {
			onPrune(id)
		}
	}
	return len(pruned), skippedActive, skippedMissing
}

// PruneTerminal removes terminal-status tasks whose EndedAt is before cutoff.
// A "task_pruned" WAL event is emitted so a subsequent replay applies the same removal.
// Returns the number of tasks removed. A task log a pre-A3 server wrote under
// <data-dir>/logs/ is left on disk (A-D30).
func (s *TaskStore) PruneTerminal(allowed map[string]bool, cutoff time.Time) int {
	s.mu.Lock()
	var pruned []string
	keepOrder := s.order[:0]
	for _, id := range s.order {
		t := s.tasks[id]
		if t == nil {
			continue
		}
		if allowed != nil && !allowed[id] {
			// The age sweep is the dangerous form: unfiltered it forgets every
			// terminal task on the server, which the agent skill could only ask
			// callers not to do.
			keepOrder = append(keepOrder, id)
			continue
		}
		terminal := false
		switch t.Status {
		case protocol.TaskStatus_Succeeded, protocol.TaskStatus_Failed, protocol.TaskStatus_Cancelled:
			terminal = true
		}
		// Never a user's row: only `user rm` forgets one.
		if terminal && !t.IsUser && t.EndedAt != nil && t.EndedAt.Before(cutoff) {
			pruned = append(pruned, id)
			delete(s.tasks, id)
			continue
		}
		keepOrder = append(keepOrder, id)
	}
	s.order = keepOrder
	if s.wal != nil {
		now := time.Now().UnixNano()
		for _, id := range pruned {
			if err := s.wal.Write(WALEvent{Type: "task_pruned", TaskID: id, Ts: now}); err != nil {
				slog.Error("WAL write failed", "op", "task_pruned", "task_id", id, "err", err)
			}
		}
	}
	onPrune := s.OnPrune
	s.mu.Unlock()

	if onPrune != nil {
		for _, id := range pruned {
			onPrune(id)
		}
	}
	return len(pruned)
}

// QueuedTasks returns value snapshots of every Queued task, whatever its repo,
// in creation order — the order Scheduler.Tick places them in.
func (s *TaskStore) QueuedTasks() []TaskEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []TaskEntry
	for _, id := range s.order {
		if e := s.tasks[id]; e.Status == protocol.TaskStatus_Queued {
			out = append(out, *e)
		}
	}
	return out
}

// List returns value snapshots of the N most-recent entries in insertion order.
// If limit <= 0, all entries are returned. The returned slice is independent
// of the internal map.
func (s *TaskStore) List(limit int) []TaskEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	total := len(s.order)
	start := 0
	if limit > 0 && limit < total {
		start = total - limit
	}
	slice := s.order[start:]
	result := make([]TaskEntry, len(slice))
	for i, id := range slice {
		result[i] = *s.tasks[id]
	}
	return result
}

// applyRunSpec writes a create's or a resume's run mode and conditions, and
// clears every per-run fact of an earlier run (A-D7: nothing is reused).
func (e *TaskEntry) applyRunSpec(run RunSpec, now int64) {
	e.RunMode = run.Mode
	e.Cond = run.Cond
	e.Record = run.Record
	e.NoPTY = run.NoPTY
	e.Layout = run.Layout
	e.DeadlineAt, e.QueueDeadlineAt, e.ModeSwitchedAt = 0, 0, 0
	e.EndReason, e.CancelledBy = protocol.EndReason_None, protocol.TaskID{}
	if run.Mode == protocol.RunMode_Background && run.Cond.QueueTimeout > 0 {
		e.QueueDeadlineAt = now + int64(run.Cond.QueueTimeout)
	}
}

func (e *TaskEntry) runSpecToWAL(ev *WALEvent) {
	ev.RunMode = uint8(e.RunMode)
	ev.Record = e.Record
	ev.NoPTY = e.NoPTY
	ev.Mode = e.Mode
	ev.Layout = e.Layout
	e.Cond.toWAL(ev)
	ev.QueueDeadlineNs = e.QueueDeadlineAt
}

// runSpecFromWAL is applyRunSpec on replay: the record carries the resolved
// queue deadline rather than recomputing it from the replay clock.
// Legacy A3 WAL entries wrote kind=interactive + oneshot=true; upgrade those
// to TaskKind_Oneshot.
func (e *TaskEntry) runSpecFromWAL(ev WALEvent) {
	e.RunMode = protocol.RunMode(ev.RunMode)
	e.Record = ev.Record
	if ev.Oneshot {
		e.Kind = protocol.TaskKind_Oneshot
	}
	e.NoPTY = ev.NoPTY
	if ev.Mode != nil {
		m := *ev.Mode
		e.Mode = &m
	}
	e.Layout = ev.Layout
	e.Cond = conditionsFromWAL(ev)
	e.QueueDeadlineAt = ev.QueueDeadlineNs
	e.DeadlineAt, e.ModeSwitchedAt = 0, 0
	e.EndReason, e.CancelledBy = protocol.EndReason_None, protocol.TaskID{}
}

// SetRecord switches whether the task's current run is recorded (A-D22),
// persisted as task_record_changed so a re-adoption after a deliberate
// restart keeps recording.
func (s *TaskStore) SetRecord(id string, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.tasks[id]
	if !ok {
		return ErrSwitchNotFound
	}
	e.Record = on
	if s.wal != nil {
		ev := WALEvent{Type: "task_record_changed", TaskID: id, Record: on, Ts: time.Now().UnixNano()}
		if err := s.wal.Write(ev); err != nil {
			slog.Error("WAL write failed", "op", "task_record_changed", "task_id", id, "err", err)
		}
	}
	return nil
}

// SwitchRunMode switches a running session task between foreground and
// background (A-D19). A switch to background resolves the deadline from now;
// to foreground clears it. Refused for a Queued task (Tick never places a
// foreground one, so it would never start), a terminal one, and a oneshot.
//
// p is the SessionMode route's admission of id (Call.TargetPermit), which
// checked cancel and the task in its scope; anything else is answered
// ErrSwitchNotFound.
func (s *TaskStore) SwitchRunMode(p gate.TaskPermit, id string, mode protocol.RunMode, cond RunConditions, now int64) (TaskEntry, error) {
	if !p.Covers(id, uint64(protocol.TaskControlKind_SessionMode)) {
		return TaskEntry{}, ErrSwitchNotFound
	}
	e, err := s.switchRunModeLocked(id, mode, cond, now)
	if err == nil {
		s.deadlineSet(e.DeadlineAt != 0)
	}
	return e, err
}

func (s *TaskStore) switchRunModeLocked(id string, mode protocol.RunMode, cond RunConditions, now int64) (TaskEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.tasks[id]
	if !ok {
		return TaskEntry{}, ErrSwitchNotFound
	}
	if !protocol.IsSessionKind(e.Kind) {
		return *e, ErrSwitchNotSession
	}
	switch e.Status {
	case protocol.TaskStatus_Queued:
		return *e, ErrSwitchQueued
	case protocol.TaskStatus_Running, protocol.TaskStatus_Detached, protocol.TaskStatus_Held:
	default:
		return *e, ErrSwitchNotActive
	}
	e.RunMode = mode
	e.ModeSwitchedAt = now
	if mode == protocol.RunMode_Background {
		e.Cond = cond
		e.DeadlineAt = 0
		if cond.Deadline > 0 {
			e.DeadlineAt = now + int64(cond.Deadline)
		}
	} else {
		e.Cond = RunConditions{Rows: e.Cond.Rows, Cols: e.Cond.Cols}
		e.DeadlineAt = 0
	}
	if s.wal != nil {
		ev := WALEvent{Type: "task_mode_changed", TaskID: id, RunMode: uint8(e.RunMode), DeadlineNs: e.DeadlineAt, SwitchedAtNs: now, Ts: now}
		e.Cond.toWAL(&ev)
		if err := s.wal.Write(ev); err != nil {
			slog.Error("WAL write failed", "op", "task_mode_changed", "task_id", id, "err", err)
		}
	}
	return *e, nil
}

// BackgroundDeadlines reports every background deadline at or before now —
// the run deadline of a Running, Detached or Held task, the queue deadline of
// a Queued one, the expiry of an active credential — and the earliest still
// ahead (0 = none). Terminal tasks have none: every path that ends a run
// clears both deadlines, and an ended credential is not active.
func (s *TaskStore) BackgroundDeadlines(now int64) (due []DeadlineHit, next int64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	consider := func(id string, at int64, reason protocol.EndReason, switchedAt int64) {
		if at == 0 {
			return
		}
		if at <= now {
			due = append(due, DeadlineHit{ID: id, Reason: reason, SwitchedAt: switchedAt})
			return
		}
		if next == 0 || at < next {
			next = at
		}
	}
	for _, id := range s.order {
		e, ok := s.tasks[id]
		if !ok {
			continue
		}
		if e.Kind == protocol.TaskKind_Credential {
			if e.Status == protocol.TaskStatus_Active && !(e.IsUser && e.ExpiresAt.IsZero()) { // zero: a user without an expiry
				// At least 1, so a zero expiry (which CredentialLive already
				// reads as expired) is due at once rather than "none".
				consider(id, max(expiryToWAL(e.ExpiresAt), 1), protocol.EndReason_Expired, 0)
			}
			continue
		}
		if e.RunMode != protocol.RunMode_Background {
			continue
		}
		switch e.Status {
		case protocol.TaskStatus_Queued:
			consider(id, e.QueueDeadlineAt, protocol.EndReason_QueueTimeout, e.ModeSwitchedAt)
		case protocol.TaskStatus_Running, protocol.TaskStatus_Detached, protocol.TaskStatus_Held:
			consider(id, e.DeadlineAt, protocol.EndReason_Deadline, e.ModeSwitchedAt)
		}
	}
	return due, next
}

// deadlineSet calls OnDeadlineSet when a write set a deadline. Called without
// s.mu held.
func (s *TaskStore) deadlineSet(set bool) {
	if !set {
		return
	}
	s.mu.RLock()
	f := s.OnDeadlineSet
	s.mu.RUnlock()
	if f != nil {
		f()
	}
}

// recordedMode is the task's worktree mode: Mode, or for a task recorded
// before per-root modes, what its last run's directory says — the repo itself
// (a --no-worktree runner reports the repo as its worktree) or a worktree;
// injection is what it declared then. nil when neither is known (roots-file
// spec §5.4: the root's current mode then decides).
func (e TaskEntry) recordedMode() *WorkMode {
	if e.Mode != nil {
		m := *e.Mode
		return &m
	}
	switch {
	case e.WorktreeDir == "":
		return nil
	case e.WorktreeDir == e.RepoPath:
		return &WorkMode{NoWorktree: true, Inject: e.SkillsInjected}
	default:
		return &WorkMode{NoWorktree: false, Inject: e.SkillsInjected}
	}
}
