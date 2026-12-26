package server

// Characterization of the pre-P3 findings, not assertions of desired policy,
// except where a test says the finding is fixed: those assert the decided
// policy. When a policy is changed deliberately, update these observations
// with it.
import (
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/agentboard"
	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

func findingTask(t *testing.T, h *TaskHandler, parent protocol.TaskID, grant authority.Grant) string {
	t.Helper()
	return h.Tasks.Create("/repo", "private prompt", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Agent),
		parent, "", protocol.RunnerSelector{}, nil, grant, "")
}

func TestAuthzFindingF1ParentScopeIsDisclosed(t *testing.T) {
	h := newTestHandler(t)
	other := findingTask(t, h, protocol.TaskID{}, authority.Grant{})
	parent := findingTask(t, h, protocol.TaskID{}, authority.Grant{Scope: authority.Scope{IDs: []string{other}}})
	child := findingTask(t, h, hexToTaskID(t, parent), authority.Grant{})
	cid := bindPrincipal(t, h, child)
	c := &fakeConn{id: cid, nextSendStreamID: 10}
	if pOf(h, cid).Visible(other) {
		t.Fatal("fixture: unrelated task must be invisible")
	}
	row, ok := listRowAs(t, h, c, parent)
	if !ok || len(row.Prompt) != 0 || len(row.Scope.Ids) != 1 || row.Scope.Ids[0] != hexToTaskID(t, other) {
		t.Fatalf("parent row did not disclose its scope with a redacted prompt: %+v", row)
	}
}

// F2, fixed (operator, 2026-12-01): the list_conns snapshot shows a connection
// exactly when its principal task is in the caller's visible set — the set the
// conns.status stream filters by — in both directions.
func TestAuthzFindingF2ConnectionSnapshotFollowsVisibleSet(t *testing.T) {
	s := makeTestServer(t)
	h := s.taskHandler
	other := findingTask(t, h, protocol.TaskID{}, authority.Grant{})
	actor := findingTask(t, h, protocol.TaskID{}, authority.Grant{Scope: authority.Scope{IDs: []string{other}}})
	cid := bindPrincipal(t, h, actor)
	recordAgent(s, addActiveConn(s, "ws:127.0.0.1:9988-1", time.Now()).String(), hexToTaskID(t, other))
	if !pOf(h, cid).Visible(other) {
		t.Fatal("fixture: explicit ID must be visible")
	}
	got := listConnsAs(t, h, cid)
	if len(got) != 1 || got[0].PrincipalTask != hexToTaskID(t, other) {
		t.Fatalf("a visible explicit-ID task's connection is missing: %+v", got)
	}
	// The inverse: a descendant the scope no longer shows is not listed.
	child := findingTask(t, h, hexToTaskID(t, actor), authority.Grant{})
	recordAgent(s, addActiveConn(s, "ws:127.0.0.1:9988-2", time.Now()).String(), hexToTaskID(t, child))
	setScope(t, h, actor, authority.Scope{Base: protocol.ScopeBase_None})
	if pOf(h, cid).Visible(child) {
		t.Fatal("fixture: child must now be invisible")
	}
	if got := listConnsAs(t, h, cid); len(got) != 0 {
		t.Fatalf("a hidden descendant's connection is listed: %+v", got)
	}
}

// listConnsAs runs list_conns as cid's principal and decodes the snapshot.
func listConnsAs(t *testing.T, h *TaskHandler, cid objproto.ConnectionID) []protocol.ConnInfo {
	t.Helper()
	c := &fakeConn{id: cid, nextSendStreamID: 10}
	h.handleListConns(c, 1, pOf(h, cid))
	if len(c.sendStreams) != 1 {
		t.Fatalf("list_conns opened %d streams", len(c.sendStreams))
	}
	var body protocol.ConnListResultBody
	if err := body.DecodeExact(c.sendStreams[0].bytes); err != nil {
		t.Fatalf("decode ConnListResultBody: %v", err)
	}
	return body.Conns
}

// F3, fixed (operator, 2026-12-01): the resume target gate runs before the
// grant is computed from the target's record, so a target outside the resume
// scope answers resume_not_found whether or not it exists.
func TestAuthzFindingF3ResumeGateBeforeGrant(t *testing.T) {
	h := newTestHandler(t)
	actor := findingTask(t, h, protocol.TaskID{}, authority.Grant{
		Caps:  protocol.Capability_Resume | protocol.Capability_FileRead,
		Scope: authority.Scope{}, DelegateCaps: protocol.Capability_All,
		DelegateScope: authority.Scope{Base: protocol.ScopeBase_Global},
	})
	cid := bindPrincipal(t, h, actor)
	p := pOf(h, cid)
	// The requested scope names a visible task without file_read reach.
	// The resumed target is a separate, invisible task.
	other := findingTask(t, h, protocol.TaskID{}, authority.Grant{Caps: protocol.Capability_FileRead})
	viewOnly := findingTask(t, h, protocol.TaskID{}, authority.Grant{})
	h.Tasks.SetCaps(gate.TestPermit[gate.Regrant]("", 0), actor, GrantUpdate{Scope: true, To: authority.Grant{Scope: authority.Scope{VisIDs: []string{viewOnly}}}}, AuthorityWrite{})
	if p.Visible(other) {
		t.Fatal("fixture: resume target must be invisible")
	}
	var missing protocol.TaskID
	missing.Id[0] = 0xff
	var statuses []protocol.OpenInteractiveStatus
	for _, target := range []protocol.TaskID{hexToTaskID(t, other), missing} {
		r := protocol.OpenInteractiveRequest{Kind: protocol.TaskKind_Interactive, ResumeTaskId: target}
		r.SetDetached(true)
		r.SetInitialRows(0)
		r.SetInitialCols(0)
		r.SetScopePresent(true)
		r.Scope = (authority.Scope{IDs: []string{viewOnly}}).ToWire()
		conn := &fakeConn{id: cid}
		request := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_OpenInteractive}}
		request.SetOpenInteractive(r)
		h.Handle(conn, encodeTaskControlRequest(t, request))
		wire := lastTaskControlResponse(t, conn)
		resp := wire.OpenInteractive()
		if resp == nil {
			t.Fatalf("open rejected before target check: %+v", wire)
		}
		t.Logf("target_exists=%v status=%v error=%q", target != missing, resp.Status, resp.ErrorMsg)
		statuses = append(statuses, resp.Status)
	}
	if statuses[0] != protocol.OpenInteractiveStatus_ResumeNotFound || statuses[1] != protocol.OpenInteractiveStatus_ResumeNotFound {
		t.Fatalf("an unreachable target's existence decides the refusal: %v", statuses)
	}
}

// F4 is fixed (runner-view spec §5.3): the candidates of an ambiguous open
// name runners, so a caller without runner_view is told it cannot choose and
// nothing about them; a holder of the bit gets the picker as before.
func TestAuthzFindingF4CandidateMetadata(t *testing.T) {
	h := newTestHandler(t)
	actor := findingTask(t, h, protocol.TaskID{}, authority.Grant{Caps: protocol.Capability_Spawn})
	cid := bindPrincipal(t, h, actor)
	c := &fakeConn{id: cid, nextSendStreamID: 10}
	for _, name := range []string{"candidate-a", "candidate-b"} {
		h.Registry.Add(&RunnerEntry{ID: tcid(name), Identity: testRunnerID(name), Hostname: "private-host", AllowedRoots: []string{"/private/repo"}, MaxTasks: 4, ActiveTasks: map[string]struct{}{}, Conn: newOpenableConn(t)})
	}
	if _, ok := listRowAs(t, h, c, actor); !ok {
		t.Fatal("missing actor")
	}
	listed := decodeListBody(t, c.sendStreams[0].bytes)
	if len(listed.Runners) != 0 {
		t.Fatal("fixture: runners must be hidden")
	}
	open := func() (protocol.OpenInteractiveResponse, *protocol.RunnerCandidatesBody) {
		r := protocol.OpenInteractiveRequest{Kind: protocol.TaskKind_Interactive}
		r.SetRepoPath([]byte("/private/repo"))
		r.SetDetached(true)
		p := pOf(h, cid)
		return h.handleOpenInteractive(p, p.Held(), c, &r, protocol.CallerOf(protocol.CallerKind_Agent), "")
	}
	resp, body := open()
	if resp.Status != protocol.OpenInteractiveStatus_RunnerChoiceHidden || body != nil {
		t.Fatalf("without runner_view: %v body=%+v, want runner_choice_hidden and no body", resp.Status, body)
	}
	for _, leak := range []string{"private-host", "/private/repo", "candidate-a", "candidate-b", "127.0.0.1"} {
		if strings.Contains(string(resp.ErrorMsg), leak) {
			t.Errorf("runner_choice_hidden's message names %q: %s", leak, resp.ErrorMsg)
		}
	}

	h.Tasks.mu.Lock()
	h.Tasks.tasks[actor].Capabilities |= protocol.Capability_RunnerView
	h.Tasks.mu.Unlock()
	resp, body = open()
	if resp.Status != protocol.OpenInteractiveStatus_AmbiguousRunner || body == nil || len(body.Candidates) != 2 {
		t.Fatalf("with runner_view: %+v %+v", resp, body)
	}
	rc := body.Candidates[0]
	if string(rc.Hostname) != "private-host" || string(rc.MatchedRoot) != "/private/repo" || rc.RunnerId.Id == ([16]byte{}) {
		t.Fatalf("candidate metadata: %+v", rc)
	}
}

// F5 is fixed (runner-view spec D6): a wait reason is about runners, so a
// caller without runner_view gets none; a holder of the bit gets the reason.
func TestAuthzFindingF5WaitReasonWithoutRunnerList(t *testing.T) {
	f := newProgressFixture(t)
	f.h.Tasks.mu.Lock()
	e := f.h.Tasks.tasks[f.tHex]
	e.Status, e.RunMode = protocol.TaskStatus_Queued, protocol.RunMode_Background
	f.h.Tasks.mu.Unlock()
	row, ok := listRowAs(t, f.h, f.conn, f.tHex)
	if !ok || row.WaitReason != protocol.WaitReason_None {
		t.Fatalf("without runner_view: queued row wait reason = %v, want none", row.WaitReason)
	}
	b := decodeListBody(t, f.conn.sendStreams[len(f.conn.sendStreams)-1].bytes)
	if len(b.Runners) != 0 || !b.RunnersWithheld() {
		t.Fatalf("fixture: runner list should be withheld (%d runners, withheld=%v)", len(b.Runners), b.RunnersWithheld())
	}

	f.h.Tasks.mu.Lock()
	f.h.Tasks.tasks[f.tHex].Capabilities |= protocol.Capability_RunnerView
	f.h.Tasks.mu.Unlock()
	again := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9712-1"), nextSendStreamID: 10}
	f.h.recordIdentity(again.ConnectionID(), f.h.connGenOf(again.ConnectionID()), gate.TaskIdentity(hexToTaskID(t, f.tHex), [32]byte{}))
	row, ok = listRowAs(t, f.h, again, f.tHex)
	if !ok || row.WaitReason != protocol.WaitReason_NoCandidate {
		t.Fatalf("with runner_view: queued row wait reason = %v, want no_candidate", row.WaitReason)
	}
}

// F6, decided by D20: a notify watcher is checked again when it fires, so a
// revoked requester raises nothing; a requester whose connection closed with
// its grant unchanged still does.
func TestAuthzFindingF6NotifyDroppedAfterRevocation(t *testing.T) {
	f := newProgressFixture(t)
	actor := findingTask(t, f.h, protocol.TaskID{}, authority.Grant{Caps: protocol.Capability_Notify,
		Scope: authority.Scope{IDs: []string{f.tHex}}})
	cid := bindPrincipal(t, f.h, actor)
	c := &fakeConn{id: cid}
	var got []protocol.NotifyEvent
	f.h.OnNotify = func(_ string, ev protocol.NotifyEvent) protocol.NotifyEvent { got = append(got, ev); return ev }
	r := awaitProgressReply(t, c, armProgress(t, f.h, c, f.tHex, 0, protocol.AwaitSink_Notify, ""))
	if r.Status != protocol.AwaitProgressStatus_Armed {
		t.Fatalf("arm = %+v", r)
	}
	f.h.Tasks.SetCaps(gate.TestPermit[gate.Regrant]("", 0), actor,
		GrantUpdate{Caps: true, Scope: true, To: authority.Grant{Scope: authority.Scope{Base: protocol.ScopeBase_None}}}, AuthorityWrite{})
	if pOf(f.h, cid).Visible(f.tHex) || pOf(f.h, cid).Held().Has(protocol.Capability_Notify) {
		t.Fatal("fixture: authority not revoked")
	}
	f.set(t, "private progress after revocation", false)
	if len(got) != 0 {
		t.Fatalf("after revocation: got %d notifications, want none", len(got))
	}
	// Restore, arm again, then execute the real connection teardown hook.
	f.h.Tasks.SetCaps(gate.TestPermit[gate.Regrant]("", 0), actor, GrantUpdate{Caps: true, Scope: true, To: authority.Grant{Caps: protocol.Capability_Notify, Scope: authority.Scope{IDs: []string{f.tHex}}}}, AuthorityWrite{})
	baseline, _ := f.h.Tasks.Get(f.tHex)
	r = awaitProgressReply(t, c, armProgress(t, f.h, c, f.tHex, uint64(baseline.ProgressAt), protocol.AwaitSink_Notify, ""))
	if r.Status != protocol.AwaitProgressStatus_Armed {
		t.Fatalf("second arm = %+v", r)
	}
	f.h.ConnectionEnded(cid, f.h.connGenOf(cid))
	time.Sleep(time.Millisecond)
	f.set(t, "after requester disconnect", false)
	if len(got) != 1 {
		t.Fatalf("disconnected requester: got %d notifications, want 1", len(got))
	}
}

// F6, decided by D20: a board watcher is checked again when it fires, so a
// requester that no longer sees the target is not handed its progress.
func TestAuthzFindingF6BoardDroppedAfterVisibilityRevocation(t *testing.T) {
	f := newProgressFixture(t)
	f.h.Board = newTestBoard(t)
	f.h.Board.SetReach(storeReach{f.h.Tasks})
	actor := findingTask(t, f.h, protocol.TaskID{}, authority.Grant{Scope: authority.Scope{IDs: []string{f.tHex}}})
	cid := bindPrincipal(t, f.h, actor)
	c := &fakeConn{id: cid}
	tid := hexToTaskID(t, actor)
	state := f.h.Board.AttachTicketless(protocol.RunnerID{}, tid)
	f.h.BoardConnState = func(objproto.ConnectionID) *agentboard.ConnState { return state }
	topic := agentboard.SelfTopic(tid)
	r := awaitProgressReply(t, c, armProgress(t, f.h, c, f.tHex, 0, protocol.AwaitSink_Board, topic))
	if r.Status != protocol.AwaitProgressStatus_Armed {
		t.Fatalf("arm = %+v", r)
	}
	setScope(t, f.h, actor, authority.Scope{Base: protocol.ScopeBase_None})
	if pOf(f.h, cid).Visible(f.tHex) {
		t.Fatal("fixture: target must be invisible")
	}
	f.set(t, "private progress after narrowing", false)
	if msgs, _ := f.h.Board.ListRetained(topic); len(msgs) != 0 {
		t.Fatalf("progress reached the requester's topic after narrowing: %+v", msgs)
	}
}

func TestAuthzFindingF7ScheduleAttributionIsUnfiltered(t *testing.T) {
	e := newSchedEnv(t)
	actor := findingTask(t, e.h, protocol.TaskID{}, authority.Grant{})
	hidden := findingTask(t, e.h, protocol.TaskID{}, authority.Grant{})
	cid := bindPrincipal(t, e.h, actor)
	who := caller{Principal: pOf(e.h, cid), cid: cid}
	sc := Schedule{ID: "11111111111111111111111111111111", State: protocol.ScheduleTaskState_Bound, TaskID: actor, Creator: hidden, EditedBy: hidden,
		History: []HistoryEntry{{By: hidden}}}
	if err := e.store.Put(sc); err != nil {
		t.Fatal(err)
	}
	if who.Visible(hidden) {
		t.Fatal("fixture: attributed task must be invisible")
	}
	d, refusal := e.h.scheduleDetail(who, scheduleIDFromHex(sc.ID))
	if refusal != nil || d == nil {
		t.Fatalf("detail refused: %+v", refusal)
	}
	tid := hexToTaskID(t, hidden)
	if d.Creator != tid || d.EditedBy != tid || len(d.History) != 1 || d.History[0].By != tid {
		t.Fatalf("attribution was filtered: %+v", d)
	}
}

func TestAuthzFindingF8HiddenHoldersCounted(t *testing.T) {
	h := newTestHandler(t)
	actor := findingTask(t, h, protocol.TaskID{}, authority.Grant{Caps: protocol.Capability_ActionAdmin | protocol.Capability_ExecRun})
	cid := bindPrincipal(t, h, actor)
	who := caller{Principal: pOf(h, cid), cid: cid}
	action := [16]byte{9}
	hidden := findingTask(t, h, protocol.TaskID{}, authority.Grant{})
	h.Tasks.mu.Lock()
	h.Tasks.tasks[hidden].Scope.Overrides = []authority.ScopeOverride{{Caps: protocol.Capability_ExecRun, Cond: &authority.Condition{Kind: protocol.ConditionKind_ActionSet, Actions: [][16]byte{action}}}}
	h.Tasks.mu.Unlock()
	if who.Visible(hidden) {
		t.Fatal("fixture: holder must be hidden")
	}
	if n, self := h.actionEditRefusals(who, action); n != 1 || self {
		t.Fatalf("hidden holder count = %d, self = %v", n, self)
	}
}

func TestAuthzFindingF10ReachEndsAtCredentialExpiry(t *testing.T) {
	h := newTestHandler(t)
	_, pub := newCredentialKey(t)
	id, tid := issueCredential(t, h.Tasks, authority.Grant{Caps: protocol.Capability_BoardObserve}, pub, time.Now().Add(time.Hour))
	// Model the time after the expiry deadline but before its cleanup callback.
	h.Tasks.mu.Lock()
	h.Tasks.tasks[id].ExpiresAt = time.Now().Add(-time.Second)
	h.Tasks.mu.Unlock()
	if _, live := (gateFacts{h}).LiveRecord(tid, pub); live {
		t.Fatal("fixture: expired credential must not be live")
	}
	if !(storeReach{h.Tasks}).Lapsed(tid) {
		t.Fatal("board reach still treats an expired credential as able to act before its cleanup")
	}
}

func TestStoreReachLapsedOnlyForAnEndedCredential(t *testing.T) {
	h := newTestHandler(t)
	_, pub := newCredentialKey(t)
	_, live := issueCredential(t, h.Tasks, authority.Grant{Caps: protocol.Capability_BoardObserve}, pub, time.Now().Add(time.Hour))
	task := findingTask(t, h, protocol.TaskID{}, authority.Grant{})
	r := storeReach{h.Tasks}
	if r.Lapsed(live) {
		t.Error("a live credential reads as lapsed")
	}
	if r.Lapsed(taskIDFromHex(task)) {
		t.Error("a task that is not a credential reads as lapsed")
	}
	if r.Lapsed(protocol.TaskID{Id: [16]byte{0xee}}) {
		t.Error("a task missing from the store reads as lapsed")
	}
}

func TestAuthzFindingF11OperatorRequiresPSK(t *testing.T) {
	for _, valid := range []bool{false, true} {
		g := newPSKGate()
		g.operatorPSK = []byte("operator-only-secret")
		key := []byte("task-ticket-is-not-operator-secret")
		if valid {
			key = g.operatorPSK
		}
		req := buildOperatorReq(key, testTranscript)
		_, closed, accepted := g.Check(buildPskAuthData(t, req), testTranscript, func([]byte) {})
		if valid && (closed || accepted == nil) {
			t.Fatal("a valid operator was rejected")
		}
		if !valid && (!closed || accepted != nil) {
			t.Fatal("accepted without the operator PSK")
		}
	}
}

// Roles this gate does not serve are refused no_identity whatever they prove:
// data_plane is a runner's listener's, 2 is retired (it named every client and
// said which kind inside) and does not decode.
func TestRolesNotServedHereAreRefused(t *testing.T) {
	psk := []byte("operator-only-secret")
	binder, _ := connauth.ComputePSKBinder(psk, testTranscript)
	dp := &protocol.PskAuthRequest{Role: protocol.AuthRole_DataPlane}
	dp.SetBinder(binder)
	dp.SetDataPlaneInfo(protocol.DataPlaneInfo{})
	// binder_len, the binder, role 2, kind cli.
	old := append([]byte{byte(appwire.AppKind_PskAuth), 0, byte(len(binder))}, binder...)
	old = append(old, 2, 1)
	for name, data := range map[string][]byte{"data_plane": buildPskAuthData(t, dp), "retired role 2": old} {
		g := newPSKGate()
		g.operatorPSK = psk
		var sent []byte
		_, closed, accepted := g.Check(data, testTranscript, func(b []byte) { sent = append(sent, b...) })
		if !closed || accepted != nil || g.Authed() {
			t.Fatalf("%s: accepted", name)
		}
		if st := parsePskResponse(t, sent); st != protocol.PskAuthStatus_NoIdentity {
			t.Fatalf("%s: %v, want no_identity", name, st)
		}
	}
}

func TestAuthzFindingF12OperatorGrantStillRevocableByTarget(t *testing.T) {
	s := &Server{}
	s.rememberGrant("target", issuedGrant{grantID: [16]byte{1}, requester: "", issuedUnixMs: uint64(time.Now().UnixMilli())})
	if n := s.revokeDataPlaneForTask("different-task"); n != 0 {
		t.Fatalf("unrelated revoke = %d", n)
	}
	if n := s.revokeDataPlaneForTask("target"); n != 1 {
		t.Fatalf("target revoke = %d, want 1", n)
	}
}
