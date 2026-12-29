package server

import (
	"encoding/hex"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// Oneshot is a live session kind: a foreground oneshot left Queued or Running
// on a crash fails with server_restart (like any foreground session), while a
// Held oneshot stays Held for re-adoption and a finished one stays Succeeded.
func TestReplayHandlesOneshotSessions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.log")
	w, err := OpenWAL(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewTaskStore()
	s.SetWAL(w)
	mk := func() string {
		id, err := s.CreateWithinLimits(gate.RecordOnBy(gate.TestPermit[gate.RecordOnClause]("", 0)), "/r", "p", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli),
			protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{}, "", RunSpec{})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	queued, held, running, done := mk(), mk(), mk(), mk()
	for _, id := range []string{held, running, done} {
		s.Assign(id, testRunnerID("R"), RunnerHost{}, "", nil, false)
	}
	if err := s.MarkHold(held, "aa", "bb", 0); err != nil {
		t.Fatal(err)
	}
	s.Finish(done, 0, nil)
	_ = w.Close()

	events, _, err := ReadWAL(path)
	if err != nil {
		t.Fatal(err)
	}
	r := NewTaskStore()
	r.ReplayEvents(events)
	for _, c := range []struct {
		id, name, msg string
		want          protocol.TaskStatus
	}{
		{queued, "queued", "server_restart", protocol.TaskStatus_Failed},
		{held, "held", "", protocol.TaskStatus_Held},
		{running, "running", "server_restart", protocol.TaskStatus_Failed},
		{done, "done", "", protocol.TaskStatus_Succeeded},
	} {
		e, _ := r.Get(c.id)
		if e.Status != c.want || string(e.ErrorMsg) != c.msg || e.Kind != protocol.TaskKind_Oneshot {
			t.Errorf("%s: %v %q kind %v, want %v %q oneshot", c.name, e.Status, e.ErrorMsg, e.Kind, c.want, c.msg)
		}
	}
}

// The retired kinds hold their ordinals and have no arm (F34). What an older
// client sends for one — a header plus the old body — does not decode, gets
// no answer, and creates nothing.
func TestRetiredKindsGetNoAnswer(t *testing.T) {
	for _, kind := range []protocol.TaskControlKind{
		protocol.TaskControlKind_RetiredSubmit,
		protocol.TaskControlKind_RetiredGetTaskLog,
		// client_hello: who a client is comes from its handshake and nothing else.
		protocol.TaskControlKind_RetiredClientHello,
	} {
		h := newTestHandler(t)
		conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9180-1"), nextStreamID: 100}
		hdr := protocol.TaskControlRequestHeader{Kind: kind, RequestId: 9}
		payload := append(hdr.MustAppend(nil), make([]byte, 16)...) // an old body: a task id or a repo path
		var req protocol.TaskControlRequest
		if err := req.DecodeExact(payload); err == nil {
			t.Errorf("%v: an old request decoded; the kind has an arm again", kind)
		}
		h.Handle(conn, payload)
		if n := len(conn.Sent()); n != 0 {
			t.Errorf("%v: %d messages sent, want none", kind, n)
		}
		if n := len(h.Tasks.List(0)); n != 0 {
			t.Errorf("%v: %d tasks created", kind, n)
		}
	}
}

// The seven kinds whose start parameters were laid out before GrantBlock and
// RunOptions, each as a complete request of the old layout: it does not decode,
// gets no answer and writes nothing, also when a task it names exists.
func TestOldStartRequestsGetNoAnswer(t *testing.T) {
	const idInBytes = "0102030405060708090a0b0c0d0e0f10" // the task, schedule or issue they name
	for kind, old := range map[protocol.TaskControlKind]string{
		protocol.TaskControlKind_RetiredOpenInteractive: "050000000900022f720000000001ffffffffffff02000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000028007801",
		protocol.TaskControlKind_RetiredScheduleCreate:  "5000000009a10004000009302039202a202a202a00022f720001ffffffffffff000000000036ee800000000000000000",
		protocol.TaskControlKind_RetiredScheduleEdit:    "51000000090102030405060708090a0b0c0d0e0f10a10004000009302039202a202a202a00022f720001ffffffffffff000000000036ee800000000000000000",
		protocol.TaskControlKind_RetiredIssueDecide:     "60000000090102030405060708090a0b0c0d0e0f109000000001ffffffffffff000000000000000000000000000000000000",
		protocol.TaskControlKind_RetiredSetCaps:         "19000000090102030405060708090a0b0c0d0e0f100001ffffffffffff0000000000000000800000000000000000000000000000000000000000000000000000000000000000",
		protocol.TaskControlKind_RetiredCredentialIssue: "56000000090100000000000000000000000000000000000000000000000000000000000000000000000036ee80000001ffffffffffff00000000000000000000000000000000000000000000000000000000000000000000000000000000",
		protocol.TaskControlKind_RetiredCredentialRekey: "57000000090102030405060708090a0b0c0d0e0f100100000000000000000000000000000000000000000000000000000000000000000000000036ee80800001ffffffffffff000000000000000000000000000000000000000000000000000000000000000000000000000000",
	} {
		h := newTestHandler(t)
		conn := gcOpConn(h, 9181)
		target := h.Tasks.Create("/r", "p", protocol.TaskKind_Interactive, protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "",
			protocol.RunnerSelector{}, nil, authority.Grant{}, "")
		payload, err := hex.DecodeString(strings.ReplaceAll(old, idInBytes, target))
		if err != nil {
			t.Fatal(err)
		}
		if payload[0] != byte(kind) {
			t.Fatalf("%v: the bytes are of kind %d", kind, payload[0])
		}
		before, _ := h.Tasks.Get(target)
		var req protocol.TaskControlRequest
		if err := req.DecodeExact(payload); err == nil {
			t.Errorf("%v: an old request decoded", kind)
		}
		h.Handle(conn, payload)
		if n := len(conn.Sent()); n != 0 {
			t.Errorf("%v: %d messages sent, want none", kind, n)
		}
		after, _ := h.Tasks.Get(target)
		if n := len(h.Tasks.List(0)); n != 1 || !reflect.DeepEqual(before, after) {
			t.Errorf("%v: %d tasks, the named one %+v, want it alone and unchanged", kind, n, after)
		}
	}
}
