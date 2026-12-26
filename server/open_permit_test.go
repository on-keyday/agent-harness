package server

import (
	"errors"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// Review Focus 2: "record this run" is stored only under an authority that
// covers the task; without one the resume or creation is refused and nothing
// changes.
func TestRecordFlagNeedsItsAuthority(t *testing.T) {
	s := NewTaskStore()
	id := createTask(s, protocol.TaskID{})
	s.Finish(id, 0, nil)
	before, _ := s.Get(id)
	anyResume := gate.ResumeBy(gate.TestPermit[gate.ResumeTarget]("", 0))
	recorded := RunSpec{Mode: protocol.RunMode_Background, Record: true}
	_, err := s.Resume(anyResume, nil, id, "p", nil, protocol.RunnerSelector{}, "", protocol.OperatorOn(protocol.ClientSurface_Cli),
		GrantUpdate{}, protocol.TaskKind_Interactive, "", protocol.TaskID{}, false, recorded)
	if !errors.Is(err, ResumeErrRecordUnauthorized) {
		t.Fatalf("a recorded resume with no record authority: err %v", err)
	}
	if after, _ := s.Get(id); after.Status != before.Status || after.Run != before.Run {
		t.Fatalf("the task changed: %v/%d → %v/%d", before.Status, before.Run, after.Status, after.Run)
	}
	otherTask := gate.RecordOnBy(gate.TestPermit[gate.RecordOnClause]("ffff", 0))
	if _, err := s.Resume(anyResume, otherTask, id, "p", nil, protocol.RunnerSelector{}, "", protocol.OperatorOn(protocol.ClientSurface_Cli),
		GrantUpdate{}, protocol.TaskKind_Interactive, "", protocol.TaskID{}, false, recorded); !errors.Is(err, ResumeErrRecordUnauthorized) {
		t.Fatalf("another task's record permit: err %v", err)
	}
	if _, err := s.CreateWithinLimits(nil, "/r", "p", protocol.TaskKind_Interactive, protocol.OperatorOn(protocol.ClientSurface_Cli),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{}, "", recorded); !errors.Is(err, ErrRecordUnauthorized) {
		t.Fatalf("a recorded creation with no record authority: err %v", err)
	}
	// Not recording needs nothing.
	if _, err := s.CreateWithinLimits(nil, "/r", "p", protocol.TaskKind_Interactive, protocol.OperatorOn(protocol.ClientSurface_Cli),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{}, "", RunSpec{Mode: protocol.RunMode_Background}); err != nil {
		t.Fatalf("an unrecorded creation: %v", err)
	}
}

func TestResumeWithAnotherTasksPermitChangesNothing(t *testing.T) {
	s := NewTaskStore()
	t1 := createTask(s, protocol.TaskID{})
	t2 := createTask(s, protocol.TaskID{})
	s.Finish(t2, 0, nil)
	before, _ := s.Get(t2)
	forT1 := gate.ResumeBy(gate.TestPermit[gate.ResumeTarget](t1, 0))
	if _, err := s.Resume(forT1, nil, t2, "p", nil, protocol.RunnerSelector{}, "", protocol.OperatorOn(protocol.ClientSurface_Cli),
		GrantUpdate{}, protocol.TaskKind_Interactive, "", protocol.TaskID{}, false, RunSpec{}); !errors.Is(err, ResumeErrNotFound) {
		t.Fatalf("T1's resume permit on T2: err %v, want ResumeErrNotFound", err)
	}
	if after, _ := s.Get(t2); after.Status != before.Status || after.Run != before.Run {
		t.Fatal("T2 was resumed")
	}
}

// Review Focus 1, at the effect: an attached start hands the control seat
// only under a seat permit for its task; without one it is refused
// detach_required and the task is finished, before any stream is opened.
func TestAttachedStartNeedsTheSeat(t *testing.T) {
	h := &TaskHandler{Tasks: NewTaskStore(), Registry: NewRegistry()}
	taskHex := addRunningTask(t, h, 0x7b, "runner-1")
	conn := &fakeConn{nextStreamID: 1}
	_, st, _ := h.startSession(sessionStart{TaskIDHex: taskHex, TUIConn: conn,
		Seat: gate.TestPermit[gate.ControlSeatClause]("ffff", 0)})
	if st != protocol.OpenInteractiveStatus_DetachRequired {
		t.Fatalf("an attached start under another task's seat: %v, want detach_required", st)
	}
	if len(conn.bidiStreams) != 0 {
		t.Fatal("a client stream was opened without the seat")
	}
}

// Review Focus 1 through Handle: a confined task's fresh attached open binds
// its control seat to the task it creates (BindNewChild) under every base
// that covers a new child, and attaches.
func TestFreshAttachedOpenAttachesUnderTheBoundSeat(t *testing.T) {
	for name, scope := range map[string]authority.Scope{
		"subtree":              {Base: protocol.ScopeBase_Subtree},
		"subtree without self": {Base: protocol.ScopeBase_Subtree, ExcludeSelf: true},
		"global":               {Base: protocol.ScopeBase_Global},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHandler(t)
			openRunner(t, h)
			opener := h.Tasks.Create("/r", "p", protocol.TaskKind_Interactive, protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "",
				protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_Spawn | protocol.Capability_ExecControl, Scope: scope}, "")
			conn := &fakeConn{id: tcid("confined-opener-" + name), nextBidi: newFakeStream(t)}
			recordTask(t, h, conn.ConnectionID(), opener)
			oi := protocol.OpenInteractiveRequest{Kind: protocol.TaskKind_Interactive}
			oi.SetRepoPath([]byte("/r"))
			req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_OpenInteractive, RequestId: 1}}
			req.SetOpenInteractive(oi)
			h.Handle(conn, encodeTaskControlRequest(t, req))
			r := lastTaskControlResponse(t, conn)
			o := r.OpenInteractive()
			if o == nil || o.Status != protocol.OpenInteractiveStatus_Ok || !o.Attached() {
				t.Fatalf("a confined fresh attached open: %+v, want ok and attached", o)
			}
		})
	}
}

// genConn is a connection handle that carries its own generation, as every
// production connection does (streamingConn).
type genConn struct {
	*fakeConn
	gen uint64
}

func (c genConn) ConnGen() uint64 { return c.gen }
