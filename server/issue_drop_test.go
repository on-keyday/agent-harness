package server

import (
	"encoding/hex"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A drop answers "do not do this": no task, the issue closes as dropped, and the
// decision keeps the reason. These pin it at both layers: Server.decideIssue
// (the state change) and the handler (what it asks of the caller).

func TestDropClosesWithoutStartingATask(t *testing.T) {
	s := newIssueServer(t, t.TempDir())
	// A drop needs no repo or agent: nothing is started.
	id := putIssue(t, s, Issue{})
	if err := s.cfg.Issues.Update(id, func(i *Issue) error { i.Repo, i.Agent = "", ""; return nil }); err != nil {
		t.Fatal(err)
	}
	decider := terminalTask(t, s) // made before the count: it is not the drop's
	before := len(s.tasks.List(0))

	// No Permit: a drop mints no authority.
	in := IssueDecideInput{Proposal: -1, Text: "already fixed on main", Drop: true,
		Decider: taskIDFromHex(decider), DeciderCaller: protocol.CallerOf(protocol.CallerKind_Agent)}
	taskHex, st, msg := s.decideIssue(id, in)
	if st != protocol.IssueStatus_Ok || taskHex != "" {
		t.Fatalf("drop = %q, %v, %q; want ok and no task", taskHex, st, msg)
	}
	i := getIssue(t, s, id)
	if i.State != protocol.IssueState_Closed || i.CloseReason != protocol.IssueCloseReason_Dropped {
		t.Errorf("state %v reason %v, want closed / dropped", i.State, i.CloseReason)
	}
	if i.Decision == nil || i.Decision.Text != "already fixed on main" || i.Decision.Proposal != -1 {
		t.Errorf("decision = %+v, want the reason kept as the decision's text", i.Decision)
	}
	if len(i.TaskIDs) != 0 {
		t.Errorf("task ids = %v, a drop starts none", i.TaskIDs)
	}
	if after := len(s.tasks.List(0)); after != before {
		t.Errorf("%d tasks after a drop, %d before", after, before)
	}
	wantKinds(t, i, protocol.IssueHistoryKind_Decided, protocol.IssueHistoryKind_Closed)
	wantDecider(t, i, decider, protocol.CallerOf(protocol.CallerKind_Agent))
}

func TestDropRefusals(t *testing.T) {
	s := newIssueServer(t, t.TempDir())
	drop := func(mut func(*IssueDecideInput)) IssueDecideInput {
		in := IssueDecideInput{Proposal: -1, Text: "not worth doing", Drop: true}
		mut(&in)
		return in
	}
	for name, c := range map[string]struct {
		in   IssueDecideInput
		want protocol.IssueStatus
	}{
		"no reason":         {drop(func(in *IssueDecideInput) { in.Text = "" }), protocol.IssueStatus_BadBody},
		"a proposal":        {drop(func(in *IssueDecideInput) { in.Proposal = 0 }), protocol.IssueStatus_BadBody},
		"edited since read": {drop(func(in *IssueDecideInput) { in.SeenEditedAt = 1 }), protocol.IssueStatus_Changed},
	} {
		id := putIssue(t, s, Issue{Proposals: []IssueProposal{{Text: "p"}}})
		if _, st, msg := s.decideIssue(id, c.in); st != c.want {
			t.Errorf("%s: %v %q, want %v", name, st, msg, c.want)
		}
		if i := getIssue(t, s, id); i.State != protocol.IssueState_Open || i.Decision != nil || len(i.History) != 0 {
			t.Errorf("%s: a refused drop changed the issue: %+v", name, i)
		}
	}
	// A closed issue is not open.
	id := putIssue(t, s, Issue{})
	if _, st, _ := s.decideIssue(id, drop(func(*IssueDecideInput) {})); st != protocol.IssueStatus_Ok {
		t.Fatalf("first drop: %v", st)
	}
	if _, st, _ := s.decideIssue(id, drop(func(*IssueDecideInput) {})); st != protocol.IssueStatus_NotOpen {
		t.Errorf("a second drop: %v, want not_open", st)
	}
}

// dropRequest is a decide the way `issue decide --drop --text …` builds it.
func (e *issueEnv) drop(t *testing.T, conn *fakeConn, id, text string, tweak func(*protocol.IssueDecideRequest)) protocol.TaskControlResponse {
	t.Helper()
	req := protocol.IssueDecideRequest{Id: issueIDOf(t, id)}
	req.SetDrop(true)
	var body *protocol.IssueBody
	if text != "" {
		req.BodyStreamId = issueBodyID
		body = issueBody("", "", "", text)
	}
	if tweak != nil {
		tweak(&req)
	}
	return e.send(t, conn, protocol.TaskControlKind_IssueDecide, func(r *protocol.TaskControlRequest) { r.SetIssueDecide(req) }, body)
}

// issue_decide alone is enough to drop: nothing is started, so no spawn, and the
// issue needs no repo. The same caller cannot start a task (spawn is missing).
func TestIssueDropNeedsOnlyIssueDecide(t *testing.T) {
	e := newIssueEnv(t)
	deciderConn, decider := e.agent(t, protocol.Capability_IssueDecide, "")
	_, filer := e.agent(t, issueEditBit, decider) // a child of the decider files the issue
	id := e.seedIssue(t, "child's", filer)
	if err := e.store.Update(id, func(i *Issue) error { i.Repo = ""; return nil }); err != nil {
		t.Fatal(err)
	}

	if r := issueResp(t, e.drop(t, deciderConn, id, "already fixed", nil)); r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("drop with issue_decide only: %v %q", r.Status, r.Message)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.decided) != 1 || !e.decided[0].Drop || e.decided[0].Text != "already fixed" || e.decided[0].Permit.Valid() {
		t.Fatalf("decide input = %+v, want a drop with the reason and no permit", e.decided)
	}
}

// What a drop ignores it refuses: a proposal, a deadline, a runner, authority.
func TestIssueDropRefusesTheFieldsItWouldIgnore(t *testing.T) {
	e := newIssueEnv(t)
	deciderConn, decider := e.agent(t, protocol.Capability_IssueDecide, "")
	_, filer := e.agent(t, issueEditBit, decider)
	id := e.seedIssue(t, "child's", filer)

	for name, tweak := range map[string]func(*protocol.IssueDecideRequest){
		"a proposal": func(r *protocol.IssueDecideRequest) { r.SetProposalPresent(true); r.SetProposal(0) },
		"a deadline": func(r *protocol.IssueDecideRequest) { r.SetDeadlinePresent(true); r.SetDeadlineMs(1000) },
		"a runner": func(r *protocol.IssueDecideRequest) {
			r.SetSelectorPresent(true)
			r.SetSelector(protocol.RunnerSelector{})
		},
		"caps": func(r *protocol.IssueDecideRequest) {
			r.SetRequestedCapsPresent(true)
			r.SetRequestedCaps(protocol.Capability_FileRead)
		},
		"a scope": func(r *protocol.IssueDecideRequest) { r.SetScopePresent(true); r.SetScope(protocol.TaskScope{}) },
		"a deliver": func(r *protocol.IssueDecideRequest) {
			r.SetDeliverPresent(true)
			r.SetDeliver(protocol.IssueDeliver_None)
		},
		"an agent": func(r *protocol.IssueDecideRequest) {
			r.SetAgentPresent(true)
			r.SetAgentProfile([]byte("codex"))
		},
		"agent args": func(r *protocol.IssueDecideRequest) {
			r.SetAgentArgsPresent(true)
			r.SetAgentArgs(protocol.AgentArgsFromStrings([]string{"--model", "o3"}))
		},
		"spawn depth": func(r *protocol.IssueDecideRequest) {
			r.SetSpawnDepthPresent(true)
			r.SetSpawnDepth(protocol.SpawnLimit{})
		},
		// Amendment 14: session new's other run options.
		"a turn end": func(r *protocol.IssueDecideRequest) {
			r.SetTurnEndPresent(true)
			r.SetTurnEnd(protocol.TurnEndSignal_Off)
		},
		"a kind": func(r *protocol.IssueDecideRequest) { r.SetKindPresent(true); r.SetKind(protocol.TaskKind_Stream) },
		"a size": func(r *protocol.IssueDecideRequest) {
			r.SetSizePresent(true)
			r.SetInitialRows(40)
			r.SetInitialCols(120)
		},
		"a record switch": func(r *protocol.IssueDecideRequest) { r.SetRecordSet(true) },
		"a layout": func(r *protocol.IssueDecideRequest) {
			r.SetLayoutPresent(true)
			r.SetLayout(protocol.OpenLayout{})
		},
	} {
		if r := issueResp(t, e.drop(t, deciderConn, id, "no", tweak)); r.Status != protocol.IssueStatus_BadBody {
			t.Errorf("drop with %s: %v, want bad_body", name, r.Status)
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.decided) != 0 {
		t.Errorf("%d malformed drops reached the server: %+v", len(e.decided), e.decided)
	}
}

// A drop is a decision like any other: the filer may drop its own issue, and
// the decide input names the filer as the decider.
func TestIssueDropByTheFiler(t *testing.T) {
	e := newIssueEnv(t)
	filerConn, filer := e.agent(t, issueAgentCaps, "")
	id := issueHex(e.newIssue(t, filerConn, "t", "b", "").Id)
	if r := issueResp(t, e.drop(t, filerConn, id, "never mind", nil)); r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("filer dropping its own issue: %v %q", r.Status, r.Message)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.decided) != 1 || !e.decided[0].Drop {
		t.Fatalf("decides = %+v, want one drop", e.decided)
	}
	if in := e.decided[0]; hex.EncodeToString(in.Decider.Id[:]) != filer || in.DeciderCaller.Kind != protocol.CallerKind_Agent {
		t.Errorf("decider = %x kind %v, want the filer and agent", in.Decider.Id, in.DeciderCaller)
	}
}
