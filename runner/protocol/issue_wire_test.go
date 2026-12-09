package protocol

import "testing"

func TestIssueRequestsRoundTrip(t *testing.T) {
	var id IssueID
	copy(id.Id[:], "0123456789abcdef")

	t.Run("new", func(t *testing.T) {
		var in IssueNewRequest
		in.SetRepoPresent(true)
		in.SetRepoPath([]byte("/r"))
		in.SetAgentPresent(true)
		in.SetAgentProfile([]byte("claude"))
		in.BodyStreamId = 7
		short := len(in.MustAppend(nil))
		in.SetAgentArgsPresent(true)
		in.SetAgentArgs(AgentArgsFromStrings([]string{"-x"}))
		raw := in.MustAppend(nil)
		if len(raw) != short+2+2+2 { // count, one arg's length, "-x"
			t.Errorf("agent args cost %d bytes, want 6", len(raw)-short)
		}
		var out IssueNewRequest
		if err := out.DecodeExact(raw); err != nil {
			t.Fatal(err)
		}
		if !out.RepoPresent() || string(*out.RepoPath()) != "/r" || string(*out.AgentProfile()) != "claude" || out.BodyStreamId != 7 ||
			!out.AgentArgsPresent() || out.AgentArgs().AsStrings()[0] != "-x" {
			t.Errorf("round-trip = %+v", out)
		}
	})

	t.Run("edit carries an agent-args list last; present and empty is a clear", func(t *testing.T) {
		in := IssueEditRequest{Id: id, BodyStreamId: 3}
		in.SetAgentArgsPresent(true)
		in.SetAgentArgs(AgentArgs{})
		var out IssueEditRequest
		if err := out.DecodeExact(in.MustAppend(nil)); err != nil {
			t.Fatal(err)
		}
		if !out.AgentArgsPresent() || len(out.AgentArgs().AsStrings()) != 0 || out.BodyStreamId != 3 {
			t.Errorf("round-trip = %+v", out)
		}
	})

	t.Run("decide carries a proposal, a deadline, a runner choice and the authority block", func(t *testing.T) {
		var in IssueDecideRequest
		in.Id = id
		in.SetProposalPresent(true)
		in.SetProposal(2)
		in.SetDeadlinePresent(true)
		in.SetDeadlineMs(1800000)
		in.SetRequestedCapsPresent(true)
		in.SetRequestedCaps(Capability_Spawn | Capability_FileRead)
		in.BodyStreamId = 9
		var out IssueDecideRequest
		if err := out.DecodeExact(in.MustAppend(nil)); err != nil {
			t.Fatal(err)
		}
		if out.Id != id || !out.ProposalPresent() || *out.Proposal() != 2 || *out.DeadlineMs() != 1800000 ||
			*out.RequestedCaps() != Capability_Spawn|Capability_FileRead || out.BodyStreamId != 9 {
			t.Errorf("round-trip = %+v", out)
		}
	})

	t.Run("decide carries a deliver last; a request without it is a byte shorter", func(t *testing.T) {
		var in IssueDecideRequest
		in.Id = id
		in.SetSeenPresent(true)
		in.SetSeenEditedAt(42)
		short := len(in.MustAppend(nil))
		in.SetDeliverPresent(true)
		in.SetDeliver(IssueDeliver_Land)
		raw := in.MustAppend(nil)
		if len(raw) != short+1 {
			t.Errorf("deliver costs %d bytes, want 1", len(raw)-short)
		}
		var out IssueDecideRequest
		if err := out.DecodeExact(raw); err != nil {
			t.Fatal(err)
		}
		if !out.DeliverPresent() || *out.Deliver() != IssueDeliver_Land || *out.SeenEditedAt() != 42 {
			t.Errorf("round-trip = %+v", out)
		}
	})

	t.Run("decide carries the run's agent and agent args after the deliver; a request naming neither is unchanged", func(t *testing.T) {
		var in IssueDecideRequest
		in.Id = id
		in.SetDeliverPresent(true)
		in.SetDeliver(IssueDeliver_None)
		short := len(in.MustAppend(nil))
		in.SetAgentPresent(true)
		in.SetAgentProfile([]byte("codex"))
		in.SetAgentArgsPresent(true)
		in.SetAgentArgs(AgentArgsFromStrings([]string{"--model", "o3"}))
		raw := in.MustAppend(nil)
		// agent: u8 len + 5; args: u16 count + (u16 len + 7) + (u16 len + 2)
		if want := short + 1 + 5 + 2 + 2 + 7 + 2 + 2; len(raw) != want {
			t.Errorf("request is %d bytes, want %d", len(raw), want)
		}
		var out IssueDecideRequest
		if err := out.DecodeExact(raw); err != nil {
			t.Fatal(err)
		}
		if !out.AgentPresent() || string(*out.AgentProfile()) != "codex" || !out.AgentArgsPresent() ||
			len(out.AgentArgs().AsStrings()) != 2 || out.AgentArgs().AsStrings()[1] != "o3" || *out.Deliver() != IssueDeliver_None {
			t.Errorf("round-trip = %+v", out)
		}
	})

	t.Run("propose and id-only", func(t *testing.T) {
		in := IssueProposeRequest{Id: id, BodyStreamId: 3}
		var out IssueProposeRequest
		if err := out.DecodeExact(in.MustAppend(nil)); err != nil || out.Id != id || out.BodyStreamId != 3 {
			t.Errorf("propose round-trip = %+v, %v", out, err)
		}
		in2 := IssueIDRequest{Id: id}
		var out2 IssueIDRequest
		if err := out2.DecodeExact(in2.MustAppend(nil)); err != nil || out2.Id != id {
			t.Errorf("id round-trip = %+v, %v", out2, err)
		}
	})
}

func TestIssueResponseAndRowsRoundTrip(t *testing.T) {
	var id IssueID
	copy(id.Id[:], "0123456789abcdef")
	resp := IssueResponse{Status: IssueStatus_Exists, Id: id, IssueState: IssueState_Running, StreamId: 4}
	resp.SetMessage([]byte("already filed"))
	var gotResp IssueResponse
	if err := gotResp.DecodeExact(resp.MustAppend(nil)); err != nil {
		t.Fatal(err)
	}
	if gotResp.Status != IssueStatus_Exists || gotResp.Id != id || gotResp.IssueState != IssueState_Running ||
		string(gotResp.Message) != "already filed" || gotResp.StreamId != 4 {
		t.Errorf("response round-trip = %+v", gotResp)
	}

	row := IssueRow{Id: id, IssueState: IssueState_Closed, CloseReason: IssueCloseReason_TaskSucceeded, ProposalCount: 2, TaskCount: 3, CreatedAt: 5, EditedAt: 6}
	row.SetTitle([]byte("flaky test"))
	row.SetRepo([]byte("/r"))
	row.SetKey([]byte("https://example.invalid/1"))
	list := IssueListBody{}
	list.SetRows([]IssueRow{row, row})
	var gotList IssueListBody
	if err := gotList.DecodeExact(list.MustAppend(nil)); err != nil {
		t.Fatal(err)
	}
	if len(gotList.Rows) != 2 || gotList.Rows[1].CloseReason != IssueCloseReason_TaskSucceeded ||
		string(gotList.Rows[0].Title) != "flaky test" || string(gotList.Rows[0].Key) != "https://example.invalid/1" {
		t.Errorf("list round-trip = %+v", gotList)
	}
}

func TestIssueDetailRoundTrip(t *testing.T) {
	var d IssueDetail
	d.Row.IssueState = IssueState_Running
	d.SetAgent([]byte("claude"))
	d.AgentArgs = AgentArgsFromStrings([]string{"--model", "o3"})
	d.SetBody([]byte("the body"))
	var p IssueProposal
	p.SetText([]byte("retry with backoff"))
	d.SetProposals([]IssueProposal{p})
	d.SetDecisionPresent(true)
	var dec IssueDecision
	dec.Proposal = 0
	dec.SetText([]byte("do it"))
	dec.At = 11
	dec.SetAgent([]byte("codex"))
	dec.AgentArgs = AgentArgsFromStrings([]string{"-x"})
	d.SetDecision(dec)
	var h IssueHistoryEntry
	h.Kind = IssueHistoryKind_Decided
	h.At = 12
	h.SetMessage([]byte("m"))
	h.SetAgent([]byte("codex"))
	h.AgentArgs = AgentArgsFromStrings([]string{"-x"})
	d.SetHistory([]IssueHistoryEntry{h})
	var got IssueDetail
	if err := got.DecodeExact(d.MustAppend(nil)); err != nil {
		t.Fatal(err)
	}
	if got.Row.IssueState != IssueState_Running || string(got.Body) != "the body" || len(got.Proposals) != 1 ||
		!got.DecisionPresent() || got.Decision().At != 11 || len(got.History) != 1 || got.History[0].Kind != IssueHistoryKind_Decided ||
		string(got.Decision().Agent) != "codex" || got.Decision().AgentArgs.AsStrings()[0] != "-x" ||
		string(got.History[0].Agent) != "codex" || got.History[0].AgentArgs.AsStrings()[0] != "-x" ||
		got.AgentArgs.AsStrings()[1] != "o3" {
		t.Errorf("detail round-trip = %+v", got)
	}
}

// Every issue verb has a request and a response arm in the task-control
// unions; a kind with no arm decodes as "Unexpected task".
func TestIssueKindsHaveUnionArms(t *testing.T) {
	kinds := []TaskControlKind{
		TaskControlKind_IssueNew, TaskControlKind_IssueEdit, TaskControlKind_IssuePropose,
		TaskControlKind_IssueDecide, TaskControlKind_IssueClose, TaskControlKind_IssueReopen,
		TaskControlKind_IssueRm, TaskControlKind_IssueList, TaskControlKind_IssueShow,
	}
	for _, k := range kinds {
		resp := TaskControlResponse{Kind: k, RequestId: 1}
		switch k {
		case TaskControlKind_IssueNew:
			resp.SetIssueNew(IssueResponse{Status: IssueStatus_Ok})
		case TaskControlKind_IssueEdit:
			resp.SetIssueEdit(IssueResponse{Status: IssueStatus_Ok})
		case TaskControlKind_IssuePropose:
			resp.SetIssuePropose(IssueResponse{Status: IssueStatus_Ok})
		case TaskControlKind_IssueDecide:
			resp.SetIssueDecide(IssueResponse{Status: IssueStatus_Ok})
		case TaskControlKind_IssueClose:
			resp.SetIssueClose(IssueResponse{Status: IssueStatus_Ok})
		case TaskControlKind_IssueReopen:
			resp.SetIssueReopen(IssueResponse{Status: IssueStatus_Ok})
		case TaskControlKind_IssueRm:
			resp.SetIssueRm(IssueResponse{Status: IssueStatus_Ok})
		case TaskControlKind_IssueList:
			resp.SetIssueList(IssueResponse{Status: IssueStatus_Ok})
		case TaskControlKind_IssueShow:
			resp.SetIssueShow(IssueResponse{Status: IssueStatus_Ok})
		}
		var got TaskControlResponse
		if err := got.DecodeExact(resp.MustAppend(nil)); err != nil {
			t.Errorf("%v response arm: %v", k, err)
		}
	}
	var req TaskControlRequest
	req.Header.Kind = TaskControlKind_IssueList
	req.SetIssueList(IssueListRequest{})
	var gotReq TaskControlRequest
	if err := gotReq.DecodeExact(req.MustAppend(nil)); err != nil || gotReq.IssueList() == nil {
		t.Errorf("list request arm: %v", err)
	}
}

func TestIssueClientKindAndEvent(t *testing.T) {
	if ClientKind_Issue == ClientKind_Schedule || ClientKind_Issue == ClientKind_Credential {
		t.Fatal("ClientKind.issue collides with an existing kind")
	}
	var id IssueID
	copy(id.Id[:], "0123456789abcdef")
	ev := IssueStatusEvent{Kind: StatusEventKind_IssueChanged, IssueId: id, Ts: 9, IssueState: IssueState_Closed, CloseReason: IssueCloseReason_Dropped}
	var got IssueStatusEvent
	if err := got.DecodeExact(ev.MustAppend(nil)); err != nil {
		t.Fatal(err)
	}
	if got.Kind != StatusEventKind_IssueChanged || got.IssueId != id || got.IssueState != IssueState_Closed || got.CloseReason != IssueCloseReason_Dropped {
		t.Errorf("event round-trip = %+v", got)
	}
}

// A task row names the issue that started it, as it names its schedule.
func TestTaskInfoAndEventCarryIssueID(t *testing.T) {
	var id IssueID
	copy(id.Id[:], "0123456789abcdef")
	var ti TaskInfo
	ti.SetIssuePresent(true)
	ti.SetIssueId(id)
	var gotTI TaskInfo
	if err := gotTI.DecodeExact(ti.MustAppend(nil)); err != nil || !gotTI.IssuePresent() || *gotTI.IssueId() != id {
		t.Errorf("TaskInfo round-trip: %v", err)
	}
	var ev TaskStatusEvent
	ev.SetIssuePresent(true)
	ev.SetIssueId(id)
	var gotEv TaskStatusEvent
	if err := gotEv.DecodeExact(ev.MustAppend(nil)); err != nil || !gotEv.IssuePresent() || *gotEv.IssueId() != id {
		t.Errorf("TaskStatusEvent round-trip: %v", err)
	}
}
