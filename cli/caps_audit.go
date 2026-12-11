package cli

import (
	"bytes"
	"encoding/hex"
	"sort"
	"strings"

	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// ScopeBreadth is how far a resolved scope reaches, for colouring a holder in
// the capability audit.
type ScopeBreadth int

const (
	BreadthGlobal ScopeBreadth = iota
	BreadthSubtree
	BreadthNarrow
)

// AuditHolder is one holder of one bit: a task, or (Schedule != "") a
// schedule's stored grant, which a firing writes onto the task it is bound to
// or gives the task its first firing creates.
type AuditHolder struct {
	// TaskID is the task's id; for a schedule holder, the bound task's, ""
	// while the schedule's first firing has not created it.
	TaskID, Label, Parent string
	// Schedule is the schedule's id (32 hex) on a schedule holder, "" on a
	// task. Writes says what its firings do with the grant, for the reader
	// who sees a bit nobody else holds.
	Schedule, Writes string
	// OverwrittenBy is, on a task bound to a schedule whose stored caps
	// differ from the task's, that schedule's id: the next firing writes the
	// schedule's caps over the task's, so what the task holds now is not what
	// it will hold. "" when the task is bound to none, the caps agree, or the
	// schedule is not among those the caller can read.
	OverwrittenBy string
	// Revoke is the command line (no program name, so the TUI and WebUI
	// command inputs take it as is) that takes this row's bit away from this
	// holder. On a task bound to a schedule it names --also-schedule when the
	// two carry the same caps, and --task-only when they differ (the
	// schedule then has its own holder line, when it holds the bit at all).
	Revoke    string
	Live      bool
	ScopeKind verb.CapScopeKind
	Scope     string // the bit's resolved scope; "" for ScopeNone
	Breadth   ScopeBreadth
	Override  bool // Scope came from a --scope-for override
	// Condition is the grant condition on this bit (--grant-condition's
	// spelling), "" when unconditioned. Part of the scope cell, so a
	// conditioned holder never reads as an unconditioned one (C7).
	Condition string
	TaskScope string
	Authority string // AuthorityLabel: who last wrote the holder's authority
	// Delegates: the holder's delegation bound names this bit too, so it may
	// hand the bit to tasks it creates — "who can spread X".
	Delegates bool
}

// AuditRow is one capability and every task holding it literally.
type AuditRow struct {
	Cap       protocol.Capability
	Tier      verb.CapTier
	ImpliedBy []protocol.Capability
	Holders   []AuditHolder
}

// CapsAudit builds the per-capability holder rows every audit surface renders:
// the CLI's `caps audit`, the TUI `i` modal and the WebUI 権限 tab. Rows follow
// verb.AuditOrder. Ended tasks are left out unless includeEnded, and bits nobody
// holds unless includeEmpty.
//
// schedules are the details (`schedule show`) of the schedules the caller can
// read. Each one that is bound or has its creation pending is a holder of
// every bit its stored grant carries, after the tasks and whether or not its
// task is live: between firings the bound task has normally ended, and the
// next firing writes the grant over it regardless. An unbound schedule fires
// nothing and holds nothing.
func CapsAudit(tasks []protocol.TaskInfo, schedules []protocol.ScheduleDetail, includeEnded, includeEmpty bool) []AuditRow {
	byID := map[string]*protocol.ScheduleDetail{}
	var firing []*protocol.ScheduleDetail
	for i := range schedules {
		d := &schedules[i]
		byID[hex.EncodeToString(d.Row.Id.Id[:])] = d
		if d.Row.TaskState != protocol.ScheduleTaskState_Unbound {
			firing = append(firing, d)
		}
	}
	sort.SliceStable(firing, func(i, j int) bool {
		return bytes.Compare(firing[i].Row.Id.Id[:], firing[j].Row.Id.Id[:]) < 0
	})
	var rows []AuditRow
	for _, c := range verb.AuditOrder() {
		row := AuditRow{Cap: c, Tier: verb.CapTierOf(c), ImpliedBy: verb.CapImpliedBy(c)}
		for _, t := range tasks {
			if t.Capabilities&c != c {
				continue
			}
			live := !protocol.FinishedStatus(t.Status)
			if !live && !includeEnded {
				continue
			}
			row.Holders = append(row.Holders, auditHolder(t, c, live, byID))
		}
		sort.SliceStable(row.Holders, func(i, j int) bool {
			a, b := row.Holders[i], row.Holders[j]
			if a.ScopeKind != b.ScopeKind {
				return a.ScopeKind < b.ScopeKind
			}
			if a.Breadth != b.Breadth {
				return a.Breadth < b.Breadth
			}
			return a.TaskID < b.TaskID
		})
		for _, d := range firing {
			if d.Caps&c == c {
				row.Holders = append(row.Holders, scheduleHolder(*d, c))
			}
		}
		if len(row.Holders) == 0 && !includeEmpty {
			continue
		}
		rows = append(rows, row)
	}
	return rows
}

func auditHolder(t protocol.TaskInfo, c protocol.Capability, live bool, schedules map[string]*protocol.ScheduleDetail) AuditHolder {
	h := AuditHolder{
		TaskID:    hex.EncodeToString(t.Id.Id[:]),
		Label:     AuditLabel(t),
		Parent:    "operator",
		Live:      live,
		ScopeKind: verb.CapScopeKindOf(c),
		TaskScope: ScopeLabel(t.Scope),
		Authority: AuthorityLabel(t),
		Delegates: t.DelegateCaps&c != 0,
	}
	h.Revoke = "caps set " + h.TaskID + " --caps " + CapsLabel(t.Capabilities&^c)
	if sid := TaskScheduleHex(&t); sid != "" {
		d, known := schedules[sid]
		if known && d.Caps != t.Capabilities {
			h.OverwrittenBy = sid
			h.Revoke += " --task-only"
		} else {
			h.Revoke += " --also-schedule"
		}
	}
	if t.CreatorTaskId.Id != ([16]byte{}) {
		h.Parent = hex.EncodeToString(t.CreatorTaskId.Id[:])[:8]
	}
	if h.ScopeKind == verb.ScopeNone {
		return h
	}
	h.Scope = ResolvedScopeByCap(t.Capabilities, t.Scope, t.Overrides)[c.String()]
	h.Condition = ConditionsByCap(t.Capabilities, t.Overrides, t.GrantConditions)[c.String()]
	h.Breadth = ScopeBreadthOf(h.Scope)
	for _, o := range t.Overrides {
		if o.Caps&c != 0 {
			h.Override = true
		}
	}
	return h
}

// scheduleHolder is a schedule's stored grant as a holder of c. Its scope,
// condition and delegation are the stored grant's; its granter is whoever
// last computed that grant (an edit recomputes it with the editor as granter,
// so the creator until the first edit).
func scheduleHolder(d protocol.ScheduleDetail, c protocol.Capability) AuditHolder {
	sid := hex.EncodeToString(d.Row.Id.Id[:])
	h := AuditHolder{
		Schedule:  sid,
		Parent:    "operator",
		Live:      true,
		ScopeKind: verb.CapScopeKindOf(c),
		TaskScope: ScopeLabel(d.Scope),
		Delegates: d.DelegateCaps&c != 0,
		Revoke:    "schedule edit " + sid + " --caps " + CapsLabel(d.Caps&^c),
	}
	if d.Creator.Id != ([16]byte{}) {
		h.Parent = hex.EncodeToString(d.Creator.Id[:])[:8]
	}
	if d.EditedAt != 0 {
		h.Authority = "schedule_edit@" + scheduleActor(d.EditedBy)
	} else {
		h.Authority = "schedule_new@" + h.Parent
	}
	if d.Row.TaskState == protocol.ScheduleTaskState_Bound {
		h.TaskID = hex.EncodeToString(d.Row.TaskId.Id[:])
		h.Label = "schedule " + sid[:8] + " → task " + h.TaskID[:8]
		h.Writes = "every firing writes this onto task " + h.TaskID[:8]
	} else {
		h.Label = "schedule " + sid[:8] + " → task not created yet"
		h.Writes = "its first firing creates a task with this"
	}
	if h.ScopeKind == verb.ScopeNone {
		return h
	}
	h.Scope = ResolvedScopeByCap(d.Caps, d.Scope, d.Overrides)[c.String()]
	h.Condition = ConditionsByCap(d.Caps, d.Overrides, d.GrantConditions)[c.String()]
	h.Breadth = ScopeBreadthOf(h.Scope)
	for _, o := range d.Overrides {
		if o.Caps&c != 0 {
			h.Override = true
		}
	}
	return h
}

// scheduleActor names who last edited a schedule as AuthorityLabel names an
// actor: the editing task's first 8 hex, or "operator" for an edit no task
// made.
func scheduleActor(id protocol.TaskID) string {
	if id.Id == ([16]byte{}) {
		return "operator"
	}
	return hex.EncodeToString(id.Id[:])[:8]
}

// OverwriteMarker is the note a task holder carries when the schedule it is
// bound to will write different caps over it at its next firing; "" when no
// such schedule is known.
func OverwriteMarker(h AuditHolder) string {
	if h.OverwrittenBy == "" {
		return ""
	}
	return "overwritten at every firing by schedule " + h.OverwrittenBy[:8]
}

// ScopeBreadthOf classifies a scope label by its ACTION half: a
// "<visibility>/<action>" label is coloured by what the task may act on.
func ScopeBreadthOf(scope string) ScopeBreadth {
	if i := strings.LastIndex(scope, "/"); i >= 0 {
		scope = scope[i+1:]
	}
	switch {
	case strings.HasPrefix(scope, "global"):
		return BreadthGlobal
	case strings.HasPrefix(scope, "subtree"), strings.HasPrefix(scope, "descendants"):
		return BreadthSubtree
	default:
		return BreadthNarrow
	}
}

// AuditLabel names a holder so the operator can tell which task it is: id8,
// agent, repo basename, status and the head of the prompt, with empty parts
// dropped. Most live tasks are interactive sessions with no prompt, so the repo
// and status are what identify them; a redacted parent row has neither agent,
// repo nor prompt.
func AuditLabel(t protocol.TaskInfo) string {
	parts := []string{hex.EncodeToString(t.Id.Id[:])[:8]}
	if a := string(t.AgentProfile); a != "" {
		parts = append(parts, a)
	}
	if r := repoBasename(string(t.RepoPath)); r != "" {
		parts = append(parts, r)
	}
	parts = append(parts, t.Status.String())
	if p := strings.Join(strings.Fields(string(t.Prompt)), " "); p != "" {
		if r := []rune(p); len(r) > 16 {
			p = string(r[:16])
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, " ")
}

// repoBasename is the last element of a repo path in either separator, since
// runners report Windows paths too.
func repoBasename(p string) string {
	p = strings.TrimRight(p, `/\`)
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		p = p[i+1:]
	}
	return p
}
