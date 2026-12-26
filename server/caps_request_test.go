package server

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

func capsReqStore() (*CapsRequestStore, *time.Time) {
	st := NewCapsRequestStore()
	now := time.Unix(1000, 0)
	st.now = func() time.Time { now = now.Add(time.Second); return now }
	return st, &now
}

func capsEntry(t *testing.T, st *CapsRequestStore, task string, bit protocol.Capability) CapsRequestEntry {
	t.Helper()
	for _, e := range st.List() {
		if e.Task == task && e.Bit == bit {
			return e
		}
	}
	t.Fatalf("no entry for %s %s; have %+v", task, authority.CapsLabel(bit), st.List())
	return CapsRequestEntry{}
}

// D5: one entry per (task, bit); a request and a refusal of the same bit merge.
func TestCapsRequestMergesPerBit(t *testing.T) {
	st, _ := capsReqStore()
	st.Note("a", protocol.Capability_FileRead, CapsRequestFromDenial, protocol.TaskControlKind_ListFiles, "", false)
	st.Note("a", protocol.Capability_FileRead, CapsRequestFromDenial, protocol.TaskControlKind_OpenFileTransfer, "", false)
	if got := st.Note("a", protocol.Capability_FileRead, CapsRequestFromRequest, 0, "read the logs", false); got != CapsNoteRecorded {
		t.Fatalf("outcome %d, want recorded", got)
	}
	if n := len(st.List()); n != 1 {
		t.Fatalf("%d entries, want 1", n)
	}
	e := capsEntry(t, st, "a", protocol.Capability_FileRead)
	if e.Count != 3 || e.Sources != CapsRequestFromDenial|CapsRequestFromRequest ||
		e.LastKind != protocol.TaskControlKind_OpenFileTransfer || e.Reason != "read the logs" || e.State != CapsRequestPending {
		t.Fatalf("entry %+v", e)
	}
}

// D6: a rejected entry stays rejected however often the task is refused again.
func TestCapsRequestRejectIsSticky(t *testing.T) {
	st, _ := capsReqStore()
	st.Note("a", protocol.Capability_Notify, CapsRequestFromDenial, protocol.TaskControlKind_Notify, "", false)
	if got := st.Decide("a", protocol.Capability_Notify, CapsRequestRejected); got != protocol.Capability_Notify {
		t.Fatalf("Decide changed %#x", uint64(got))
	}
	for i := 0; i < 5; i++ {
		if got := st.Note("a", protocol.Capability_Notify, CapsRequestFromDenial, protocol.TaskControlKind_Notify, "", false); got != CapsNoteRejected {
			t.Fatalf("outcome %d, want rejected", got)
		}
	}
	if e := capsEntry(t, st, "a", protocol.Capability_Notify); e.State != CapsRequestRejected || e.Count != 6 {
		t.Fatalf("entry %+v", e)
	}
	if st.Pending("a") != 0 {
		t.Fatal("a rejected entry reads pending")
	}
	// approve also takes a rejected entry.
	if got := st.Decide("a", protocol.Capability_Notify, CapsRequestApproved); got != protocol.Capability_Notify {
		t.Fatalf("approve of a rejected entry changed %#x", uint64(got))
	}
}

// D6: approved reopens only when the bit is no longer held.
func TestCapsRequestApprovedReopensWhenRemoved(t *testing.T) {
	st, _ := capsReqStore()
	st.Note("a", protocol.Capability_Cancel, CapsRequestFromDenial, protocol.TaskControlKind_Cancel, "", false)
	st.Held("a", protocol.Capability_Cancel|protocol.Capability_Spawn)
	if e := capsEntry(t, st, "a", protocol.Capability_Cancel); e.State != CapsRequestApproved {
		t.Fatalf("after the bit was granted: %+v", e)
	}
	if got := st.Note("a", protocol.Capability_Cancel, CapsRequestFromRequest, 0, "", true); got != CapsNoteApproved {
		t.Fatalf("held: outcome %d, want approved", got)
	}
	if got := st.Note("a", protocol.Capability_Cancel, CapsRequestFromDenial, protocol.TaskControlKind_Cancel, "", false); got != CapsNoteRecorded {
		t.Fatalf("removed: outcome %d, want recorded", got)
	}
	if st.Pending("a") != protocol.Capability_Cancel {
		t.Fatal("not pending after the bit was removed")
	}
}

// D7: the per-task bound, and the server-wide one evicting decided entries
// first and counting what it could not store.
func TestCapsRequestBounds(t *testing.T) {
	st, _ := capsReqStore()
	for i := 0; i < protocol.CapsRequestPendingPerTask; i++ {
		if got := st.Note("a", protocol.Capability(1)<<i, CapsRequestFromDenial, protocol.TaskControlKind_Cancel, "", false); got != CapsNoteRecorded {
			t.Fatalf("bit %d: outcome %d", i, got)
		}
	}
	if got := st.Note("a", protocol.Capability(1)<<protocol.CapsRequestPendingPerTask, CapsRequestFromDenial, protocol.TaskControlKind_Cancel, "", false); got != CapsNoteTooMany {
		t.Fatalf("past the per-task bound: outcome %d, want too_many", got)
	}
	if _, per := st.Dropped("a"); per != 1 {
		t.Fatalf("per-task dropped %d, want 1", per)
	}
	// A repeat of a pending pair is not a new entry and passes the bound.
	if got := st.Note("a", protocol.Capability(1), CapsRequestFromDenial, protocol.TaskControlKind_Cancel, "", false); got != CapsNoteRecorded {
		t.Fatalf("repeat: outcome %d", got)
	}

	st, _ = capsReqStore()
	task := func(i int) string { return string(rune('A'+i/26)) + string(rune('a'+i%26)) }
	for i := 0; i < protocol.CapsRequestMaxEntries; i++ {
		st.Note(task(i), protocol.Capability_Spawn, CapsRequestFromDenial, protocol.TaskControlKind_OpenInteractive, "", false)
	}
	if got := st.Note("z", protocol.Capability_Spawn, CapsRequestFromDenial, protocol.TaskControlKind_OpenInteractive, "", false); got != CapsNoteFull {
		t.Fatalf("full of pending: outcome %d, want full", got)
	}
	if srv, _ := st.Dropped(""); srv != 1 {
		t.Fatalf("server dropped %d, want 1", srv)
	}
	st.Decide(task(3), protocol.Capability_Spawn, CapsRequestRejected)
	st.Decide(task(7), protocol.Capability_Spawn, CapsRequestRejected)
	if got := st.Note("z", protocol.Capability_Spawn, CapsRequestFromDenial, protocol.TaskControlKind_OpenInteractive, "", false); got != CapsNoteRecorded {
		t.Fatalf("with a decided entry to evict: outcome %d", got)
	}
	if n := len(st.List()); n != protocol.CapsRequestMaxEntries {
		t.Fatalf("%d entries, want %d", n, protocol.CapsRequestMaxEntries)
	}
}

// D2/D3 through the gate's clause loop: an attach in view mode with no attach
// bit records exec_view -- not the reported mask, not exec_control (0x4,
// the mask's lowest bit). Through denyTaskControl, a reported mask records
// its weakest bit. The operator and a held bit record nothing.
func TestPermissionDeniedIsRecorded(t *testing.T) {
	h := newTestHandler(t)
	h.CapsRequests = NewCapsRequestStore()
	const targetHex = "ee000000000000000000000000000000"
	pidHex := h.Tasks.Create("repo", "p", protocol.TaskKind_Oneshot,
		protocol.CallerOf(protocol.CallerKind_Agent), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_BoardPeer, Scope: authority.Scope{Base: protocol.ScopeBase_Subtree, IDs: []string{targetHex}}},
		"")
	conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9703-1")}
	h.recordIdentity(conn.ConnectionID(), h.connGenOf(conn.ConnectionID()), gate.TaskIdentity(hexToTaskID(t, pidHex), [32]byte{}))

	var target protocol.TaskID
	target.Id[0] = 0xEE
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_AttachSession, RequestId: 1}}
	req.SetAttach(protocol.AttachSessionRequest{TaskId: target, Mode: protocol.AttachMode_View})
	h.Handle(conn, encodeTaskControlRequest(t, req))
	if resp := lastTaskControlResponse(t, conn); resp.Kind != protocol.TaskControlKind_PermissionDenied {
		t.Fatalf("kind %v, want permission_denied", resp.Kind)
	}
	e := capsEntry(t, h.CapsRequests, pidHex, protocol.Capability_ExecView)
	if e.Sources != CapsRequestFromDenial || e.LastKind != protocol.TaskControlKind_AttachSession {
		t.Fatalf("entry %+v", e)
	}

	h.denyTaskControl(conn, protocol.TaskControlKind_ScheduleRun, 2, protocol.Capability_Resume|protocol.Capability_ResumeExact)
	capsEntry(t, h.CapsRequests, pidHex, protocol.Capability_ResumeExact)

	// Held: board_peer refused on reach, which granting it would not change.
	h.denyTaskControl(conn, protocol.TaskControlKind_AgentSend, 3, protocol.Capability_BoardPeer)
	op := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9703-2")}
	h.recordIdentity(op.ConnectionID(), h.connGenOf(op.ConnectionID()), gate.OperatorIdentity())
	h.denyTaskControl(op, protocol.TaskControlKind_Notify, 4, protocol.Capability_Notify)
	if n := len(h.CapsRequests.List()); n != 2 {
		t.Fatalf("%d entries, want 2 (exec_view, resume_exact): %+v", n, h.CapsRequests.List())
	}
}

// D11: the file round-trips every field a reader sees, and an entry whose
// task is gone is dropped on the next read.
func TestCapsRequestFileRoundTripAndSweep(t *testing.T) {
	path := t.TempDir() + "/caps_requests.json"
	st, err := LoadCapsRequestStore(path)
	if err != nil {
		t.Fatal(err)
	}
	st.Note("a", protocol.Capability_ExecView, CapsRequestFromDenial, protocol.TaskControlKind_AttachSession, "", false)
	st.Note("a", protocol.Capability_ExecView, CapsRequestFromRequest, 0, "watch it", false)
	st.Note("b", protocol.Capability_Notify, CapsRequestFromRequest, 0, "", false)
	st.Decide("b", protocol.Capability_Notify, CapsRequestRejected)

	again, err := LoadCapsRequestStore(path)
	if err != nil {
		t.Fatal(err)
	}
	e := capsEntry(t, again, "a", protocol.Capability_ExecView)
	if e.State != CapsRequestPending || e.Count != 2 || e.Sources != CapsRequestFromDenial|CapsRequestFromRequest ||
		e.LastKind != protocol.TaskControlKind_AttachSession || e.Reason != "watch it" {
		t.Fatalf("reloaded %+v", e)
	}
	if capsEntry(t, again, "b", protocol.Capability_Notify).State != CapsRequestRejected {
		t.Fatal("the rejection did not survive the reload")
	}

	again.SetHooks(func(task string) bool { return task == "a" }, nil)
	if rows := again.List(); len(rows) != 1 || rows[0].Task != "a" {
		t.Fatalf("after b was pruned: %+v", rows)
	}
	third, err := LoadCapsRequestStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(third.List()); n != 1 {
		t.Fatalf("the sweep was not written: %d entries", n)
	}
}

// A file this server cannot read refuses to start rather than starting empty.
func TestCapsRequestFileRefusesWhatItCannotRead(t *testing.T) {
	for name, body := range map[string]string{
		"version": `{"version":2,"entries":[]}`,
		"bit":     `{"version":1,"entries":[{"task":"a","bit":"no_such_bit","state":"pending"}]}`,
		"state":   `{"version":1,"entries":[{"task":"a","bit":"notify","state":"maybe"}]}`,
		"kind":    `{"version":1,"entries":[{"task":"a","bit":"notify","state":"pending","last_kind":"Nope"}]}`,
	} {
		path := t.TempDir() + "/caps_requests.json"
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadCapsRequestStore(path); err == nil {
			t.Errorf("%s: loaded %s", name, body)
		}
	}
}

// D6/D11 as amended: a decided entry outlives its keep period only until the
// next read; past it, a refusal of the bit asks again even before a read.
func TestCapsRequestDecidedEntriesExpire(t *testing.T) {
	st, now := capsReqStore()
	st.Note("a", protocol.Capability_Notify, CapsRequestFromDenial, protocol.TaskControlKind_Notify, "", false)
	st.Note("a", protocol.Capability_Cancel, CapsRequestFromDenial, protocol.TaskControlKind_Cancel, "", false)
	st.Decide("a", protocol.Capability_Notify, CapsRequestRejected)
	st.Decide("a", protocol.Capability_Cancel, CapsRequestApproved)
	if e := capsEntry(t, st, "a", protocol.Capability_Notify); e.DecidedAt.IsZero() {
		t.Fatal("a rejection carries no decided time")
	}

	*now = now.Add(protocol.CapsRequestRejectedKeep - time.Hour)
	if n := len(st.List()); n != 2 {
		t.Fatalf("inside the keep period: %d entries, want 2", n)
	}
	*now = now.Add(2 * time.Hour)
	rows := st.List()
	if len(rows) != 1 || rows[0].Bit != protocol.Capability_Cancel {
		t.Fatalf("past the rejection's keep period: %+v, want only the approval", rows)
	}
	*now = now.Add(protocol.CapsRequestApprovedKeep)
	if n := len(st.List()); n != 0 {
		t.Fatalf("past the approval's keep period: %d entries", n)
	}

	// Expired but not yet read: the refusal still asks again.
	st.Note("b", protocol.Capability_Notify, CapsRequestFromDenial, protocol.TaskControlKind_Notify, "", false)
	st.Decide("b", protocol.Capability_Notify, CapsRequestRejected)
	*now = now.Add(protocol.CapsRequestRejectedKeep + time.Hour)
	if got := st.Note("b", protocol.Capability_Notify, CapsRequestFromDenial, protocol.TaskControlKind_Notify, "", false); got != CapsNoteRecorded {
		t.Fatalf("a refusal after the keep period: outcome %d, want recorded", got)
	}
	if e := capsEntry(t, st, "b", protocol.Capability_Notify); e.Count != 1 || !e.DecidedAt.IsZero() {
		t.Fatalf("not a fresh entry: %+v", e)
	}
}

// Withdraw takes only the task's own pending entries; Forget takes any state.
func TestCapsRequestWithdrawAndForget(t *testing.T) {
	st, _ := capsReqStore()
	st.Note("a", protocol.Capability_Notify, CapsRequestFromRequest, 0, "", false)
	st.Note("a", protocol.Capability_Cancel, CapsRequestFromRequest, 0, "", false)
	st.Note("b", protocol.Capability_Notify, CapsRequestFromRequest, 0, "", false)
	st.Decide("a", protocol.Capability_Cancel, CapsRequestRejected)
	if got := st.Withdraw("a", 0); got != protocol.Capability_Notify {
		t.Fatalf("withdraw: %#x, want notify only", uint64(got))
	}
	if got := st.Withdraw("a", protocol.Capability_Cancel); got != 0 {
		t.Fatalf("a rejected entry was withdrawn: %#x", uint64(got))
	}
	if capsEntry(t, st, "b", protocol.Capability_Notify).State != CapsRequestPending {
		t.Fatal("another task's entry was touched")
	}
	if got := st.Forget("a", 0); got != protocol.Capability_Cancel {
		t.Fatalf("forget: %#x, want cancel", uint64(got))
	}
	if got := st.Note("a", protocol.Capability_Cancel, CapsRequestFromDenial, protocol.TaskControlKind_Cancel, "", false); got != CapsNoteRecorded {
		t.Fatalf("after forget the refusal asks again: outcome %d", got)
	}
}

// decided_at round-trips the file; a file without it takes the last activity.
func TestCapsRequestDecidedAtInTheFile(t *testing.T) {
	path := t.TempDir() + "/caps_requests.json"
	st, err := LoadCapsRequestStore(path)
	if err != nil {
		t.Fatal(err)
	}
	st.Note("a", protocol.Capability_Notify, CapsRequestFromRequest, 0, "", false)
	st.Decide("a", protocol.Capability_Notify, CapsRequestRejected)
	at := capsEntry(t, st, "a", protocol.Capability_Notify).DecidedAt
	again, err := LoadCapsRequestStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := capsEntry(t, again, "a", protocol.Capability_Notify).DecidedAt; !got.Equal(at) {
		t.Fatalf("decided_at %v, want %v", got, at)
	}
	last := time.Now().Add(-time.Hour).UnixNano()
	legacy := fmt.Sprintf(`{"version":1,"entries":[{"task":"a","bit":"notify","state":"rejected","count":1,"first_at":%d,"last_at":%d}]}`, last, last)
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	old, err := LoadCapsRequestStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := capsEntry(t, old, "a", protocol.Capability_Notify).DecidedAt; got.UnixNano() != last {
		t.Fatalf("legacy decided_at %d, want last_at %d", got.UnixNano(), last)
	}
}
