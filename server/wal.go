package server

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/datadir"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// WALEvent is one append record. Only the fields relevant to the event type are populated.
//
// Selector serialization: protocol.RunnerSelector is a generated wire-format struct
// with an internal tagged-union field that does not marshal to useful JSON directly.
// We encode the selector as opaque base64-of-wire-bytes using RunnerSelector.MustAppend /
// RunnerSelector.DecodeExact. This is mechanical (no custom logic per variant) and
// round-trips perfectly. The JSON key is "selector_b64". Legacy WAL entries that
// pre-date this field decode as a zero RunnerSelector (Kind == RunnerSelectorKind_Any),
// which is the correct "any runner" default.
// WALScopeOverride is one Scope.Overrides entry in JSON. Caps is the numeric
// mask so a capability RENAME never invalidates a record — the same reason
// Kind and OriginKind are numbers rather than names.
type WALScopeOverride struct {
	Caps        uint64        `json:"caps"`
	Base        uint8         `json:"base,omitempty"`
	ExcludeSelf bool          `json:"exclude_self,omitempty"`
	IDs         []string      `json:"ids,omitempty"`
	Cond        *WALCondition `json:"cond,omitempty"`
}

// WALCondition is an override's grant condition in JSON (grant conditions
// C6): native fields, not encoded wire bytes, so a later .bgn change cannot
// reinterpret a stored record. Kind is the numeric ConditionKind; Actions are
// action-id hex. Absent = unconditioned. A record this build cannot read
// replays as reaching nothing (C7), never as unconditioned — see
// conditionFromWAL.
//
// A host_port_set (kind 4) is written as Pairs. Spans and Hosts are read
// only: they are how port_range (kind 2: Spans) and host_set (kind 3: Hosts,
// with Spans as its port bound, none = every port) were written before
// host_port_set replaced both, and conditionFromWAL replays such a record as
// the host_port_set admitting the same objects.
type WALCondition struct {
	Kind    uint8          `json:"kind,omitempty"`
	Actions []string       `json:"actions,omitempty"`
	Pairs   []WALHostPorts `json:"pairs,omitempty"`
	Spans   [][2]uint16    `json:"spans,omitempty"`
	Hosts   []string       `json:"hosts,omitempty"`
	// Runners is a runner_op_set (kind 5).
	Runners []WALRunnerOps `json:"runners,omitempty"`
	// RunnerSet is a runner_set (kind 6): runner keys as 64 hex.
	RunnerSet []string `json:"runner_set,omitempty"`
	// Agents and AgentArgs are an agent_set (kind 7): profile names, and the
	// arg sequences allowed.
	Agents    []string   `json:"agents,omitempty"`
	AgentArgs [][]string `json:"agent_args,omitempty"`
	// Stores is a store_set (kind 8): transcript store kinds.
	Stores []string `json:"stores,omitempty"`
}

// WALRunnerOps is one runner_op_set pair: a runner's key as 64 hex, or "*",
// and the maintenance operations it may be asked for ("*" = every one).
type WALRunnerOps struct {
	Runner string   `json:"runner"`
	Ops    []string `json:"ops"`
}

// WALHostPorts is one host_port_set pair: a canonical host entry or "*", and
// its inclusive [lo, hi] port spans.
type WALHostPorts struct {
	Host  string      `json:"host"`
	Spans [][2]uint16 `json:"spans"`
}

type WALEvent struct {
	Type     string `json:"type"` // "task_created" | "task_assigned" | "task_finished" | "task_cancelled" | "task_failed"
	TaskID   string `json:"task_id,omitempty"`
	RunnerID string `json:"runner_id,omitempty"`
	// RunnerKey (hex), RunnerHostname and RunnerIsolated are the assigned
	// runner's RunnerHost, on task_assigned. A record from before them has
	// none and replays as an unknown host, for which no other runner answers.
	RunnerKey      string `json:"runner_key,omitempty"`
	RunnerHostname string `json:"runner_hostname,omitempty"`
	RunnerIsolated bool   `json:"runner_isolated,omitempty"`
	RepoPath       string `json:"repo_path,omitempty"`
	Prompt         string `json:"prompt,omitempty"`
	// Kind distinguishes oneshot vs interactive tasks. Encoded as the
	// numeric protocol.TaskKind value so the wire format is stable across
	// schema renames. 0 (oneshot) is the default for legacy WAL entries
	// that pre-date this field.
	Kind uint8 `json:"kind,omitempty"`
	// OriginKind and OriginSurface are the protocol.Caller that submitted the
	// task, as numbers; storedCaller reads them, entries from before the
	// surface was kept included. 0 is "unknown origin".
	OriginKind    uint8 `json:"origin_kind,omitempty"`
	OriginSurface uint8 `json:"origin_surface,omitempty"`
	// ResumedByKind and ResumedBySurface are the most recent resumer, written
	// on task_resumed events and read as the origin is.
	ResumedByKind    uint8 `json:"resumed_by_kind,omitempty"`
	ResumedBySurface uint8 `json:"resumed_by_surface,omitempty"`
	// CreatorTaskID is the hex-encoded task id of the agent principal that
	// created this task. Empty for operator-created tasks.
	// Written on task_created events; legacy entries default to "" (zero).
	CreatorTaskID string `json:"creator_task_id,omitempty"`
	// Capabilities is the bitmask stored at task_created time. Legacy WAL
	// entries without this field default to 0 (Capability_None).
	Capabilities uint64 `json:"capabilities,omitempty"`
	// ScopeBase / ScopeIDs are the task's TaskScope (see server/scope.go),
	// written on task_created and task_caps_changed. A legacy entry has
	// neither key, so ScopeBase reads back as 0 — which is ScopeBase_Subtree,
	// the pre-scope behaviour. That is why subtree is the zero value.
	ScopeBase uint8    `json:"scope_base,omitempty"`
	ScopeIDs  []string `json:"scope_ids,omitempty"`
	// The axes added by the per-capability change. Every one of them replays
	// correctly from its JSON zero value, which is why the two flags are
	// phrased by-presence and negatively: a legacy record carries none of these
	// keys and must mean "visibility follows the base, self included".
	ScopeVisBase        uint8              `json:"scope_vis_base,omitempty"`
	ScopeVisBasePresent bool               `json:"scope_vis_base_present,omitempty"`
	ScopeExcludeSelf    bool               `json:"scope_exclude_self,omitempty"`
	ScopeVisIDs         []string           `json:"scope_vis_ids,omitempty"`
	ScopeOverrides      []WALScopeOverride `json:"scope_overrides,omitempty"`
	// The delegation bound (TaskEntry.DelegateCaps / DelegateScope), on the
	// same two events as the scope. A legacy record carries none of these keys,
	// and every zero is the default bound.
	DelegateCaps                uint64   `json:"delegate_caps,omitempty"`
	DelegateScopeBase           uint8    `json:"delegate_scope_base,omitempty"`
	DelegateScopeVisBase        uint8    `json:"delegate_scope_vis_base,omitempty"`
	DelegateScopeVisBasePresent bool     `json:"delegate_scope_vis_base_present,omitempty"`
	DelegateScopeExcludeSelf    bool     `json:"delegate_scope_exclude_self,omitempty"`
	DelegateScopeIDs            []string `json:"delegate_scope_ids,omitempty"`
	DelegateScopeVisIDs         []string `json:"delegate_scope_vis_ids,omitempty"`
	// The spawn limits (TaskEntry.SpawnDepth / MaxDescendants), on the same
	// two events. A legacy record carries none of these keys, and every zero
	// is unbounded.
	SpawnDepth            uint32 `json:"spawn_depth,omitempty"`
	SpawnDepthLimited     bool   `json:"spawn_depth_limited,omitempty"`
	MaxDescendants        uint32 `json:"max_descendants,omitempty"`
	MaxDescendantsLimited bool   `json:"max_descendants_limited,omitempty"`
	// AgentProfile is the resolved agent profile name for this task (see
	// TaskEntry.AgentProfile). Written on task_created events; legacy
	// entries default to "" (zero). Also reused by task_resumed events.
	AgentProfile string `json:"agent_profile,omitempty"`
	// ResumeConversation is TaskEntry.ResumeConversation, written on
	// task_resumed events. Legacy entries default to false (a fresh
	// conversation), which is what a restart did before this field existed.
	ResumeConversation bool `json:"resume_conversation,omitempty"`
	// SkillsInjected records whether the runner this task was ASSIGNED to
	// declares it injects .claude/{settings.json,skills} + .agents/skills.
	// Written on task_assigned; legacy entries default to false, which reads
	// as "unknown / not declared" rather than a positive "bare agent" claim.
	SkillsInjected bool `json:"skills_injected,omitempty"`
	// Owner is the user the task belongs to (32 hex), "" = the operator, which
	// is what a record from before users reads as. On task_created and
	// task_owner_changed. IsUser marks a user's own row, on task_created.
	Owner  string `json:"owner,omitempty"`
	IsUser bool   `json:"is_user,omitempty"`
	// Mode is the task's worktree mode and injection (roots-file spec D8):
	// on task_created / task_resumed when the opener chose one (or the task
	// already had one), on task_assigned always once known. Absent in a
	// record from before, which replays with no recorded mode.
	Mode *WorkMode `json:"mode,omitempty"`
	// Layout is an opener's choice not yet applied (task_created /
	// task_resumed), so a queued task keeps it across a restart.
	Layout      *LayoutChoice `json:"layout,omitempty"`
	WorktreeDir string        `json:"worktree_dir,omitempty"`
	ExitCode    *int32        `json:"exit_code,omitempty"`
	DiffInfo    []byte        `json:"diff_info,omitempty"`
	// BoundRunnerID, when non-empty, pins the task to a specific runner.
	BoundRunnerID string `json:"bound_runner_id,omitempty"`
	// Reason holds a human-readable failure description (used by task_failed events).
	Reason string `json:"reason,omitempty"`
	// ExtraArgs are per-task CLI arguments forwarded verbatim to the runner.
	// Persisted on task_created so a server restart replaying the WAL re-creates
	// the queued task with the same per-task arg list.
	ExtraArgs []string `json:"extra_args,omitempty"`
	// HoldID names the shutdown whose hold covers this task. Written on
	// task_held and echoed on task_readopted, so a runner's reconnect report
	// can be matched against the shutdown that authorised it rather than
	// against a task list alone. Hex of a protocol.HoldID; legacy entries have
	// neither key.
	HoldID string `json:"hold_id,omitempty"`
	// HoldDeadlineNs is when the runner's promise to keep this task's child
	// alive expires, absolute, from the SHUTTING-DOWN server's clock. The
	// runner enforces its own copy as a duration on its own monotonic clock,
	// so the two are never compared: this one exists so a restart that took
	// too long fails the task instead of offering it.
	HoldDeadlineNs int64 `json:"hold_deadline_ns,omitempty"`
	// AuthoritySource / AuthorityActor / AuthorityAt are who last wrote the
	// task's authority and when (TaskEntry's fields of the same names). Written
	// on task_created and task_caps_changed (a parent move grants nothing and
	// writes ParentChangedBy / At instead), each a
	// snapshot that replay assigns; a legacy record has none of the keys and
	// replays as unknown.
	AuthoritySource uint8  `json:"authority_source,omitempty"`
	AuthorityActor  string `json:"authority_actor,omitempty"`
	AuthorityAt     int64  `json:"authority_at,omitempty"`
	// ParentChangedBy / ParentChangedAt are who moved the task's parent link
	// and when (TaskEntry's fields of the same names), written on
	// task_parent_changed only, as a snapshot: an absent ParentChangedBy is
	// the operator, and an absent ParentChangedAt a record from before the
	// field, replayed as never moved.
	ParentChangedBy string `json:"parent_changed_by,omitempty"`
	ParentChangedAt int64  `json:"parent_changed_at,omitempty"`
	// Pillar A run mode (docs/superpowers/specs/2026-11-13-pillar-a-run-modes-design.md).
	// task_created / task_resumed: RunMode, the conditions (TurnEnd, *Ms,
	// Rows, Cols) and QueueDeadlineNs. task_assigned: DeadlineNs.
	// task_mode_changed: RunMode, the conditions, DeadlineNs, SwitchedAtNs.
	// task_cancelled / task_finished / task_failed: EndReason, and
	// task_cancelled CancelledBy (hex task id; empty = operator). Every zero
	// value is a foreground task with no end reason, as before the fields.
	// task_exec_place: ExecRunPlace, a protocol.ExecRunPlace as its number
	// (a number, not a wire-encoded format: a .bgn change cannot make an old
	// record unreadable). 0 = unknown.
	ExecRunPlace uint8 `json:"exec_run_place,omitempty"`
	// task_usage: every row of what the task used so far; the last one counts.
	Usage           []UsageRow `json:"usage,omitempty"`
	RunMode         uint8      `json:"run_mode,omitempty"`
	TurnEnd         uint8      `json:"turn_end,omitempty"`
	DeadlineMs      int64      `json:"deadline_ms,omitempty"`
	QuietMs         int64      `json:"quiet_ms,omitempty"`
	BlockedMs       int64      `json:"blocked_ms,omitempty"`
	QueueTimeoutMs  int64      `json:"queue_timeout_ms,omitempty"`
	Rows            uint16     `json:"rows,omitempty"`
	Cols            uint16     `json:"cols,omitempty"`
	QueueDeadlineNs int64      `json:"queue_deadline_ns,omitempty"`
	DeadlineNs      int64      `json:"deadline_ns,omitempty"`
	SwitchedAtNs    int64      `json:"switched_at_ns,omitempty"`
	EndReason       uint8      `json:"end_reason,omitempty"`
	CancelledBy     string     `json:"cancelled_by,omitempty"`
	// task_created / task_resumed: the run this open starts (pillar A, A-D20).
	// Zero in a record from before A1: replay counts the opens instead.
	Run uint32 `json:"run,omitempty"`
	// task_created / task_resumed / task_record_changed: the run's session is
	// recorded (A-D22). Zero = not recorded, as before A1.
	Record bool `json:"record,omitempty"`
	// task_created / task_resumed: the run is a --oneshot session (A3,
	// A-D29). Zero = an ordinary session.
	Oneshot bool `json:"oneshot,omitempty"`
	// task_created / task_resumed: the run's child has no PTY (A-D33). Zero =
	// a PTY, which every run before A-D33 had (a pre-A3 oneshot-kind task ran
	// without one, and its kind says so).
	NoPTY bool `json:"no_pty,omitempty"`
	// task_created of a credential task, and task_rekeyed: the Ed25519 public
	// key (hex) and the expiry (unix nanos; absent = a user without one). A
	// user_expiry_changed has the expiry alone; any other record neither. Name is the task's display name, on task_created only.
	CredentialPubKey string `json:"credential_pubkey,omitempty"`
	ExpiresAtNs      int64  `json:"expires_at_ns,omitempty"`
	Name             string `json:"name,omitempty"`
	Ts               int64  `json:"ts"` // unix nano

	// Selector is the runner-selection constraint. It is not stored directly as
	// a JSON struct — see the selectorB64 field for the serialized form.
	// Populated by WALEvent.UnmarshalJSON and consumed by WALEvent.MarshalJSON.
	Selector protocol.RunnerSelector `json:"-"`

	// SelectorMigrated reports that Selector was reconstructed by
	// decodePersistedSelector's legacy path rather than read straight off the wire
	// bytes. Derived from the record, never stored in one, so that a whole file
	// can say this once instead of every record saying it on every boot — which
	// is also why it is the single field TestWALEventJSONRoundTripCopiesEveryField
	// exempts.
	SelectorMigrated bool `json:"-"`
}

// walEventJSON is the over-the-wire representation of WALEvent used by
// MarshalJSON / UnmarshalJSON to add the base64 selector field alongside
// the other plain JSON fields.
type walEventJSON struct {
	Type             string   `json:"type"`
	TaskID           string   `json:"task_id,omitempty"`
	RunnerID         string   `json:"runner_id,omitempty"`
	RunnerKey        string   `json:"runner_key,omitempty"`
	RunnerHostname   string   `json:"runner_hostname,omitempty"`
	RunnerIsolated   bool     `json:"runner_isolated,omitempty"`
	RepoPath         string   `json:"repo_path,omitempty"`
	Prompt           string   `json:"prompt,omitempty"`
	Kind             uint8    `json:"kind,omitempty"`
	OriginKind       uint8    `json:"origin_kind,omitempty"`
	OriginSurface    uint8    `json:"origin_surface,omitempty"`
	ResumedByKind    uint8    `json:"resumed_by_kind,omitempty"`
	ResumedBySurface uint8    `json:"resumed_by_surface,omitempty"`
	CreatorTaskID    string   `json:"creator_task_id,omitempty"`
	Capabilities     uint64   `json:"capabilities,omitempty"`
	ScopeBase        uint8    `json:"scope_base,omitempty"`
	ScopeIDs         []string `json:"scope_ids,omitempty"`
	// Mirrors of the axes on WALEvent. This shadow struct is the reason
	// TestWALEventJSONRoundTripCopiesEveryField exists: a field added to
	// WALEvent and forgotten here is dropped on persistence, silently.
	ScopeVisBase                uint8              `json:"scope_vis_base,omitempty"`
	ScopeVisBasePresent         bool               `json:"scope_vis_base_present,omitempty"`
	ScopeExcludeSelf            bool               `json:"scope_exclude_self,omitempty"`
	ScopeVisIDs                 []string           `json:"scope_vis_ids,omitempty"`
	ScopeOverrides              []WALScopeOverride `json:"scope_overrides,omitempty"`
	DelegateCaps                uint64             `json:"delegate_caps,omitempty"`
	DelegateScopeBase           uint8              `json:"delegate_scope_base,omitempty"`
	DelegateScopeVisBase        uint8              `json:"delegate_scope_vis_base,omitempty"`
	DelegateScopeVisBasePresent bool               `json:"delegate_scope_vis_base_present,omitempty"`
	DelegateScopeExcludeSelf    bool               `json:"delegate_scope_exclude_self,omitempty"`
	DelegateScopeIDs            []string           `json:"delegate_scope_ids,omitempty"`
	DelegateScopeVisIDs         []string           `json:"delegate_scope_vis_ids,omitempty"`
	SpawnDepth                  uint32             `json:"spawn_depth,omitempty"`
	SpawnDepthLimited           bool               `json:"spawn_depth_limited,omitempty"`
	MaxDescendants              uint32             `json:"max_descendants,omitempty"`
	MaxDescendantsLimited       bool               `json:"max_descendants_limited,omitempty"`
	AgentProfile                string             `json:"agent_profile,omitempty"`
	ResumeConversation          bool               `json:"resume_conversation,omitempty"`
	SkillsInjected              bool               `json:"skills_injected,omitempty"`
	Mode                        *WorkMode          `json:"mode,omitempty"`
	Layout                      *LayoutChoice      `json:"layout,omitempty"`
	WorktreeDir                 string             `json:"worktree_dir,omitempty"`
	ExitCode                    *int32             `json:"exit_code,omitempty"`
	DiffInfo                    []byte             `json:"diff_info,omitempty"`
	BoundRunnerID               string             `json:"bound_runner_id,omitempty"`
	Reason                      string             `json:"reason,omitempty"`
	ExtraArgs                   []string           `json:"extra_args,omitempty"`
	HoldID                      string             `json:"hold_id,omitempty"`
	HoldDeadlineNs              int64              `json:"hold_deadline_ns,omitempty"`
	AuthoritySource             uint8              `json:"authority_source,omitempty"`
	AuthorityActor              string             `json:"authority_actor,omitempty"`
	AuthorityAt                 int64              `json:"authority_at,omitempty"`
	ParentChangedBy             string             `json:"parent_changed_by,omitempty"`
	ParentChangedAt             int64              `json:"parent_changed_at,omitempty"`
	ExecRunPlace                uint8              `json:"exec_run_place,omitempty"`
	Usage                       []UsageRow         `json:"usage,omitempty"`
	RunMode                     uint8              `json:"run_mode,omitempty"`
	TurnEnd                     uint8              `json:"turn_end,omitempty"`
	DeadlineMs                  int64              `json:"deadline_ms,omitempty"`
	QuietMs                     int64              `json:"quiet_ms,omitempty"`
	BlockedMs                   int64              `json:"blocked_ms,omitempty"`
	QueueTimeoutMs              int64              `json:"queue_timeout_ms,omitempty"`
	Rows                        uint16             `json:"rows,omitempty"`
	Cols                        uint16             `json:"cols,omitempty"`
	QueueDeadlineNs             int64              `json:"queue_deadline_ns,omitempty"`
	DeadlineNs                  int64              `json:"deadline_ns,omitempty"`
	SwitchedAtNs                int64              `json:"switched_at_ns,omitempty"`
	EndReason                   uint8              `json:"end_reason,omitempty"`
	CancelledBy                 string             `json:"cancelled_by,omitempty"`
	Run                         uint32             `json:"run,omitempty"`
	Record                      bool               `json:"record,omitempty"`
	Oneshot                     bool               `json:"oneshot,omitempty"`
	NoPTY                       bool               `json:"no_pty,omitempty"`
	CredentialPubKey            string             `json:"credential_pubkey,omitempty"`
	ExpiresAtNs                 int64              `json:"expires_at_ns,omitempty"`
	Name                        string             `json:"name,omitempty"`
	Ts                          int64              `json:"ts"`
	// SelectorB64 holds the base64-encoded wire bytes of the RunnerSelector.
	// Empty / absent means Kind == RunnerSelectorKind_Any (zero value).
	SelectorB64 string `json:"selector_b64,omitempty"`
	Owner       string `json:"owner,omitempty"`
	IsUser      bool   `json:"is_user,omitempty"`
}

// MarshalJSON encodes the Selector as base64 wire bytes and delegates the rest
// of the fields to the plain walEventJSON struct.
func (e WALEvent) MarshalJSON() ([]byte, error) {
	j := walEventJSON{
		Owner:            e.Owner,
		IsUser:           e.IsUser,
		Type:             e.Type,
		TaskID:           e.TaskID,
		RunnerID:         e.RunnerID,
		RunnerKey:        e.RunnerKey,
		RunnerHostname:   e.RunnerHostname,
		RunnerIsolated:   e.RunnerIsolated,
		RepoPath:         e.RepoPath,
		Prompt:           e.Prompt,
		Kind:             e.Kind,
		OriginKind:       e.OriginKind,
		ResumedByKind:    e.ResumedByKind,
		OriginSurface:    e.OriginSurface,
		ResumedBySurface: e.ResumedBySurface,
		CreatorTaskID:    e.CreatorTaskID,
		Capabilities:     e.Capabilities,
		ScopeBase:        e.ScopeBase,
		ScopeIDs:         e.ScopeIDs,

		ScopeVisBase:        e.ScopeVisBase,
		ScopeVisBasePresent: e.ScopeVisBasePresent,
		ScopeExcludeSelf:    e.ScopeExcludeSelf,
		ScopeVisIDs:         e.ScopeVisIDs,
		ScopeOverrides:      e.ScopeOverrides,

		DelegateCaps:                e.DelegateCaps,
		DelegateScopeBase:           e.DelegateScopeBase,
		DelegateScopeVisBase:        e.DelegateScopeVisBase,
		DelegateScopeVisBasePresent: e.DelegateScopeVisBasePresent,
		DelegateScopeExcludeSelf:    e.DelegateScopeExcludeSelf,
		DelegateScopeIDs:            e.DelegateScopeIDs,
		DelegateScopeVisIDs:         e.DelegateScopeVisIDs,
		SpawnDepth:                  e.SpawnDepth,
		SpawnDepthLimited:           e.SpawnDepthLimited,
		MaxDescendants:              e.MaxDescendants,
		MaxDescendantsLimited:       e.MaxDescendantsLimited,
		AgentProfile:                e.AgentProfile,
		ResumeConversation:          e.ResumeConversation,
		SkillsInjected:              e.SkillsInjected,
		Mode:                        e.Mode,
		Layout:                      e.Layout,
		WorktreeDir:                 e.WorktreeDir,
		ExitCode:                    e.ExitCode,
		DiffInfo:                    e.DiffInfo,
		BoundRunnerID:               e.BoundRunnerID,
		Reason:                      e.Reason,
		ExtraArgs:                   e.ExtraArgs,
		HoldID:                      e.HoldID,
		HoldDeadlineNs:              e.HoldDeadlineNs,
		AuthoritySource:             e.AuthoritySource,
		AuthorityActor:              e.AuthorityActor,
		AuthorityAt:                 e.AuthorityAt,
		ParentChangedBy:             e.ParentChangedBy,
		ParentChangedAt:             e.ParentChangedAt,
		ExecRunPlace:                e.ExecRunPlace,
		Usage:                       e.Usage,
		RunMode:                     e.RunMode,
		TurnEnd:                     e.TurnEnd,
		DeadlineMs:                  e.DeadlineMs,
		QuietMs:                     e.QuietMs,
		BlockedMs:                   e.BlockedMs,
		QueueTimeoutMs:              e.QueueTimeoutMs,
		Rows:                        e.Rows,
		Cols:                        e.Cols,
		QueueDeadlineNs:             e.QueueDeadlineNs,
		DeadlineNs:                  e.DeadlineNs,
		SwitchedAtNs:                e.SwitchedAtNs,
		EndReason:                   e.EndReason,
		CancelledBy:                 e.CancelledBy,
		Run:                         e.Run,
		Record:                      e.Record,
		Oneshot:                     e.Oneshot,
		NoPTY:                       e.NoPTY,
		CredentialPubKey:            e.CredentialPubKey,
		ExpiresAtNs:                 e.ExpiresAtNs,
		Name:                        e.Name,
		Ts:                          e.Ts,
	}
	// Only encode the selector if it carries a non-Any kind (i.e. it has payload).
	if e.Selector.Kind != protocol.RunnerSelectorKind_Any {
		wire := e.Selector.MustAppend(nil)
		j.SelectorB64 = base64.StdEncoding.EncodeToString(wire)
	}
	return json.Marshal(j)
}

// UnmarshalJSON decodes the base64 selector wire bytes back into Selector and
// copies the remaining fields from walEventJSON.
func (e *WALEvent) UnmarshalJSON(b []byte) error {
	var j walEventJSON
	if err := json.Unmarshal(b, &j); err != nil {
		return err
	}
	e.Type = j.Type
	e.Owner = j.Owner
	e.IsUser = j.IsUser
	e.TaskID = j.TaskID
	e.RunnerID = j.RunnerID
	e.RunnerKey, e.RunnerHostname, e.RunnerIsolated = j.RunnerKey, j.RunnerHostname, j.RunnerIsolated
	e.RepoPath = j.RepoPath
	e.Prompt = j.Prompt
	e.Kind = j.Kind
	e.OriginKind = j.OriginKind
	e.ResumedByKind = j.ResumedByKind
	e.OriginSurface, e.ResumedBySurface = j.OriginSurface, j.ResumedBySurface
	e.CreatorTaskID = j.CreatorTaskID
	e.Capabilities = j.Capabilities
	e.ScopeBase = j.ScopeBase
	e.ScopeIDs = j.ScopeIDs
	e.ScopeVisBase = j.ScopeVisBase
	e.ScopeVisBasePresent = j.ScopeVisBasePresent
	e.ScopeExcludeSelf = j.ScopeExcludeSelf
	e.ScopeVisIDs = j.ScopeVisIDs
	e.ScopeOverrides = j.ScopeOverrides
	e.DelegateCaps = j.DelegateCaps
	e.DelegateScopeBase = j.DelegateScopeBase
	e.DelegateScopeVisBase = j.DelegateScopeVisBase
	e.DelegateScopeVisBasePresent = j.DelegateScopeVisBasePresent
	e.DelegateScopeExcludeSelf = j.DelegateScopeExcludeSelf
	e.DelegateScopeIDs = j.DelegateScopeIDs
	e.DelegateScopeVisIDs = j.DelegateScopeVisIDs
	e.SpawnDepth = j.SpawnDepth
	e.SpawnDepthLimited = j.SpawnDepthLimited
	e.MaxDescendants = j.MaxDescendants
	e.MaxDescendantsLimited = j.MaxDescendantsLimited
	e.AgentProfile = j.AgentProfile
	e.ResumeConversation = j.ResumeConversation
	e.SkillsInjected = j.SkillsInjected
	e.Mode = j.Mode
	e.Layout = j.Layout
	e.WorktreeDir = j.WorktreeDir
	e.ExitCode = j.ExitCode
	e.DiffInfo = j.DiffInfo
	e.BoundRunnerID = j.BoundRunnerID
	e.Reason = j.Reason
	e.ExtraArgs = j.ExtraArgs
	e.HoldID = j.HoldID
	e.HoldDeadlineNs = j.HoldDeadlineNs
	e.AuthoritySource = j.AuthoritySource
	e.AuthorityActor = j.AuthorityActor
	e.AuthorityAt = j.AuthorityAt
	e.ParentChangedBy = j.ParentChangedBy
	e.ParentChangedAt = j.ParentChangedAt
	e.ExecRunPlace = j.ExecRunPlace
	e.Usage = j.Usage
	e.RunMode = j.RunMode
	e.TurnEnd = j.TurnEnd
	e.DeadlineMs = j.DeadlineMs
	e.QuietMs = j.QuietMs
	e.BlockedMs = j.BlockedMs
	e.QueueTimeoutMs = j.QueueTimeoutMs
	e.Rows = j.Rows
	e.Cols = j.Cols
	e.QueueDeadlineNs = j.QueueDeadlineNs
	e.DeadlineNs = j.DeadlineNs
	e.SwitchedAtNs = j.SwitchedAtNs
	e.EndReason = j.EndReason
	e.CancelledBy = j.CancelledBy
	e.Run = j.Run
	e.Record = j.Record
	e.Oneshot = j.Oneshot
	e.NoPTY = j.NoPTY
	e.CredentialPubKey = j.CredentialPubKey
	e.ExpiresAtNs = j.ExpiresAtNs
	e.Name = j.Name
	e.Ts = j.Ts

	if j.SelectorB64 != "" {
		wire, err := base64.StdEncoding.DecodeString(j.SelectorB64)
		if err != nil {
			return err
		}
		sel, migrated, derr := decodePersistedSelector(wire)
		if derr != nil {
			return derr
		}
		e.Selector, e.SelectorMigrated = sel, migrated
	}
	// If SelectorB64 is absent, e.Selector remains zero (Kind == Any). That is
	// the correct default for pre-3.1 WAL entries.
	return nil
}

// WAL is a write-ahead log that appends events as JSONL to a file.
//
// A failed write costs that event and no later one: the file is closed, and the
// next Write opens it again and repairs the line the failure left unfinished.
// Nothing waits or retries in between, because callers write with the task
// store locked.
type WAL struct {
	mu       sync.Mutex
	file     datadir.File
	openFile func() (io.WriteCloser, error) // a test puts a failing file here
	f        io.WriteCloser                 // nil after a failure, until the next Write
	closed   bool
}

// errWALTail is a WAL that opens but whose unfinished last line is still there.
var errWALTail = errors.New("WAL: cannot repair the unfinished last line")

// OpenWAL opens (creating if necessary) the WAL file at path in append mode. A
// last line that cannot be repaired now is logged and left to the next Write:
// a full disk must not keep the server from starting.
func OpenWAL(path string) (*WAL, error) {
	file := datadir.At(path)
	wal := &WAL{file: file, openFile: func() (io.WriteCloser, error) {
		return file.OpenFile(os.O_APPEND | os.O_CREATE | os.O_WRONLY)
	}}
	if err := wal.openLocked(); errors.Is(err, errWALTail) {
		slog.Error("WAL: opened, but nothing is recorded until its last line can be repaired", "path", path, "err", err)
	} else if err != nil {
		return nil, err
	}
	return wal, nil
}

// openLocked sets wal.f to a file that ends in a complete line, or leaves it nil.
func (wal *WAL) openLocked() error {
	f, err := wal.openFile()
	if err != nil {
		return err
	}
	cut, err := wal.file.MendJSONLines()
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("%w: %w", errWALTail, err)
	}
	if cut > 0 {
		slog.Warn("WAL: cut an unfinished last line", "path", wal.file.String(), "bytes", cut)
	}
	wal.f = f
	return nil
}

// Write appends one event as JSON + newline, in one write to the file: a crash
// of the server loses at most the event being written. It is not synced, so a
// power cut may lose more.
func (wal *WAL) Write(ev WALEvent) error {
	if ev.Ts == 0 {
		ev.Ts = time.Now().UnixNano()
	}
	wal.mu.Lock()
	defer wal.mu.Unlock()
	b, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	if wal.closed {
		return os.ErrClosed
	}
	if wal.f == nil {
		if err := wal.openLocked(); err != nil {
			return err
		}
	}
	if _, err := wal.f.Write(append(b, '\n')); err != nil {
		_ = wal.f.Close()
		wal.f = nil
		return err
	}
	return nil
}

// Close closes the underlying file. A Write after it fails.
func (wal *WAL) Close() error {
	wal.mu.Lock()
	defer wal.mu.Unlock()
	if wal.closed {
		return os.ErrClosed
	}
	wal.closed = true
	if wal.f == nil {
		return nil
	}
	return wal.f.Close()
}

// WALDefect is one line ReadWAL could not turn into an event, with the line
// number because the reader's next move is to go look at that line: an error
// naming only "invalid character" points at a file with a hundred thousand of
// them.
type WALDefect struct {
	Line int
	Err  error
}

// WALReport is what one read of the WAL had to work around. Its zero value
// means the file was read exactly as written.
type WALReport struct {
	// Defects are the lines that were skipped. Their tasks are missing from the
	// returned events, so this is the operator-visible measure of how much
	// history a read could not account for.
	Defects []WALDefect
	// Migrated counts records whose stored selector needed decodePersistedSelector's
	// legacy path — history that IS accounted for, under a re-typed selector arm.
	Migrated int
	// TruncatedAfter is non-zero when the scanner gave up mid-file, so every
	// line after it is missing regardless of what it contained.
	TruncatedAfter int
}

// Empty reports that the read needed no allowances at all.
func (r WALReport) Empty() bool {
	return len(r.Defects) == 0 && r.Migrated == 0 && r.TruncatedAfter == 0
}

// ReadWAL returns the events from path in order. Returns nil, zero, nil if path
// doesn't exist.
//
// A defect is LOCAL. One unreadable line costs that line and nothing else,
// which is the property this function did not have and needs: the WAL is the
// only record that a task ever existed, and it is read by a replay that decodes
// embedded WIRE bytes (WALEvent.Selector), so any future schema change to an
// embedded format reaches back into records written years earlier. When the
// failure was file-wide, exactly that happened — the opaque-RunnerID change made
// every legacy `--runner`-pinned record undecodable, and each one took the
// entire history with it: the server booted with an empty store and `restore`
// answered Unreadable, with all the bytes still on disk. The same shape had
// already cost the file once before, when a long prompt overran the scanner's
// 1 MiB token cap.
//
// So err never means "discard the events". It means the read did not complete —
// the file would not open, or an I/O error cut it short — and the events
// returned beside it are the history that WAS read. Every caller replays what
// it got and logs the rest; there is no path on which readable records on disk
// end up unreplayed, which is the whole point.
func ReadWAL(path string) ([]WALEvent, WALReport, error) {
	var report WALReport
	f, err := datadir.At(path).Open()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, report, nil
		}
		return nil, report, err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	// One line per event, and a task_created carries the whole PROMPT, so the
	// old 1 MiB cap made a single long-prompt submit unreadable. 64 MiB is past
	// anything a prompt reaches and still bounded; overrunning even that now
	// truncates the tail rather than discarding the file.
	sc.Buffer(make([]byte, 1<<16), 64<<20)

	var events []WALEvent
	line := 0
	for sc.Scan() {
		line++
		b := sc.Bytes()
		if len(b) == 0 {
			continue
		}
		var ev WALEvent
		if err := json.Unmarshal(b, &ev); err != nil {
			report.Defects = append(report.Defects, WALDefect{Line: line, Err: fmt.Errorf("%s:%d: %w", path, line, err)})
			continue
		}
		if ev.SelectorMigrated {
			report.Migrated++
		}
		events = append(events, ev)
	}
	if err := sc.Err(); err != nil {
		// Not recoverable line-by-line — the scanner cannot be advanced past
		// what it refused — so the tail is gone either way. The distinction
		// that matters is WHOSE fault it is: one oversized record is damage to
		// that record, while an I/O failure is the read not completing, and
		// only the second is something the caller can retry or repair.
		report.TruncatedAfter = line
		report.Defects = append(report.Defects, WALDefect{Line: line + 1, Err: fmt.Errorf("%s: after line %d: %w", path, line, err)})
		if !errors.Is(err, bufio.ErrTooLong) {
			return events, report, fmt.Errorf("%s: after line %d: %w", path, line, err)
		}
	}
	return events, report, nil
}

// LogTo writes the report as one line per concern, or nothing when the read
// needed no allowances. One place, because all four readers of the WAL owe the
// operator the same account of what a read could not do.
func (r WALReport) LogTo(log *slog.Logger, op, path string) {
	if log == nil || r.Empty() {
		return
	}
	if n := len(r.Defects); n > 0 {
		log.Error("WAL: records skipped as unreadable — their tasks are absent",
			"op", op, "path", path, "skipped", n, "first", r.Defects[0].Err)
	}
	if r.TruncatedAfter > 0 {
		log.Error("WAL: read stopped mid-file; every later record is absent",
			"op", op, "path", path, "after_line", r.TruncatedAfter)
	}
	if r.Migrated > 0 {
		log.Warn("WAL: legacy by_runner_id selectors re-read as by_conn_id",
			"op", op, "path", path, "migrated", r.Migrated)
	}
}
