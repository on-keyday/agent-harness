package server

import (
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The rest of `session new`'s run options on a decide (issue-tracker spec,
// Amendment 14): the handler reads each one into the decision input, refuses
// a shape a background open refuses, and denies a recording or a layout to a
// decider without the bit.

func (e *issueEnv) decideWith(t *testing.T, conn *fakeConn, id string, tweak func(*protocol.IssueDecideRequest)) protocol.TaskControlResponse {
	t.Helper()
	req := protocol.IssueDecideRequest{Id: issueIDOf(t, id), BodyStreamId: issueBodyID}
	tweak(&req)
	return e.send(t, conn, protocol.TaskControlKind_IssueDecide, func(r *protocol.TaskControlRequest) { r.SetIssueDecide(req) },
		issueBody("", "", "", "go"))
}

func TestIssueDecideHandlerReadsRunOptions(t *testing.T) {
	e := newIssueEnv(t)
	op := e.operator()
	id := e.seedIssue(t, "t", "")
	r := issueResp(t, e.decideWith(t, op, id, func(r *protocol.IssueDecideRequest) {
		r.SetKindPresent(true)
		r.SetKind(protocol.TaskKind_Stream)
		r.SetTurnEndPresent(true)
		r.SetTurnEnd(protocol.TurnEndSignal_Off)
		r.SetBlockedPresent(true)
		r.SetBlockedMs(uint64((20 * time.Minute).Milliseconds()))
		r.SetQueueTimeoutPresent(true)
		r.SetQueueTimeoutMs(0)
		r.SetSizePresent(true)
		r.SetInitialRows(50)
		r.SetInitialCols(200)
		r.SetRecordSet(true)
		r.SetRecord(false)
		var l protocol.OpenLayout
		l.SetWorktreeSet(true)
		l.SetWorktree(true)
		r.SetLayoutPresent(true)
		r.SetLayout(l)
	}))
	if r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("decide = %v %q", r.Status, r.Message)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.decided) != 1 {
		t.Fatalf("decided = %d inputs", len(e.decided))
	}
	in := e.decided[0]
	c := in.Run.Cond
	switch {
	case in.kind() != protocol.TaskKind_Stream:
		t.Errorf("kind = %v, want stream", in.kind())
	case c.TurnEnd != protocol.TurnEndSignal_Off || c.Blocked != 20*time.Minute || c.Quiet != 0:
		t.Errorf("conditions = %+v, want turn end off, blocked 20m, quiet unnamed", c)
	case !in.QueueTimeoutNamed || c.QueueTimeout != 0:
		t.Errorf("queue timeout = %v named=%v, want a named 0", c.QueueTimeout, in.QueueTimeoutNamed)
	case c.Rows != 50 || c.Cols != 200:
		t.Errorf("size = %dx%d, want 50x200", c.Rows, c.Cols)
	case in.Run.Record || in.Run.NoPTY:
		t.Errorf("record / no-pty = %v / %v, want off / a stream's PTY-less default (false)", in.Run.Record, in.Run.NoPTY)
	case in.Run.Layout == nil || in.Run.Layout.Worktree == nil || !*in.Run.Layout.Worktree || in.Run.Layout.Inject != nil:
		t.Errorf("layout = %+v, want worktree on, inject unnamed", in.Run.Layout)
	}
	// What the store makes of it: the decision's defaults fill only what is unnamed.
	spec := in.runSpec()
	if spec.Mode != protocol.RunMode_Background || spec.Cond.Deadline != defaultIssueDeadline || spec.Cond.Quiet != defaultQuiet ||
		spec.Cond.QueueTimeout != 0 || spec.Cond.TurnEnd != protocol.TurnEndSignal_Off {
		t.Errorf("run spec = %+v", spec)
	}
}

// Naming nothing keeps a decision's run what it was: interactive, a PTY, the
// decision's 1h queue timeout and the background defaults.
func TestIssueDecideHandlerNamingNothingKeepsTheDefaults(t *testing.T) {
	e := newIssueEnv(t)
	op := e.operator()
	id := e.seedIssue(t, "t", "")
	if r := issueResp(t, e.decideWith(t, op, id, func(*protocol.IssueDecideRequest) {})); r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("decide = %v %q", r.Status, r.Message)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	in := e.decided[0]
	spec := in.runSpec()
	want := RunConditions{Deadline: defaultIssueDeadline, QueueTimeout: defaultIssueQueueTimeout}.WithDefaults(protocol.TaskKind_Interactive)
	if in.kind() != protocol.TaskKind_Interactive || spec.Cond != want || spec.NoPTY || spec.Layout != nil || in.QueueTimeoutNamed {
		t.Errorf("kind %v spec %+v named=%v, want interactive with %+v", in.kind(), spec, in.QueueTimeoutNamed, want)
	}
}

func TestIssueDecideHandlerRefusesWhatABackgroundOpenRefuses(t *testing.T) {
	e := newIssueEnv(t)
	op := e.operator()
	for name, tweak := range map[string]func(*protocol.IssueDecideRequest){
		"a PTY on a stream session": func(r *protocol.IssueDecideRequest) {
			r.SetKindPresent(true)
			r.SetKind(protocol.TaskKind_Stream)
			r.SetPtySet(true)
			r.SetPty(true)
		},
		"a credential kind": func(r *protocol.IssueDecideRequest) {
			r.SetKindPresent(true)
			r.SetKind(protocol.TaskKind_Credential)
		},
		"a quiet turn end on a stream session": func(r *protocol.IssueDecideRequest) {
			r.SetKindPresent(true)
			r.SetKind(protocol.TaskKind_Stream)
			r.SetTurnEndPresent(true)
			r.SetTurnEnd(protocol.TurnEndSignal_Quiet)
		},
		"an undefined turn end": func(r *protocol.IssueDecideRequest) {
			r.SetTurnEndPresent(true)
			r.SetTurnEnd(protocol.TurnEndSignal(9))
		},
		"a quiet out of range": func(r *protocol.IssueDecideRequest) {
			r.SetQuietPresent(true)
			r.SetQuietMs(maxConditionMs + 1)
		},
	} {
		id := e.seedIssue(t, name, "")
		if r := issueResp(t, e.decideWith(t, op, id, tweak)); r.Status != protocol.IssueStatus_BadBody {
			t.Errorf("%s: %v %q, want bad_body", name, r.Status, r.Message)
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.decided) != 0 {
		t.Errorf("%d refused decides reached the server", len(e.decided))
	}
}

// --record needs record_persist (the gate's clause) and a layout needs
// worktree_mode (the handler's); each refusal names its bit.
func TestIssueDecideRecordAndLayoutNeedTheirBits(t *testing.T) {
	e := newIssueEnv(t)
	deciderConn, decider := e.agent(t, protocol.Capability_IssueDecide|protocol.Capability_Spawn, "")
	_, filer := e.agent(t, issueEditBit, decider)
	for name, c := range map[string]struct {
		tweak func(*protocol.IssueDecideRequest)
		want  protocol.Capability
	}{
		"--record": {func(r *protocol.IssueDecideRequest) { r.SetRecordSet(true); r.SetRecord(true) }, protocol.Capability_RecordPersist},
		"--worktree": {func(r *protocol.IssueDecideRequest) {
			var l protocol.OpenLayout
			l.SetWorktreeSet(true)
			l.SetWorktree(false)
			r.SetLayoutPresent(true)
			r.SetLayout(l)
		}, protocol.Capability_WorktreeMode},
	} {
		id := e.seedIssue(t, name, filer)
		resp := e.decideWith(t, deciderConn, id, c.tweak)
		pd := resp.PermissionDenied()
		if resp.Kind != protocol.TaskControlKind_PermissionDenied || pd == nil || pd.RequiredCap != c.want {
			t.Errorf("%s: %v %+v, want permission_denied naming %v", name, resp.Kind, pd, c.want)
		}
	}
	// --no-record and a decider with nothing to add need nothing more.
	id := e.seedIssue(t, "off", filer)
	if r := issueResp(t, e.decideWith(t, deciderConn, id, func(r *protocol.IssueDecideRequest) { r.SetRecordSet(true) })); r.Status != protocol.IssueStatus_Ok {
		t.Errorf("--no-record: %v %q", r.Status, r.Message)
	}
}
