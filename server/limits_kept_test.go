package server

import (
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// A task's spawn limits across the two writers that replace a task's whole
// authority on a resume: a schedule's firing and `issue decide --task`.

// endedTaskWithLimits is a finished task holding the two limits given.
func endedTaskWithLimits(t *testing.T, s *Server, depth, max protocol.SpawnLimit) string {
	t.Helper()
	id := s.tasks.Create("/repo", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Unspecified),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil,
		authority.Grant{Caps: protocol.Capability_FileRead, Scope: authority.DefaultScope(), SpawnDepth: depth, MaxDescendants: max}, "claude")
	s.tasks.Finish(id, 0, nil)
	return id
}

// A firing writes the schedule's stored grant, but each spawn limit only
// tightens: the task keeps one set on it when it is tighter than the stored
// one, and the stored one still bounds a looser (or absent) one.
func TestFireOnlyTightensTheSpawnLimits(t *testing.T) {
	cases := []struct {
		name                   string
		storedDepth, storedMax protocol.SpawnLimit
		taskDepth, taskMax     protocol.SpawnLimit
		wantDepth, wantMax     protocol.SpawnLimit
	}{
		{"the task's tighter limit is kept", authority.LimitOf(2), authority.LimitOf(5),
			authority.LimitOf(9), authority.LimitOf(1), authority.LimitOf(2), authority.LimitOf(1)},
		{"an unbounded stored grant lifts nothing", authority.Unbounded(), authority.Unbounded(),
			authority.LimitOf(3), authority.LimitOf(4), authority.LimitOf(3), authority.LimitOf(4)},
		{"an unbounded task takes the stored limits", authority.LimitOf(2), authority.LimitOf(5),
			authority.Unbounded(), authority.Unbounded(), authority.LimitOf(2), authority.LimitOf(5)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, _ := newFireServer(t, t.TempDir())
			task := endedTaskWithLimits(t, s, c.taskDepth, c.taskMax)
			sc := fireTestSchedule(1, protocol.ScheduleTaskState_Bound, task)
			sc.Grant.SpawnDepth, sc.Grant.MaxDescendants = c.storedDepth, c.storedMax
			putSchedule(t, s, sc)
			if got := s.fireSchedule(sc.ID, sc.NextAt, false); got != protocol.ScheduleOutcome_Fired {
				t.Fatalf("outcome %v, want fired", got)
			}
			e, _ := s.tasks.Get(task)
			if e.Run != 2 {
				t.Fatalf("run %d: the firing did not resume the task", e.Run)
			}
			if !sameSpawnLimit(e.SpawnDepth, c.wantDepth) || !sameSpawnLimit(e.MaxDescendants, c.wantMax) {
				t.Errorf("after the firing: depth %s max %s, want %s %s",
					authority.LimitLabel(e.SpawnDepth), authority.LimitLabel(e.MaxDescendants),
					authority.LimitLabel(c.wantDepth), authority.LimitLabel(c.wantMax))
			}
			// The rest of the authority is still the schedule's.
			if e.Capabilities != sc.Grant.Caps {
				t.Errorf("caps %v, want the stored %v", e.Capabilities, sc.Grant.Caps)
			}
		})
	}
}

// An operator's `issue decide --task` writes a spawn limit only when the
// decide names it: named, it is written as named (unbounded included);
// unnamed, the task keeps the limit it records. Through the handler and the
// server together, since the presence is read in one and written in the other.
func TestDecideTaskWritesOnlyTheNamedLimits(t *testing.T) {
	recorded := authority.LimitOf(3)
	cases := []struct {
		name string
		max  *protocol.SpawnLimit // nil = the decide does not name it
		want protocol.SpawnLimit
	}{
		{"named", limitPtr(authority.LimitOf(7)), authority.LimitOf(7)},
		{"unnamed", nil, recorded},
		{"unbounded named", limitPtr(authority.Unbounded()), authority.Unbounded()},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newIssueServer(t, t.TempDir())
			s.iss.started.Store(true) // as Start leaves it; the handler refuses before
			task := endedTaskWithLimits(t, s, recorded, recorded)
			id := putIssue(t, s, Issue{})
			req := protocol.IssueDecideRequest{Id: issueIDOf(t, id)}
			req.SetTaskPresent(true)
			req.SetTaskId(taskIDFromHex(task))
			if c.max != nil {
				req.SetMaxDescendantsPresent(true)
				req.SetMaxDescendants(*c.max)
			}
			op := caller{Principal: gate.Resolve(gateFacts{s.taskHandler}, gate.OperatorIdentity())}
			r, deny := s.taskHandler.issueDecide(op, issueIDOf(t, id), &req, "go", protocol.GrantConditions{})
			if deny != 0 || r.Status != protocol.IssueStatus_Ok {
				t.Fatalf("decide --task: deny %v, %v %q", deny, r.Status, r.Message)
			}
			e, _ := s.tasks.Get(task)
			if e.Run != 2 {
				t.Fatalf("run %d: the decide did not resume the task", e.Run)
			}
			if !sameSpawnLimit(e.MaxDescendants, c.want) {
				t.Errorf("max_descendants %s, want %s", authority.LimitLabel(e.MaxDescendants), authority.LimitLabel(c.want))
			}
			// The depth is named in no case: always kept.
			if !sameSpawnLimit(e.SpawnDepth, recorded) {
				t.Errorf("spawn_depth %s, want the recorded %s", authority.LimitLabel(e.SpawnDepth), authority.LimitLabel(recorded))
			}
		})
	}
}
