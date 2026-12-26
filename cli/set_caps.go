package cli

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// SetCapsOpts describes one live re-grant. Caps and Scope are pointers because
// omitting either means "keep what the task has": Capability(0) is a real
// value ("none") and TaskScope{} is a real scope ("subtree"), so neither field
// has a spare value to mean unset. The wire carries the same distinction as
// caps_present / scope_present bits.
type SetCapsOpts struct {
	TaskID string // hex
	Caps   *protocol.Capability
	Scope  *protocol.TaskScope
	// Overrides travels with Scope under the same presence bit: they are one
	// half of the authority, so a request that set the scope and kept the old
	// overrides would write an authority the operator never described. Sending
	// a non-nil Scope with an empty Overrides is therefore the only way to
	// CLEAR them -- the same shape as writing an empty ids list.
	Overrides []protocol.ScopeOverride
	// GrantConditions bound which object an override's bits reach (grant
	// conditions C4); each names one of Overrides by its exact capability
	// list, and so needs Scope. The bodies travel on their own stream.
	GrantConditions []protocol.GrantCondition
	// DelegateCaps / DelegateScope rewrite the delegation bound; nil keeps
	// it. Either set with Cascade also clamps the descendants to the new
	// bound; a cascade naming neither clamps caps and scope only.
	DelegateCaps  *protocol.Capability
	DelegateScope *protocol.TaskScope
	// SpawnDepth / MaxDescendants rewrite a spawn limit on the target only;
	// nil keeps it. A cascade never changes either.
	SpawnDepth     *protocol.SpawnLimit
	MaxDescendants *protocol.SpawnLimit
	Cascade        bool
	KeepConns      bool
	// ScheduleWrite is what to do about the schedule the task is bound to
	// (--also-schedule / --task-only): a bound task is refused without one,
	// an unbound one with one. ScheduleWriteOf builds it from the two flags.
	ScheduleWrite protocol.ScheduleGrantWrite
}

// ScheduleWriteOf is the schedule_write the two caps set flags name; the
// declaration refuses both at once.
func ScheduleWriteOf(alsoSchedule, taskOnly bool) protocol.ScheduleGrantWrite {
	switch {
	case alsoSchedule:
		return protocol.ScheduleGrantWrite_AlsoSchedule
	case taskOnly:
		return protocol.ScheduleGrantWrite_TaskOnly
	}
	return protocol.ScheduleGrantWrite_Unspecified
}

// CapsPtr wraps a Capability for SetCapsOpts.Caps, whose pointer still encodes
// "the operator did not name this half of the authority" — unlike a spawn,
// where an omitted --caps means Capability_None and needs no pointer (see
// SessionOpts).
func CapsPtr(c protocol.Capability) *protocol.Capability { return &c }

// SetCapsResult is the decoded server answer.
type SetCapsResult struct {
	Status      protocol.SetCapsStatus
	Affected    []string // task-id hex: the target plus every descendant changed
	ConnsClosed uint32
	// Warning is the server's own on a re-grant it applied: the conditions a
	// task narrowed and cannot put back, "" for none and for the operator.
	// SetCapsWarning prints it.
	Warning string
}

// SetCapsWith rewrites a live task's authority over an already-connected
// client. An operator may rewrite any task; a task may re-grant only its own
// strict descendants inside its resume scope, bounded like a re-granting resume
// (delegated-regrant spec R1/R2), enforced server-side. Long-lived embedders
// (TUI/WebUI) call this form.
func SetCapsWith(ctx context.Context, c taskControlClient, opts SetCapsOpts) (SetCapsResult, error) {
	if opts.Caps == nil && opts.Scope == nil && opts.DelegateCaps == nil && opts.DelegateScope == nil &&
		opts.SpawnDepth == nil && opts.MaxDescendants == nil {
		return SetCapsResult{}, fmt.Errorf("set-caps: nothing to change (pass --caps, --scope, --delegate-caps, --delegate-scope, --spawn-depth or --max-descendants)")
	}
	tid, err := parseTaskIDHex(opts.TaskID)
	if err != nil {
		return SetCapsResult{}, fmt.Errorf("set-caps: %w", err)
	}

	if len(opts.GrantConditions) != 0 && opts.Scope == nil {
		return SetCapsResult{}, fmt.Errorf("set-caps: --grant-condition attaches to a --scope-for override, which is written with --scope")
	}
	condBody, overrides, err := grantConditionsBody(opts.Overrides, opts.GrantConditions)
	if err != nil {
		return SetCapsResult{}, fmt.Errorf("set-caps: %w", err)
	}

	body := protocol.SetCapsRequest{TaskId: tid}
	if opts.Caps != nil {
		body.Caps = *opts.Caps
		body.SetCapsPresent(true)
	}
	if opts.Scope != nil {
		body.Scope = *opts.Scope
		body.Overrides = overrides
		body.OverridesLen = uint8(len(overrides))
		body.SetScopePresent(true)
	}
	if opts.DelegateCaps != nil {
		body.DelegateCaps = *opts.DelegateCaps
		body.SetDelegateCapsPresent(true)
	}
	if opts.DelegateScope != nil {
		body.DelegateScope = *opts.DelegateScope
		body.SetDelegateScopePresent(true)
	}
	if opts.SpawnDepth != nil {
		body.SpawnDepth = *opts.SpawnDepth
		body.SetSpawnDepthPresent(true)
	}
	if opts.MaxDescendants != nil {
		body.MaxDescendants = *opts.MaxDescendants
		body.SetMaxDescendantsPresent(true)
	}
	body.SetCascade(opts.Cascade)
	body.SetKeepConns(opts.KeepConns)
	body.ScheduleWrite = opts.ScheduleWrite

	resp, err := roundTripWithBody(ctx, c, condBody, func(streamID uint64) *protocol.TaskControlRequest {
		body.GrantConditionsStreamId = streamID
		req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_SetCaps}}
		req.SetSetCaps(body)
		return req
	})
	if err != nil {
		return SetCapsResult{}, err
	}
	sc := resp.SetCaps()
	if resp.Kind != protocol.TaskControlKind_SetCaps || sc == nil {
		return SetCapsResult{}, fmt.Errorf("unexpected response: %+v", resp)
	}
	out := SetCapsResult{Status: sc.Status, ConnsClosed: sc.ConnsClosed}
	for _, id := range sc.Affected {
		out.Affected = append(out.Affected, hex.EncodeToString(id.Id[:]))
	}
	if sc.Status == protocol.SetCapsStatus_Ok {
		out.Warning = string(sc.Message)
	}
	return out, setCapsStatusError(sc.Status, string(sc.Message))
}

// SetCaps dials the server, applies the re-grant and closes. Short-lived
// callers (the harness-cli binary) use this form.
func SetCaps(ctx context.Context, serverCID objproto.ConnectionID, opts SetCapsOpts) (SetCapsResult, error) {
	c, err := Dial(ctx, serverCID, protocol.ClientSurface_Cli)
	if err != nil {
		return SetCapsResult{}, fmt.Errorf("dial server: %w", err)
	}
	defer c.Close()
	return SetCapsWith(ctx, c, opts)
}

// SetCapsWarning is what to warn about a re-grant just written, "" for
// nothing: the server's own warning (SetCapsResult.Warning) and the one ls shows
// on the target (AgentsUnboundLabel). For the second it reads the task back: the half
// opts does not write is the task's own, and a condition opts leaves out may be
// one the server took from the granter. The re-grant has been applied, so a
// read that fails is said in the text, never returned as the command's failure.
func SetCapsWarning(ctx context.Context, c interface {
	SnapshotTask(context.Context, protocol.TaskID) (protocol.TaskInfo, bool, error)
}, opts SetCapsOpts, res SetCapsResult) string {
	return joinWarnings(res.Warning, agentsUnboundAfter(ctx, c, opts))
}

// joinWarnings is the non-empty ones on one line.
func joinWarnings(ws ...string) string {
	var out []string
	for _, w := range ws {
		if w != "" {
			out = append(out, w)
		}
	}
	return strings.Join(out, "  ")
}

func agentsUnboundAfter(ctx context.Context, c interface {
	SnapshotTask(context.Context, protocol.TaskID) (protocol.TaskInfo, bool, error)
}, opts SetCapsOpts) string {
	if opts.Caps == nil && opts.Scope == nil {
		return ""
	}
	ids, err := verb.ParseTaskIDList(opts.TaskID)
	if err == nil {
		var row protocol.TaskInfo
		var listed bool
		if row, listed, err = c.SnapshotTask(ctx, ids[0]); err == nil && listed {
			return AgentsUnboundLabel(AgentsUnbound(row.Capabilities, row.Scope, row.Overrides))
		}
		if err == nil {
			err = errors.New("it is not listed to you")
		}
	}
	return fmt.Sprintf("could not read the task back to check its grant: %v", err)
}

// SetCapsMessage renders the operator-facing result line of a re-grant: the
// target and each half written, in the keys ls uses -- "1 task changed" says
// nothing on the usual single-target call. The count appears only when a
// cascade actually reached descendants, and closed connections are said out
// loud because a narrowing tears down an attach or transfer the task had open.
// Shared by the TUI and the WebUI's command line. The CLI prints the affected
// ids instead, one per line, for a script to read.
func SetCapsMessage(opts SetCapsOpts, res SetCapsResult) string {
	short := opts.TaskID
	if len(short) > 8 {
		short = short[:8]
	}
	var parts []string
	if opts.Caps != nil {
		parts = append(parts, "caps="+CapsLabel(*opts.Caps))
	}
	if opts.Scope != nil {
		parts = append(parts, "scope="+ScopeLabel(*opts.Scope))
	}
	if opts.DelegateCaps != nil {
		parts = append(parts, "delegate="+CapsLabel(*opts.DelegateCaps))
	}
	if opts.DelegateScope != nil {
		parts = append(parts, "delegate-scope="+ScopeLabel(*opts.DelegateScope))
	}
	if opts.SpawnDepth != nil {
		parts = append(parts, "spawn-depth="+authority.LimitLabel(*opts.SpawnDepth))
	}
	if opts.MaxDescendants != nil {
		parts = append(parts, "max-descendants="+authority.LimitLabel(*opts.MaxDescendants))
	}
	switch opts.ScheduleWrite {
	case protocol.ScheduleGrantWrite_AlsoSchedule:
		parts = append(parts, "(+ the schedule's grant)")
	case protocol.ScheduleGrantWrite_TaskOnly:
		parts = append(parts, "(task only: the schedule's next firing replaces it)")
	}
	line := "caps set " + short
	if len(parts) > 0 {
		line += ": " + strings.Join(parts, "  ")
	}
	if n := len(res.Affected) - 1; n > 0 {
		line += fmt.Sprintf("  (+%d descendant(s) clamped)", n)
	}
	if res.ConnsClosed > 0 {
		line += fmt.Sprintf(", %d connection(s) closed", res.ConnsClosed)
	}
	return line
}

// setCapsStatusError renders the answer. msg is the server's own refusal text
// for a task's re-grant outside its bound (R4); on ok it is a warning
// (SetCapsResult.Warning), not read here.
func setCapsStatusError(s protocol.SetCapsStatus, msg string) error {
	switch s {
	case protocol.SetCapsStatus_Ok:
		return nil
	case protocol.SetCapsStatus_NotFound:
		return fmt.Errorf("no such task within your reach (from inside a task, caps set reaches only " +
			"your own descendants within your resume scope)")
	case protocol.SetCapsStatus_NotOperator:
		return fmt.Errorf("operator only: capabilities can be re-granted from an " +
			"operator connection, not from inside a task")
	case protocol.SetCapsStatus_BadGrantConditions:
		return fmt.Errorf("the server refused the --grant-condition body: %s", msg)
	case protocol.SetCapsStatus_ScheduleBound:
		// The server's text names the schedule and both flags.
		return fmt.Errorf("%s", msg)
	case protocol.SetCapsStatus_NotScheduleBound:
		return fmt.Errorf("%s", msg)
	case protocol.SetCapsStatus_ScheduleRefused:
		return fmt.Errorf("--also-schedule: the schedule edit was refused, so nothing was written: %s", msg)
	case protocol.SetCapsStatus_InvalidScope:
		if msg != "" {
			return fmt.Errorf("the re-grant is outside what you may grant: %s", msg)
		}
		return fmt.Errorf("the scope is inconsistent: override capability lists must " +
			"not overlap, must name at least one capability, and must not name spawn " +
			"(it names no task; narrow resume / resume_exact instead). This is not about how " +
			"WIDE the grant is — an operator may grant anything, including a scope " +
			"wider than its own")
	default:
		return fmt.Errorf("set-caps failed: %v", s)
	}
}
