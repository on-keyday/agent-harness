package server

import (
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// taskAudience is what one subscriber may see of one task's status event: the
// same answer handleList gives for that task's row.
type taskAudience uint8

const (
	audienceNone      taskAudience = iota // the caller's ls does not show the task
	audienceFull                          // the task is in the caller's visibility set
	audienceParentHop                     // the caller's creator, shown redacted
)

// taskEventAudience mirrors handleList's filter (listVisibleToCaller), so a
// tasks.status subscriber is never told about a task its own `ls` would deny,
// and sees its parent exactly as `ls` shows it — redacted.
func (h *TaskHandler) taskEventAudience(subCID objproto.ConnectionID, taskHex string) taskAudience {
	all, allowed, parentHex := gate.Resolve(gateFacts{h}, h.identityOf(subCID)).ListVisible()
	switch {
	case all || allowed[taskHex]:
		return audienceFull
	case parentHex != "" && parentHex == taskHex:
		return audienceParentHop
	}
	return audienceNone
}

// parentStatusEvent is the event a parent hop is sent, as parentRow is the
// row its `ls` gets: built from the zero event by named fields, so a field
// TaskStatusEvent gains later is absent here until it is named (D18, F14).
// Status, kind and the live counters stay, and so do lifecycle and the
// program's state/kind (liveness); the progress line, the title and the
// program's msg are content and are left out.
func parentStatusEvent(full protocol.TaskStatusEvent) protocol.TaskStatusEvent {
	ev := protocol.TaskStatusEvent{
		Kind:                full.Kind,
		TaskId:              full.TaskId,
		Ts:                  full.Ts,
		TaskStatus:          full.TaskStatus,
		TaskKind:            full.TaskKind,
		ExitCode:            full.ExitCode,
		LastOutputAt:        full.LastOutputAt,
		OutputIdleMs:        full.OutputIdleMs,
		Viewers:             full.Viewers,
		Cowriters:           full.Cowriters,
		Lifecycle:           full.Lifecycle,
		LifecycleAt:         full.LifecycleAt,
		LifecycleAgeMs:      full.LifecycleAgeMs,
		ProgramState:        full.ProgramState,
		ProgramKind:         full.ProgramKind,
		RunMode:             full.RunMode,
		EndReason:           full.EndReason,
		DeadlineNs:          full.DeadlineNs,
		DeadlineRemainingMs: full.DeadlineRemainingMs,
		Run:                 full.Run,
	}
	ev.SetLiveTerminal(full.LiveTerminal())
	ev.SetRecording(full.Recording())
	ev.SetReservedOneshot(full.ReservedOneshot())
	ev.SetNoPty(full.NoPty())
	ev.SetIssuePresent(full.IssuePresent())
	if id := full.IssueId(); id != nil {
		ev.SetIssueId(*id)
	}
	ev.SetReserved(full.Reserved())
	ev.SetSchedulePresent(full.SchedulePresent())
	if id := full.ScheduleId(); id != nil {
		ev.SetScheduleId(*id)
	}
	return ev
}
