package gate

import (
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

var (
	cidA = objproto.ConnectionID{Transport: "ws", ID: 1}
	cidB = objproto.ConnectionID{Transport: "ws", ID: 2}
	rA   = protocol.RunnerID{Id: [16]byte{0xa}}
)

func fullForward() ForwardFacts {
	return ForwardFacts{ID: 7, TaskHex: "t1", Direction: protocol.PortForwardDirection_Remote,
		TargetPort: 80, BindPort: 8080, ClientCID: cidA, RunnerCID: cidB.String()}
}

func fullExec() ExecFacts {
	return ExecFacts{ID: 9, TaskHex: "t1", RunnerID: rA, ClientCID: cidA}
}

// The absence of a permit authorizes nothing: every zero value refuses.
func TestZeroPermitsCoverNothing(t *testing.T) {
	f, e := fullForward(), fullExec()
	for name, end := range map[string]ForwardEnd{
		"EndForward(zero)": EndForward(Permit[ForwardDirection]{}), "TaskEnd": TaskEnd{},
		"ConnEnd": ConnEnd{}, "RunnerEnd": RunnerEnd{}, "RunnerForwardReport": RunnerForwardReport{},
		"ForwardOwner": ForwardOwner{},
	} {
		if end.CoversForward(f) {
			t.Errorf("%s covers a forward", name)
		}
	}
	for name, end := range map[string]ExecEnd{
		"EndExec(zero)": EndExec(Permit[ExecKill]{}), "ConnEnd": ConnEnd{},
		"RunnerExecReport": RunnerExecReport{}, "ExecRollback": ExecRollback{},
	} {
		if end.CoversExec(e) {
			t.Errorf("%s covers an exec", name)
		}
	}
	if (Permit[Regrant]{}).Covers("", 0) || (Permit[Regrant]{}).Covers("t1", 0) {
		t.Error("the zero Permit covers something")
	}
	if RegisteredBy(Permit[Condition]{}, 7).CoversForward(f) || RollbackOf(Permit[Condition]{}, 9).CoversExec(e) {
		t.Error("an owner or rollback derived from the zero Permit covers something")
	}
}

// Review Focus 5: a permit for one object does not end another.
func TestPermitCoversOnlyItsObject(t *testing.T) {
	p := permitFor[ForwardDirection]("t1", 7)
	if !p.Covers("t1", 7) || p.Covers("t1", 8) || p.Covers("t2", 7) {
		t.Errorf("permit (t1, 7): covers (t1,7)=%t (t1,8)=%t (t2,7)=%t", p.Covers("t1", 7), p.Covers("t1", 8), p.Covers("t2", 7))
	}
	f := fullForward()
	if !EndForward(p).CoversForward(f) {
		t.Error("EndForward(t1, 7) does not cover forward 7 of t1")
	}
	f.ID = 8
	if EndForward(p).CoversForward(f) {
		t.Error("EndForward(t1, 7) covers forward 8")
	}
	e := fullExec()
	if EndExec(permitFor[ExecKill]("t1", 8)).CoversExec(e) {
		t.Error("EndExec(t1, 8) covers exec 9")
	}
	if !TestPermit[Regrant]("", 0).Covers("any", 0) || TestPermit[Regrant]("t1", 0).Covers("t2", 0) {
		t.Error("TestPermit: \"\" must cover every target and a named one only itself")
	}
}

func TestInternalConstructorsCheckTheirFact(t *testing.T) {
	f := newFakeFacts()
	fw := fullForward()
	f.forwards[fw.ID] = fw
	ex := fullExec()
	f.execs[ex.ID] = ex

	fw.Run = 1
	f.runs["t1"] = 1
	if _, ok := OnRunEnded(f, "t1", 1); ok {
		t.Error("OnRunEnded on the task's current, live run")
	}
	f.runs["t1"] = 2 // resumed: run 1 is over, run 2 is live
	if te, ok := OnRunEnded(f, "t1", 1); !ok || !te.CoversForward(fw) {
		t.Error("OnRunEnded on a run the task has left: not minted, or does not cover its forward")
	} else if run2 := (ForwardFacts{ID: 2, TaskHex: "t1", Run: 2}); te.CoversForward(run2) {
		t.Error("run 1's TaskEnd covers a run-2 forward")
	} else if other := (ForwardFacts{ID: 1, TaskHex: "t2", Run: 1}); te.CoversForward(other) {
		t.Error("TaskEnd(t1) covers a forward of t2")
	}
	f.ended["t1"] = true
	if _, ok := OnRunEnded(f, "t1", 2); !ok {
		t.Error("OnRunEnded on an ended task's last run")
	}

	fw.ClientGen, ex.ClientGen = 1, 1
	f.gens[cidA] = 1
	if _, ok := OnConnGone(f, cidA, 1); ok {
		t.Error("OnConnGone on a connection generation still identified")
	}
	f.gens[cidA] = 2 // a new connection on the same id
	if ce, ok := OnConnGone(f, cidA, 1); !ok || !ce.CoversForward(fw) || !ce.CoversExec(ex) {
		t.Error("OnConnGone for a generation another connection replaced: not minted, or does not cover what it registered")
	} else if newer := (ForwardFacts{ID: 8, ClientCID: cidA, ClientGen: 2}); ce.CoversForward(newer) {
		t.Error("the old generation's ConnEnd covers the new generation's forward")
	}
	delete(f.gens, cidA)
	if ce, ok := OnConnGone(f, cidA, 1); !ok || !ce.CoversForward(fw) {
		t.Error("OnConnGone on a forgotten connection: not minted, or does not cover what it registered")
	} else if ce2, _ := OnConnGone(f, cidB, 1); ce2.CoversForward(fw) {
		t.Error("ConnEnd(B) covers a forward A registered")
	}

	f.runners[cidB] = rA
	if _, ok := OnRunnerGone(f, cidB); ok {
		t.Error("OnRunnerGone on a current runner connection")
	}
	delete(f.runners, cidB)
	if re, ok := OnRunnerGone(f, cidB); !ok || !re.CoversForward(fw) {
		t.Error("OnRunnerGone on a gone runner connection: not minted, or does not cover its forward")
	}

	if _, ok := OnRunnerForward(f, cidA, fw.ID); ok {
		t.Error("OnRunnerForward from a connection that does not hold the forward")
	}
	if rr, ok := OnRunnerForward(f, cidB, fw.ID); !ok || !rr.CoversForward(fw) {
		t.Error("OnRunnerForward from the forward's runner connection: not minted, or does not cover it")
	}

	if _, ok := OnRunnerExec(f, cidB, ex.ID); ok {
		t.Error("OnRunnerExec from a connection that is not the exec's runner")
	}
	f.runners[cidB] = rA
	if rx, ok := OnRunnerExec(f, cidB, ex.ID); !ok || !rx.CoversExec(ex) {
		t.Error("OnRunnerExec from the exec's current runner: not minted, or does not cover it")
	}
	f.runners[cidB] = protocol.RunnerID{Id: [16]byte{0xb}}
	if _, ok := OnRunnerExec(f, cidB, ex.ID); ok {
		t.Error("OnRunnerExec from a connection now carrying another runner")
	}

	cond := permitFor[Condition]("t1", 0)
	if o := RegisteredBy(cond, 7); !o.CoversForward(fw) {
		t.Error("RegisteredBy(7) does not cover forward 7")
	} else if other := (ForwardFacts{ID: 8, TaskHex: "t1"}); o.CoversForward(other) {
		t.Error("RegisteredBy(7) covers forward 8")
	} else if elsewhere := (ForwardFacts{ID: 7, TaskHex: "t2"}); o.CoversForward(elsewhere) {
		t.Error("RegisteredBy(t1, 7) covers a forward 7 of t2")
	}
	if rb := RollbackOf(cond, 9); !rb.CoversExec(ex) {
		t.Error("RollbackOf(t1, 9) does not cover exec 9 of t1")
	} else if other := (ExecFacts{ID: 9, TaskHex: "t2"}); rb.CoversExec(other) {
		t.Error("RollbackOf(t1, 9) covers an exec 9 of t2")
	}
}

// Review Focus 4: a cascade reaches only the target's strict descendants.
func TestCascadeFromCoversOnlyDescendants(t *testing.T) {
	f, p, c, g, u := family() // p → c → g, u a stranger
	from := permitFor[Regrant](hexOf(c), 0)
	if cp, ok := CascadeFrom(f, from, hexOf(g)); !ok || !cp.Covers(hexOf(g), 0) {
		t.Error("a child of the target: refused")
	}
	for name, id := range map[string]protocol.TaskID{"the target itself": c, "its parent": p, "a stranger": u} {
		if _, ok := CascadeFrom(f, from, hexOf(id)); ok {
			t.Errorf("%s: admitted", name)
		}
	}
	if _, ok := CascadeFrom(f, Permit[Regrant]{}, hexOf(g)); ok {
		t.Error("from the zero Permit: admitted")
	}
}

func TestEveryDeferredClauseIDHasAMarker(t *testing.T) {
	for _, id := range []authority.ClauseID{authority.ClauseControlSeat, authority.ClauseRecordOn,
		authority.ClauseRecordKeep, authority.ClauseRecordSwitch, authority.ClauseScheduleSpawn, authority.ClauseScheduleResume} {
		if !HasClauseMarker(id) {
			t.Errorf("clause %d: no marker", id)
		}
	}
	if HasClauseMarker(authority.ClauseCentral) {
		t.Error("the central clause has a marker: it is never deferred")
	}
}

// A schedule firing resumes only the schedule's bound task, records only if
// the schedule does, and carries the grant the store holds.
func TestFromScheduleCoversOnlyTheBoundTask(t *testing.T) {
	f := newFakeFacts()
	g := authority.Grant{Caps: protocol.Capability_Cancel}
	f.schedules["s1"] = StoredSchedule{Grant: g, BoundTask: "t1"}
	fire, ok := FromSchedule(f, "s1")
	if !ok || !fire.CoversResume("t1") || fire.CoversResume("t2") || fire.CoversResume("") {
		t.Fatal("a firing must resume exactly its bound task")
	}
	if fire.CoversRecord("t1") {
		t.Fatal("a schedule that does not record covered a record flag")
	}
	if fire.Grant().Caps != protocol.Capability_Cancel {
		t.Fatal("the firing does not carry the stored grant")
	}
	if _, ok := FromSchedule(f, "nope"); ok {
		t.Fatal("minted for a schedule the store does not hold")
	}
	if (ScheduleFire{}).Valid() || (ScheduleFire{}).CoversResume("t1") {
		t.Fatal("the zero ScheduleFire acts")
	}
}

// An issue's start is a creation, so it needs spawn (S-D17a): a principal
// without it cannot mint the permit, whatever else it holds. The permit carries
// the grant and record flag it was minted with and covers no resume.
func TestIssueStartNeedsSpawn(t *testing.T) {
	f := newFakeFacts()
	grant := authority.Grant{Caps: protocol.Capability_IssueDecide | protocol.Capability_Cancel}
	noSpawn := f.add(1, protocol.TaskID{}, authority.Grant{Caps: protocol.Capability_IssueDecide})
	spawner := f.add(2, protocol.TaskID{}, authority.Grant{Caps: protocol.Capability_IssueDecide | protocol.Capability_Spawn})

	if _, ok := FromDecision(Resolve(f, TaskIdentity(noSpawn, noKey)), grant, false); ok {
		t.Fatal("a principal without spawn minted an IssueStart")
	}
	if _, ok := FromDecision(Resolve(f, Identity{}), grant, false); ok {
		t.Fatal("no identity minted an IssueStart")
	}
	for name, p := range map[string]Principal{
		"operator": Resolve(f, OperatorIdentity()),
		"spawner":  Resolve(f, TaskIdentity(spawner, noKey)),
	} {
		st, ok := FromDecision(p, grant, true)
		if !ok || !st.Valid() {
			t.Fatalf("%s: not minted", name)
		}
		if st.Grant().Caps != grant.Caps {
			t.Errorf("%s: the permit does not carry the grant it was minted with", name)
		}
		if !st.CoversRecord("any") {
			t.Errorf("%s: record=true was not carried", name)
		}
		if _, ok := FromDecision(p, grant, false); !ok {
			t.Fatalf("%s: not minted for record=false", name)
		}
	}
	if st, _ := FromDecision(Resolve(f, OperatorIdentity()), grant, false); st.CoversRecord("any") {
		t.Error("record=false covered a record flag")
	}
	if (IssueStart{}).Valid() || (IssueStart{}).CoversRecord("x") {
		t.Error("the zero IssueStart acts")
	}
}

// Both permits satisfy TaskCreatePermit, the one parameter type of
// CreateWithinLimitsID; the zero value of each is invalid.
func TestBothPermitsAreTaskCreatePermits(t *testing.T) {
	var _ TaskCreatePermit = ScheduleFire{}
	var _ TaskCreatePermit = IssueStart{}
	for name, p := range map[string]TaskCreatePermit{"ScheduleFire": ScheduleFire{}, "IssueStart": IssueStart{}} {
		if p.Valid() || p.CoversRecord("x") {
			t.Errorf("zero %s acts", name)
		}
	}
}
