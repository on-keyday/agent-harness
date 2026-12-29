package server

import (
	"errors"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// CreateWithinLimitsID acts only for a minted permit, and each kind of permit
// refuses with its own error: a schedule's zero firing is ErrNoScheduleFire,
// an issue's zero start is ErrNoIssueStart. Nothing is created either way.
func TestCreateWithinLimitsIDRefusesInvalidPermits(t *testing.T) {
	s := NewTaskStore()
	for name, c := range map[string]struct {
		permit gate.TaskCreatePermit
		want   error
	}{
		"zero ScheduleFire": {gate.ScheduleFire{}, ErrNoScheduleFire},
		"zero IssueStart":   {gate.IssueStart{}, ErrNoIssueStart},
	} {
		id := newTaskID()
		err := s.CreateWithinLimitsID(c.permit, id, "/r", "p", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli),
			protocol.TaskID{}, nil, protocol.RunnerSelector{}, nil, "", RunSpec{})
		if !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", name, err, c.want)
		}
		if _, ok := s.Get(id); ok {
			t.Errorf("%s: a task was created", name)
		}
	}
}

// A minted IssueStart creates the task with the grant it carries, and refuses
// a record flag it does not cover.
func TestCreateWithinLimitsIDActsForAnIssueStart(t *testing.T) {
	h := newTestHandler(t)
	cid := objproto.ConnectionID{Transport: "ws", ID: 1}
	recordOperator(h, cid)
	p := principal(t, h, cid)
	grant := authority.Grant{Caps: protocol.Capability_FileRead}

	start, ok := gate.FromDecision(p, grant, false)
	if !ok {
		t.Fatal("the operator could not mint an IssueStart")
	}
	id := newTaskID()
	if err := h.Tasks.CreateWithinLimitsID(start, id, "/r", "p", protocol.TaskKind_Stream, protocol.OperatorOn(protocol.ClientSurface_Webui),
		protocol.TaskID{}, nil, protocol.RunnerSelector{}, nil, "", RunSpec{Mode: protocol.RunMode_Background}); err != nil {
		t.Fatalf("create: %v", err)
	}
	e, ok := h.Tasks.Get(id)
	if !ok || e.Grant().Caps != protocol.Capability_FileRead {
		t.Fatalf("created task = %+v, %v; want the permit's grant", e, ok)
	}
	err := h.Tasks.CreateWithinLimitsID(start, newTaskID(), "/r", "p", protocol.TaskKind_Stream, protocol.OperatorOn(protocol.ClientSurface_Webui),
		protocol.TaskID{}, nil, protocol.RunnerSelector{}, nil, "", RunSpec{Mode: protocol.RunMode_Background, Record: true})
	if !errors.Is(err, ErrRecordUnauthorized) {
		t.Errorf("record under a permit minted with record=false: %v, want ErrRecordUnauthorized", err)
	}
}
