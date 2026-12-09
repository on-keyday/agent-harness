package protocol

import (
	"strings"
	"testing"
)

func TestCapsRequestWireRoundTrip(t *testing.T) {
	var task TaskID
	copy(task.Id[:], "0123456789abcdef")

	req := TaskControlRequest{Header: TaskControlRequestHeader{Kind: TaskControlKind_CapsRequest, RequestId: 4}}
	req.SetCapsRequest(CapsRequestRequest{Caps: Capability_FileRead | Capability_Notify, ReasonStreamId: 9})
	var outReq TaskControlRequest
	if err := outReq.DecodeExact(req.MustAppend(nil)); err != nil {
		t.Fatal(err)
	}
	if b := outReq.CapsRequest(); b == nil || b.Caps != Capability_FileRead|Capability_Notify || b.ReasonStreamId != 9 {
		t.Fatalf("caps_request round-trip = %+v", outReq)
	}

	var d CapsRequestDecideRequest
	d.TaskId = task
	d.Caps = Capability_ExecView
	d.SetApprove(true)
	var outD CapsRequestDecideRequest
	if err := outD.DecodeExact(d.MustAppend(nil)); err != nil || outD.TaskId != task || !outD.Approve() || outD.Caps != Capability_ExecView {
		t.Fatalf("decide round-trip = %+v, %v", outD, err)
	}

	row := CapsRequestRow{TaskId: task, Bit: Capability_ExecView, EntryState: CapsRequestState_Rejected,
		Count: 3, FirstAt: 1, LastAt: 2, LastKind: TaskControlKind_AttachSession, TaskDropped: 1}
	row.SetFromDenial(true)
	row.SetReason([]byte("watch the worker"))
	body := CapsRequestListBody{Dropped: 5, Rows: []CapsRequestRow{row}}
	body.RowsLen = 1
	var outB CapsRequestListBody
	if err := outB.DecodeExact(body.MustAppend(nil)); err != nil {
		t.Fatal(err)
	}
	if outB.Dropped != 5 || len(outB.Rows) != 1 || !outB.Rows[0].FromDenial() || outB.Rows[0].FromRequest() ||
		string(outB.Rows[0].Reason) != "watch the worker" || outB.Rows[0].EntryState != CapsRequestState_Rejected {
		t.Fatalf("list body round-trip = %+v", outB)
	}

	resp := TaskControlResponse{Kind: TaskControlKind_PermissionDenied, RequestId: 1}
	resp.SetPermissionDenied(PermissionDeniedResponse{RequestedKind: TaskControlKind_AttachSession,
		RequiredCap: Capability_ExecView | Capability_ExecControl, RecordedCap: Capability_ExecView})
	var outR TaskControlResponse
	if err := outR.DecodeExact(resp.MustAppend(nil)); err != nil || outR.PermissionDenied().RecordedCap != Capability_ExecView {
		t.Fatalf("permission_denied round-trip = %+v, %v", outR, err)
	}
}

func TestCapsRequestReasonLimit(t *testing.T) {
	if st, _ := CheckCapsRequestReason([]byte(strings.Repeat("あ", CapsRequestReasonMax))); st != CapsRequestStatus_Ok {
		t.Fatalf("at the limit: %v", st)
	}
	if st, n := CheckCapsRequestReason([]byte(strings.Repeat("a", CapsRequestReasonMax+1))); st != CapsRequestStatus_BadReason || n != CapsRequestReasonMax+1 {
		t.Fatalf("over: %v %d", st, n)
	}
	if st, _ := CheckCapsRequestReason([]byte{0xff}); st != CapsRequestStatus_BadReason {
		t.Fatalf("not utf-8: %v", st)
	}
	// Four UTF-8 bytes a code point fit the u16 length.
	if CapsRequestReasonMax*4 > 0xffff {
		t.Fatal("reason limit does not fit u16")
	}
}

// The appended action and decided_at round-trip, and the zero action is
// decide, so a request built without naming one keeps today's meaning.
func TestCapsRequestActionAndDecidedAtRoundTrip(t *testing.T) {
	var zero CapsRequestDecideRequest
	if zero.Action != CapsRequestAction_Decide {
		t.Fatalf("zero action = %v, want decide", zero.Action)
	}
	for _, a := range []CapsRequestAction{CapsRequestAction_Decide, CapsRequestAction_Withdraw, CapsRequestAction_Forget} {
		in := CapsRequestDecideRequest{Caps: Capability_Notify, Action: a}
		var out CapsRequestDecideRequest
		if err := out.DecodeExact(in.MustAppend(nil)); err != nil || out.Action != a || out.Caps != Capability_Notify {
			t.Fatalf("%v: round-trip = %+v, %v", a, out, err)
		}
	}
	row := CapsRequestRow{Bit: Capability_Notify, EntryState: CapsRequestState_Rejected, DecidedAt: 42}
	var out CapsRequestRow
	if err := out.DecodeExact(row.MustAppend(nil)); err != nil || out.DecidedAt != 42 {
		t.Fatalf("row round-trip = %+v, %v", out, err)
	}
}
