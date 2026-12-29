package protocol

import "testing"

// Run mode, the end conditions, the size and the prompt stream id, together.
func TestOpenInteractiveRequestRunModeRoundTrip(t *testing.T) {
	oi := OpenInteractiveRequest{}
	oi.SetRepoPath([]byte("/r"))
	oi.Grant.PutMaxDescendants(SpawnLimit{})
	oi.SetRunModeSet(true)
	oi.SetBackground(true)
	oi.SetDetached(true)
	oi.Run.PutSize(40, 120)
	putConditions(&oi.Run, BackgroundConditions{DeadlineMs: 3600000, TurnEnd: TurnEndSignal_Lifecycle, QuietMs: 1, BlockedMs: 2, QueueTimeoutMs: 3})
	oi.SetPromptPresent(true)
	oi.SetPromptStreamId(7)

	var got OpenInteractiveRequest
	if err := got.DecodeExact(oi.MustAppend(nil)); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !got.RunModeSet() || !got.Background() || !got.Grant.MaxDescendantsPresent() || !got.Detached() {
		t.Fatalf("flags = run_mode_set %v background %v max_desc %v detached %v",
			got.RunModeSet(), got.Background(), got.Grant.MaxDescendantsPresent(), got.Detached())
	}
	if r, c := got.Run.InitialRows(), got.Run.InitialCols(); r == nil || c == nil || *r != 40 || *c != 120 {
		t.Fatalf("initial size = %v x %v", r, c)
	}
	run := &got.Run
	if !run.ConditionsNamed() || *run.DeadlineMs() != 3600000 || *run.TurnEnd() != TurnEndSignal_Lifecycle ||
		*run.QuietMs() != 1 || *run.BlockedMs() != 2 || *run.QueueTimeoutMs() != 3 {
		t.Fatalf("conditions = %+v", run)
	}
	if id := got.PromptStreamId(); !got.PromptPresent() || id == nil || *id != 7 {
		t.Fatalf("prompt stream id = %v", id)
	}
}

func TestOpenInteractiveRequestKindRoundTrip(t *testing.T) {
	for _, k := range []TaskKind{TaskKind_Interactive, TaskKind_Stream, TaskKind_Oneshot} {
		oi := OpenInteractiveRequest{}
		oi.Run.PutKind(k)
		oi.SetRepoPath([]byte("/r"))
		oi.Run.PutRecord(false)
		var got OpenInteractiveRequest
		if err := got.DecodeExact(oi.MustAppend(nil)); err != nil {
			t.Fatalf("kind %v decode: %v", k, err)
		}
		if *got.Run.Kind() != k {
			t.Fatalf("kind %v: got %v", k, *got.Run.Kind())
		}
		if !got.Run.RecordSet() {
			t.Fatalf("kind %v disturbed record_set", k)
		}
	}
}

func TestOpenExecRunnerRequestOldFlagsKeepTheirBits(t *testing.T) {
	enc := func(set func(*OpenExecRunnerRequest)) []byte {
		o := OpenExecRunnerRequest{}
		set(&o)
		return o.MustAppend(nil)
	}
	base := enc(func(*OpenExecRunnerRequest) {})
	es := enc(func(o *OpenExecRunnerRequest) { o.SetEventStream(true) })
	idx := -1
	for i := range base {
		if base[i] != es[i] {
			idx = i
			break
		}
	}
	if idx < 0 || es[idx] != 0x20 {
		t.Fatalf("event_stream byte %d = %#x, want 0x20", idx, es[idx])
	}
	if got := enc(func(o *OpenExecRunnerRequest) { o.SetPromptPresent(true); o.SetPromptStreamId(1) })[idx]; got != 0x10 {
		t.Fatalf("prompt_present flag byte %#x, want 0x10", got)
	}
}

func TestOpenExecRunnerRequestPromptStreamRoundTrip(t *testing.T) {
	oer := OpenExecRunnerRequest{StreamId: 3}
	oer.SetRepoPath([]byte("/r"))
	oer.SetEventStream(true)
	oer.SetPromptPresent(true)
	oer.SetPromptStreamId(9)
	var got OpenExecRunnerRequest
	if err := got.DecodeExact(oer.MustAppend(nil)); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if id := got.PromptStreamId(); !got.EventStream() || !got.PromptPresent() || id == nil || *id != 9 {
		t.Fatalf("got %+v", got)
	}

	body := PromptBody{}
	body.SetPrompt([]byte("triage new issues"))
	var gotBody PromptBody
	if err := gotBody.DecodeExact(body.MustAppend(nil)); err != nil || string(gotBody.Prompt) != "triage new issues" {
		t.Fatalf("PromptBody round trip = %q, %v", gotBody.Prompt, err)
	}
}

func TestSessionModeRoundTrip(t *testing.T) {
	req := TaskControlRequest{Header: TaskControlRequestHeader{Kind: TaskControlKind_SessionMode, RequestId: 4}}
	sm := SessionModeRequest{}
	sm.SetBackground(true)
	sm.SetConditionsPresent(true)
	sm.SetConditions(BackgroundConditions{DeadlineMs: 60000, TurnEnd: TurnEndSignal_Any})
	req.SetSessionMode(sm)
	var gotReq TaskControlRequest
	if err := gotReq.DecodeExact(req.MustAppend(nil)); err != nil {
		t.Fatalf("request decode: %v", err)
	}
	g := gotReq.SessionMode()
	if g == nil || !g.Background() || g.Conditions() == nil || g.Conditions().DeadlineMs != 60000 {
		t.Fatalf("request = %+v", g)
	}

	resp := TaskControlResponse{Kind: TaskControlKind_SessionMode, RequestId: 4}
	sr := SessionModeResponse{Status: SessionModeStatus_Queued}
	sr.SetErrorMsg([]byte("queued"))
	resp.SetSessionMode(sr)
	var gotResp TaskControlResponse
	if err := gotResp.DecodeExact(resp.MustAppend(nil)); err != nil {
		t.Fatalf("response decode: %v", err)
	}
	if r := gotResp.SessionMode(); r == nil || r.Status != SessionModeStatus_Queued || string(r.ErrorMsg) != "queued" {
		t.Fatalf("response = %+v", r)
	}
}

func TestTaskInfoRunFieldsRoundTrip(t *testing.T) {
	info := TaskInfo{
		RunMode: RunMode_Background, EndReason: EndReason_TurnDoneQuiet,
		DeadlineNs: 11, DeadlineRemainingMs: 13, QueueDeadlineNs: 12, WaitReason: WaitReason_AllBusy,
		Conditions: BackgroundConditions{DeadlineMs: 5},
	}
	info.CancelledBy.Id[0] = 0xab
	info.SetCancelledByHidden(true)
	info.SetAuthorityActorHidden(true)
	var got TaskInfo
	if err := got.DecodeExact(info.MustAppend(nil)); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.RunMode != RunMode_Background || got.EndReason != EndReason_TurnDoneQuiet || got.DeadlineNs != 11 ||
		got.QueueDeadlineNs != 12 || got.WaitReason != WaitReason_AllBusy || got.Conditions.DeadlineMs != 5 ||
		got.CancelledBy.Id[0] != 0xab || got.DeadlineRemainingMs != 13 || !got.CancelledByHidden() || !got.AuthorityActorHidden() {
		t.Fatalf("got %+v", got)
	}

	ev := TaskStatusEvent{RunMode: RunMode_Background, EndReason: EndReason_Deadline, DeadlineNs: 21, DeadlineRemainingMs: 22}
	var gotEv TaskStatusEvent
	if err := gotEv.DecodeExact(ev.MustAppend(nil)); err != nil || gotEv.RunMode != RunMode_Background || gotEv.EndReason != EndReason_Deadline ||
		gotEv.DeadlineNs != 21 || gotEv.DeadlineRemainingMs != 22 {
		t.Fatalf("event = %+v, %v", gotEv, err)
	}
}
