package authority

import (
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The functions here decide a bit from ONE value: a request field, or a value
// the server has just looked up (a forward's direction, a record's retention,
// a schedule's state). The lookup and the order of the check stay in the
// server; which bit the value means is decided here, once.

// ResumeCap is the capability set that satisfies an interactive open. Creating
// a task (zero resumeID) is spawn alone. Resuming is the resume rank, which
// spawn does NOT imply: resume ⊇ resume_exact, checked as any-of like
// AttachModeCap, so a holder of resume may also resume exactly.
func ResumeCap(resumeID protocol.TaskID, exact bool) protocol.Capability {
	switch {
	case resumeID.Id == ([16]byte{}):
		return protocol.Capability_Spawn
	case exact:
		return protocol.Capability_Resume | protocol.Capability_ResumeExact
	default:
		return protocol.Capability_Resume
	}
}

// ForwardCap is the bit a port forward of direction d needs: -L local, -R
// remote, --ip link. An unknown direction is local. host is where the runner's
// end is (forward-place spec F2): the runner's host, or where the task's agent
// runs. A link's is the host's under forward_link whatever host says; one that
// says host is refused by the handler. It is the bit to create and to kill
// alike -- one function so the two gates cannot disagree.
func ForwardCap(d protocol.PortForwardDirection, host bool) protocol.Capability {
	switch {
	case d == protocol.PortForwardDirection_Link:
		return protocol.Capability_ForwardLink
	case d == protocol.PortForwardDirection_Remote && host:
		return protocol.Capability_ForwardRemoteHost
	case d == protocol.PortForwardDirection_Remote:
		return protocol.Capability_ForwardRemote
	case host:
		return protocol.Capability_ForwardLocalHost
	}
	return protocol.Capability_ForwardLocal
}

// ForwardPortCaps is every bit ForwardCap answers for a forward that has a host
// and a port: the bits a to: / ports: condition bounds.
const ForwardPortCaps = protocol.Capability_ForwardLocal | protocol.Capability_ForwardRemote |
	protocol.Capability_ForwardLocalHost | protocol.Capability_ForwardRemoteHost

// FileTransferCap is the bit a file transfer of direction d needs: reading for
// a pull, writing for everything else (push, delete, mkdir, and any direction
// not known here -- the stronger answer).
func FileTransferCap(d protocol.FileTransferDirection) protocol.Capability {
	switch d {
	case protocol.FileTransferDirection_Pull, protocol.FileTransferDirection_DirPull:
		return protocol.Capability_FileRead
	}
	return protocol.Capability_FileWrite
}

// RecordSwitchCap is the bit switching a session's recording needs: turning it
// on keeps something (record_persist), turning it off deletes sooner
// (record_delete).
func RecordSwitchCap(on bool) protocol.Capability {
	if on {
		return protocol.Capability_RecordPersist
	}
	return protocol.Capability_RecordDelete
}

// RestoreCap is the bit a restore_tasks request needs: none to list what could
// be restored (the ids of forgotten tasks live only in the WAL, so gating the
// listing would leave the verb usable only by someone who wrote the id down),
// prune to put tasks back.
func RestoreCap(listOnly uint8) protocol.Capability {
	if listOnly != 0 {
		return 0
	}
	return protocol.Capability_Prune
}

// RecordKeepCap is the bit changing a record's retention needs, given what it
// is now: a later expiry keeps (record_persist), an earlier one deletes sooner
// (record_delete). Leaving forever is always earlier. A ttl of 0 that is not
// forever expires at the run's end.
func RecordKeepCap(forever bool, ttl time.Duration, curForever bool, curTTL time.Duration) protocol.Capability {
	if !forever && (curForever || ttl < curTTL) {
		return protocol.Capability_RecordDelete
	}
	return protocol.Capability_RecordPersist
}

// ResizeCap is the bit an observer's resize of a session needs, inside that
// bit's own scope. It is not part of an attach's need: a resize from a viewer
// that lacks it is ignored, never refused.
const ResizeCap = protocol.Capability_ExecResize

// RecordOnCap is the bit asking for a session to be recorded needs, wherever
// it is asked: an open with --record, a schedule that records, `record on`.
// Keeping takes the server's disk and pushes older records out under the cap.
const RecordOnCap = protocol.Capability_RecordPersist

// WorktreeModeCap is the bit an opener needs to choose a task's worktree mode
// or skill injection instead of its root's (roots-file spec D11): an open or
// a schedule naming a layout.
const WorktreeModeCap = protocol.Capability_WorktreeMode

// RunnerViewCap is the bit that shows the runners: every answer that lists or
// describes one (runner-view spec D1, D2). No scope: held, every runner is
// shown, or the ones its runner_set condition names; not held, none, whatever
// the caller's visibility of tasks.
const RunnerViewCap = protocol.Capability_RunnerView

// ExecPlaceCap is the bit an exec needs for where it runs (exec-place spec
// P1): exec_host on the runner's host, exec_run where the task's agent runs.
// It opens an exec (ClauseExecPlace), kills one (ClauseExecRunKill, by the
// place the exec was opened with) and is the first bit a row of `exec ls` is
// read through.
func ExecPlaceCap(host bool) protocol.Capability {
	if host {
		return protocol.Capability_ExecHost
	}
	return protocol.Capability_ExecRun
}

// ExecPlaceCaps is both of them: what some exec's place can need.
const ExecPlaceCaps = protocol.Capability_ExecRun | protocol.Capability_ExecHost

// ExecListTapCap is the second bit whose scope a row of `exec ls` is read
// through, beside ExecPlaceCap of the exec's place: a row carries the argv
// and the origin of an exec, so seeing the task is not enough. It is what
// taps one.
const ExecListTapCap = protocol.Capability_ExecTap

// ForwardListTapCap is the second bit whose scope a row of `forward ls` is read
// through, beside ForwardCap of the forward's direction (the bit `forward kill`
// needs): a row names the target host and port and who opened the forward.
const ForwardListTapCap = protocol.Capability_ForwardTap

// NotificationsCap is the bit that joins the notifications topic: the text a
// task sent to the operator, which board_observe also reads on the board
// (`chat.operator`). A visibility rank does not.
const NotificationsCap = protocol.Capability_BoardObserve

// UnbindCap is the bit that unbinding a task from its schedule needs (S-D15):
// a foreground resume or a mode switch of a bound task.
const UnbindCap = protocol.Capability_ScheduleEdit

// SchedulePower is S-D17a for schedule new and edit: besides the schedule bit,
// the power a firing will exercise. Spawn when the schedule is to create its
// task -- a new schedule or a pending_create one -- unless this call binds a
// task, which means nothing will be created. Resume when a task is bound, or
// this call binds one. resume_exact is NOT enough: binding a task, or editing a
// schedule bound to one, chooses the prompt a firing passes.
func SchedulePower(pendingOrNew, bound, binds bool) []Clause {
	var out []Clause
	if pendingOrNew && !binds {
		out = append(out, Clause{ID: ClauseScheduleSpawn, AnyOf: protocol.Capability_Spawn, Report: protocol.Capability_Spawn})
	}
	if bound || binds {
		out = append(out, Clause{ID: ClauseScheduleResume, AnyOf: protocol.Capability_Resume, Report: protocol.Capability_Resume})
	}
	return out
}

// ScheduleRunPower is S-D17a for `schedule run`: the firer picks timing only,
// and the prompt was set by someone who held full resume at bind or edit, so a
// bound schedule takes resume OR resume_exact. A pending_create one needs
// spawn; an unbound one needs nothing (its run records skipped_no_task).
func ScheduleRunPower(state protocol.ScheduleTaskState) []Clause {
	switch state {
	case protocol.ScheduleTaskState_PendingCreate:
		return []Clause{{ID: ClauseScheduleSpawn, AnyOf: protocol.Capability_Spawn, Report: protocol.Capability_Spawn}}
	case protocol.ScheduleTaskState_Bound:
		c := ResumeCap(protocol.TaskID{Id: [16]byte{1}}, true)
		return []Clause{{ID: ClauseScheduleRunResume, AnyOf: c, Report: c}}
	}
	return nil
}
