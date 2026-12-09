package server

import (
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	trsf "github.com/on-keyday/objtrsf/trsf"
)

// The caps-request verbs (docs/superpowers/specs/2026-12-10-caps-request-design.md)
// through Handle, as a client reaches them.

const capsReasonStream = 7

func newCapsReqEnv(t *testing.T) *issueEnv {
	t.Helper()
	e := newIssueEnv(t)
	e.h.CapsRequests = NewCapsRequestStore()
	return e
}

func capsReqSend(t *testing.T, e *issueEnv, conn *fakeConn, kind protocol.TaskControlKind, fill func(*protocol.TaskControlRequest), reason string) protocol.CapsRequestResponse {
	t.Helper()
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: kind, RequestId: 41}}
	fill(req)
	streams := map[trsf.StreamID]trsf.ReceiveStream{}
	if reason != "" {
		var b protocol.CapsRequestReason
		b.SetReason([]byte(reason))
		streams[capsReasonStream] = &fakeRecv{data: b.MustAppend(nil)}
	}
	before := len(conn.Sent())
	e.h.Handle(gcConn{fakeConn: conn, streams: streams}, encodeTaskControlRequest(t, req))
	deadline := time.Now().Add(3 * time.Second)
	for len(conn.Sent()) == before {
		if time.Now().After(deadline) {
			t.Fatalf("%v: no response", kind)
		}
		time.Sleep(time.Millisecond)
	}
	resp := lastTaskControlResponse(t, conn)
	var r *protocol.CapsRequestResponse
	switch resp.Kind {
	case protocol.TaskControlKind_CapsRequest:
		r = resp.CapsRequest()
	case protocol.TaskControlKind_CapsRequestList:
		r = resp.CapsRequestList()
	case protocol.TaskControlKind_CapsRequestDecide:
		r = resp.CapsRequestDecide()
	}
	if r == nil {
		t.Fatalf("%v: answered %v", kind, resp.Kind)
	}
	return *r
}

func capsReqFile(t *testing.T, e *issueEnv, conn *fakeConn, caps protocol.Capability, reason string) protocol.CapsRequestResponse {
	t.Helper()
	return capsReqSend(t, e, conn, protocol.TaskControlKind_CapsRequest, func(r *protocol.TaskControlRequest) {
		body := protocol.CapsRequestRequest{Caps: caps}
		if reason != "" {
			body.ReasonStreamId = capsReasonStream
		}
		r.SetCapsRequest(body)
	}, reason)
}

func capsReqList(t *testing.T, e *issueEnv, conn *fakeConn) []protocol.CapsRequestRow {
	t.Helper()
	r := capsReqSend(t, e, conn, protocol.TaskControlKind_CapsRequestList, func(r *protocol.TaskControlRequest) {
		r.SetCapsRequestList(protocol.CapsRequestListRequest{})
	}, "")
	if r.Status != protocol.CapsRequestStatus_Ok {
		t.Fatalf("list: %v %s", r.Status, r.Message)
	}
	var body protocol.CapsRequestListBody
	conn.streamBody(t, r.StreamId, &body)
	return body.Rows
}

func capsReqDecide(t *testing.T, e *issueEnv, conn *fakeConn, task string, caps protocol.Capability, approve bool) protocol.CapsRequestResponse {
	t.Helper()
	return capsReqSend(t, e, conn, protocol.TaskControlKind_CapsRequestDecide, func(r *protocol.TaskControlRequest) {
		d := protocol.CapsRequestDecideRequest{TaskId: taskIDFromHex(task), Caps: caps}
		d.SetApprove(approve)
		r.SetCapsRequestDecide(d)
	}, "")
}

func capsOf(t *testing.T, e *issueEnv, task string) protocol.Capability {
	t.Helper()
	te, ok := e.h.Tasks.Get(task)
	if !ok {
		t.Fatalf("no task %s", task)
	}
	return te.Capabilities
}

// D1, D5, D9: a task files with a reason, held bits are dropped, the operator
// approves with a caps set that adds exactly the bits and keeps the scope.
func TestCapsRequestFileListApprove(t *testing.T) {
	e := newCapsReqEnv(t)
	conn, id := e.agent(t, protocol.Capability_Spawn, "")
	r := capsReqFile(t, e, conn, protocol.Capability_FileRead|protocol.Capability_Notify|protocol.Capability_Spawn, "read the build log")
	if r.Status != protocol.CapsRequestStatus_Ok || r.Bits != protocol.Capability_FileRead|protocol.Capability_Notify {
		t.Fatalf("file: %v bits=%#x %s", r.Status, uint64(r.Bits), r.Message)
	}
	if !strings.Contains(string(r.Message), "already held: spawn") {
		t.Errorf("the held bit is not named: %q", r.Message)
	}
	rows := capsReqList(t, e, conn)
	if len(rows) != 2 || string(rows[0].Reason) != "read the build log" || !rows[0].FromRequest() || rows[0].FromDenial() {
		t.Fatalf("own list: %+v", rows)
	}

	before, _ := e.h.Tasks.Get(id)
	op := e.operator()
	d := capsReqDecide(t, e, op, id, 0, true)
	if d.Status != protocol.CapsRequestStatus_Ok || d.Bits != protocol.Capability_FileRead|protocol.Capability_Notify {
		t.Fatalf("approve: %v %#x %s", d.Status, uint64(d.Bits), d.Message)
	}
	want := protocol.Capability_Spawn | protocol.Capability_FileRead | protocol.Capability_Notify
	if got := capsOf(t, e, id); got != want || d.CapsAfter != want {
		t.Fatalf("caps after = %#x (answered %#x), want %#x", uint64(got), uint64(d.CapsAfter), uint64(want))
	}
	if after, _ := e.h.Tasks.Get(id); after.Scope.String() != before.Scope.String() {
		t.Fatalf("scope changed: %s -> %s", before.Scope, after.Scope)
	}
	for _, row := range capsReqList(t, e, op) {
		if row.EntryState != protocol.CapsRequestState_Approved {
			t.Errorf("row %+v not approved", row)
		}
	}
	if d := capsReqDecide(t, e, op, id, 0, true); d.Status != protocol.CapsRequestStatus_NothingPending {
		t.Fatalf("second approve: %v", d.Status)
	}
}

// D6: a rejection stays; asking again answers rejected and records nothing.
func TestCapsRequestRejectThenAskAgain(t *testing.T) {
	e := newCapsReqEnv(t)
	conn, id := e.agent(t, 0, "")
	capsReqFile(t, e, conn, protocol.Capability_Notify, "")
	op := e.operator()
	if d := capsReqDecide(t, e, op, id, 0, false); d.Status != protocol.CapsRequestStatus_Ok || d.Bits != protocol.Capability_Notify {
		t.Fatalf("reject: %v %#x", d.Status, uint64(d.Bits))
	}
	if r := capsReqFile(t, e, conn, protocol.Capability_Notify, "please"); r.Status != protocol.CapsRequestStatus_Rejected || r.Bits != 0 {
		t.Fatalf("ask again: %v %#x", r.Status, uint64(r.Bits))
	}
	if got := capsOf(t, e, id); got != 0 {
		t.Fatalf("a rejection granted %#x", uint64(got))
	}
	// approve --caps names a rejected bit and grants it.
	if d := capsReqDecide(t, e, op, id, protocol.Capability_Notify, true); d.Status != protocol.CapsRequestStatus_Ok {
		t.Fatalf("approve a rejected bit: %v %s", d.Status, d.Message)
	}
	if got := capsOf(t, e, id); got != protocol.Capability_Notify {
		t.Fatalf("caps = %#x", uint64(got))
	}
}

// D8: the operator cannot file; a task sees its own entries and its
// descendants', not a stranger's, and cannot decide a stranger's.
func TestCapsRequestWhoSeesAndDecides(t *testing.T) {
	e := newCapsReqEnv(t)
	op := e.operator()
	if r := capsReqFile(t, e, op, protocol.Capability_Notify, ""); r.Status != protocol.CapsRequestStatus_Operator {
		t.Fatalf("operator file: %v", r.Status)
	}
	parentConn, parent := e.agent(t, protocol.Capability_Resume|protocol.Capability_Spawn|protocol.Capability_Notify, "")
	childConn, child := e.agent(t, 0, parent)
	strangerConn, _ := e.agent(t, protocol.Capability_Resume, "")
	capsReqFile(t, e, childConn, protocol.Capability_Notify, "")

	if rows := capsReqList(t, e, parentConn); len(rows) != 1 {
		t.Fatalf("the parent sees %d rows, want its child's 1", len(rows))
	}
	if rows := capsReqList(t, e, strangerConn); len(rows) != 0 {
		t.Fatalf("a stranger sees %+v", rows)
	}
	if d := capsReqDecide(t, e, strangerConn, child, 0, true); d.Status != protocol.CapsRequestStatus_NoSuchTask {
		t.Fatalf("stranger decide: %v", d.Status)
	}
	if d := capsReqDecide(t, e, childConn, child, 0, true); d.Status != protocol.CapsRequestStatus_NoSuchTask {
		t.Fatalf("self decide: %v", d.Status)
	}
	if d := capsReqDecide(t, e, parentConn, child, 0, true); d.Status != protocol.CapsRequestStatus_Ok {
		t.Fatalf("parent approve: %v %s", d.Status, d.Message)
	}
	if got := capsOf(t, e, child); got != protocol.Capability_Notify {
		t.Fatalf("child caps = %#x", uint64(got))
	}
}

// D9: a regranter whose own grant does not cover the bit is refused before
// anything is written, and the entry stays pending -- the grant would
// otherwise clamp the bit away and the "approval" would add nothing.
func TestCapsRequestApprovalOutsideTheApproversBound(t *testing.T) {
	e := newCapsReqEnv(t)
	parentConn, parent := e.agent(t, protocol.Capability_Resume|protocol.Capability_Spawn, "")
	childConn, child := e.agent(t, 0, parent)
	capsReqFile(t, e, childConn, protocol.Capability_HostLog, "")
	d := capsReqDecide(t, e, parentConn, child, 0, true)
	if d.Status != protocol.CapsRequestStatus_SetCapsRefused || !strings.Contains(string(d.Message), "host_log") {
		t.Fatalf("approve outside the bound: %v %q", d.Status, d.Message)
	}
	if got := capsOf(t, e, child); got != 0 {
		t.Fatalf("child caps = %#x after a refused approval", uint64(got))
	}
	if e.h.CapsRequests.Pending(child) != protocol.Capability_HostLog {
		t.Fatal("the entry is no longer pending")
	}
}

// D10: a reason over the limit is refused, never cut.
func TestCapsRequestReasonTooLong(t *testing.T) {
	e := newCapsReqEnv(t)
	conn, id := e.agent(t, 0, "")
	r := capsReqFile(t, e, conn, protocol.Capability_Notify, strings.Repeat("x", protocol.CapsRequestReasonMax+1))
	if r.Status != protocol.CapsRequestStatus_BadReason {
		t.Fatalf("status %v", r.Status)
	}
	if e.h.CapsRequests.Pending(id) != 0 {
		t.Fatal("a refused request was recorded")
	}
}

// D14: a refusal the gate recorded carries the recorded bit; a repeat after
// a rejection carries none.
func TestPermissionDeniedCarriesRecordedCap(t *testing.T) {
	e := newCapsReqEnv(t)
	conn, id := e.agent(t, 0, "")
	notify := func() protocol.PermissionDeniedResponse {
		req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_HostLog, RequestId: 3}}
		req.SetHostLog(protocol.HostLogRequest{})
		e.h.Handle(conn, encodeTaskControlRequest(t, req))
		resp := lastTaskControlResponse(t, conn)
		if resp.Kind != protocol.TaskControlKind_PermissionDenied {
			t.Fatalf("kind %v", resp.Kind)
		}
		return *resp.PermissionDenied()
	}
	if pd := notify(); pd.RecordedCap != protocol.Capability_HostLog {
		t.Fatalf("recorded_cap = %#x", uint64(pd.RecordedCap))
	}
	e.h.CapsRequests.Decide(id, protocol.Capability_HostLog, CapsRequestRejected)
	if pd := notify(); pd.RecordedCap != 0 {
		t.Fatalf("after a rejection recorded_cap = %#x, want 0", uint64(pd.RecordedCap))
	}
}

func capsReqAct(t *testing.T, e *issueEnv, conn *fakeConn, task string, caps protocol.Capability, action protocol.CapsRequestAction) protocol.CapsRequestResponse {
	t.Helper()
	return capsReqSend(t, e, conn, protocol.TaskControlKind_CapsRequestDecide, func(r *protocol.TaskControlRequest) {
		d := protocol.CapsRequestDecideRequest{Caps: caps, Action: action}
		if task != "" {
			d.TaskId = taskIDFromHex(task)
		}
		r.SetCapsRequestDecide(d)
	}, "")
}

// withdraw: a task removes its own pending entry, never a rejected one; the
// operator has none to withdraw.
func TestCapsRequestWithdrawThroughTheHandler(t *testing.T) {
	e := newCapsReqEnv(t)
	conn, id := e.agent(t, 0, "")
	capsReqFile(t, e, conn, protocol.Capability_Notify|protocol.Capability_HostLog, "")
	e.h.CapsRequests.Decide(id, protocol.Capability_HostLog, CapsRequestRejected)
	if r := capsReqAct(t, e, conn, "", protocol.Capability_Notify, protocol.CapsRequestAction_Withdraw); r.Status != protocol.CapsRequestStatus_Ok || r.Bits != protocol.Capability_Notify {
		t.Fatalf("withdraw: %v %#x %s", r.Status, uint64(r.Bits), r.Message)
	}
	if r := capsReqAct(t, e, conn, "", protocol.Capability_HostLog, protocol.CapsRequestAction_Withdraw); r.Status != protocol.CapsRequestStatus_NothingToForget {
		t.Fatalf("withdraw of a rejected bit: %v", r.Status)
	}
	if capsEntry(t, e.h.CapsRequests, id, protocol.Capability_HostLog).State != CapsRequestRejected {
		t.Fatal("the rejection is gone")
	}
	if r := capsReqAct(t, e, e.operator(), id, 0, protocol.CapsRequestAction_Withdraw); r.Status != protocol.CapsRequestStatus_Operator {
		t.Fatalf("operator withdraw: %v", r.Status)
	}
}

// forget: approve's reach; any state; the next refusal asks again.
func TestCapsRequestForgetThroughTheHandler(t *testing.T) {
	e := newCapsReqEnv(t)
	parentConn, parent := e.agent(t, protocol.Capability_Resume|protocol.Capability_Spawn, "")
	childConn, child := e.agent(t, 0, parent)
	strangerConn, _ := e.agent(t, protocol.Capability_Resume, "")
	capsReqFile(t, e, childConn, protocol.Capability_Notify|protocol.Capability_Cancel, "")
	e.h.CapsRequests.Decide(child, protocol.Capability_Notify, CapsRequestRejected)

	if r := capsReqAct(t, e, strangerConn, child, 0, protocol.CapsRequestAction_Forget); r.Status != protocol.CapsRequestStatus_NoSuchTask {
		t.Fatalf("stranger forget: %v", r.Status)
	}
	if r := capsReqAct(t, e, childConn, child, 0, protocol.CapsRequestAction_Forget); r.Status != protocol.CapsRequestStatus_NoSuchTask {
		t.Fatalf("self forget: %v", r.Status)
	}
	if r := capsReqAct(t, e, parentConn, child, protocol.Capability_Notify, protocol.CapsRequestAction_Forget); r.Status != protocol.CapsRequestStatus_Ok || r.Bits != protocol.Capability_Notify {
		t.Fatalf("parent forget of the rejection: %v %#x %s", r.Status, uint64(r.Bits), r.Message)
	}
	if r := capsReqFile(t, e, childConn, protocol.Capability_Notify, ""); r.Status != protocol.CapsRequestStatus_Ok {
		t.Fatalf("after forget the request is recorded again: %v", r.Status)
	}
	if r := capsReqAct(t, e, e.operator(), child, 0, protocol.CapsRequestAction_Forget); r.Status != protocol.CapsRequestStatus_Ok || r.Bits != protocol.Capability_Notify|protocol.Capability_Cancel {
		t.Fatalf("operator forget of every entry: %v %#x", r.Status, uint64(r.Bits))
	}
	if r := capsReqAct(t, e, e.operator(), child, 0, protocol.CapsRequestAction_Forget); r.Status != protocol.CapsRequestStatus_NothingToForget {
		t.Fatalf("forget with nothing left: %v", r.Status)
	}
}
