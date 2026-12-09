package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"path/filepath"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// A restarted runner comes back under a new identity; a read-only query about
// a task it ran is answered by the one connected runner with the same key,
// hostname and isolation (Registry.ReadRunner). These tests name the stale
// identity "old" and never register it: that is the state a restart leaves.

func testRunnerKey(t *testing.T) ed25519.PublicKey {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub
}

// addReadRunner registers a connected runner on host h under identity label.
func addReadRunner(t *testing.T, r *Registry, label string, h RunnerHost, port string) *fakeConn {
	t.Helper()
	c := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:" + port + "-1"), nextStreamID: 100}
	now := time.Now()
	if _, err := r.Add(&RunnerEntry{
		ID: tcid(label), Identity: testRunnerID(label), Hostname: h.Hostname, Key: h.Key, IsolatedState: h.IsolatedState,
		AllowedRoots: []string{"/r"}, MaxTasks: 4, ActiveTasks: map[string]struct{}{},
		ConnectedAt: now, LastTaskActivity: now, Conn: c, Transcripts: true, HostLogs: true,
	}); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestReadRunner(t *testing.T) {
	key, otherKey := testRunnerKey(t), testRunnerKey(t)
	host := RunnerHost{Key: key, Hostname: "box"}
	cases := []struct {
		name    string
		present []RunnerHost // connected runners besides the stale one
		asked   RunnerHost   // the host recorded for the stale identity
		want    ReadAnswer
		wantIdx int // which of present answers, for ReadOther
	}{
		{name: "one runner on the host answers", present: []RunnerHost{host}, asked: host, want: ReadOther},
		{name: "no runner connected", asked: host, want: ReadOffline},
		{name: "two runners on the host: none is asked", present: []RunnerHost{host, host}, asked: host, want: ReadAmbiguous},
		{name: "an isolated slot does not answer for a host-state task",
			present: []RunnerHost{{Key: key, Hostname: "box", IsolatedState: true}}, asked: host, want: ReadOffline},
		{name: "a host-state slot does not answer for an isolated task",
			present: []RunnerHost{host}, asked: RunnerHost{Key: key, Hostname: "box", IsolatedState: true}, want: ReadOffline},
		{name: "the isolated slot answers for an isolated task beside a host-state one",
			present: []RunnerHost{host, {Key: key, Hostname: "box", IsolatedState: true}},
			asked:   RunnerHost{Key: key, Hostname: "box", IsolatedState: true}, want: ReadOther, wantIdx: 1},
		{name: "another hostname does not answer", present: []RunnerHost{{Key: key, Hostname: "other"}}, asked: host, want: ReadOffline},
		{name: "another key does not answer", present: []RunnerHost{{Key: otherKey, Hostname: "box"}}, asked: host, want: ReadOffline},
		{name: "an unrecorded host matches nothing", present: []RunnerHost{host}, asked: RunnerHost{}, want: ReadOffline},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := NewRegistry()
			for i, h := range tc.present {
				addReadRunner(t, r, "new"+string(rune('a'+i)), h, "92"+string(rune('0'+i))+"0")
			}
			e, got := r.ReadRunner(testRunnerID("old"), tc.asked)
			if got != tc.want {
				t.Fatalf("answer %v, want %v", got, tc.want)
			}
			if got == ReadOther && e.Identity != testRunnerID("new"+string(rune('a'+tc.wantIdx))) {
				t.Fatalf("answered by %s, want the runner at index %d", e.Identity.Hex(), tc.wantIdx)
			}
			if got != ReadOther && got != ReadOwn && e.Conn != nil {
				t.Fatalf("answer %v came with a runner", got)
			}
		})
	}
}

// The named runner, when connected, answers even with others on its host.
func TestReadRunnerPrefersTheNamedRunner(t *testing.T) {
	host := RunnerHost{Key: testRunnerKey(t), Hostname: "box"}
	r := NewRegistry()
	addReadRunner(t, r, "own", host, "9300")
	addReadRunner(t, r, "peer", host, "9301")
	e, got := r.ReadRunner(testRunnerID("own"), host)
	if got != ReadOwn || e.Identity != testRunnerID("own") {
		t.Fatalf("got %v from %s, want the named runner", got, e.Identity.Hex())
	}
}

// readFixture: a task assigned to the stale identity "old" on host, with the
// given runners connected now.
type readFixture struct {
	h       *TaskHandler
	taskHex string
	tid     protocol.TaskID
	runners []*fakeConn
}

func newReadFixture(t *testing.T, recorded RunnerHost, present ...RunnerHost) *readFixture {
	t.Helper()
	h := newTestHandler(t)
	f := &readFixture{h: h}
	for i, rh := range present {
		f.runners = append(f.runners, addReadRunner(t, h.Registry, "new"+string(rune('a'+i)), rh, "94"+string(rune('0'+i))+"0"))
	}
	f.taskHex = h.Tasks.Create("/r", "p", protocol.TaskKind_Interactive, protocol.ClientKind_Cli,
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All}, "")
	h.Tasks.Assign(f.taskHex, testRunnerID("old"), recorded, "/r/.harness-worktrees/"+f.taskHex, nil, false)
	f.tid = hexToTaskID(t, f.taskHex)
	return f
}

func (f *readFixture) client() *fakeConn {
	return opFake(f.h, &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9500-1"), nextStreamID: 200})
}

// requestsTo is the runner requests of kind k each fake runner received.
func (f *readFixture) requestsTo(t *testing.T, k protocol.RunnerRequestType) []int {
	t.Helper()
	out := make([]int, len(f.runners))
	for i, c := range f.runners {
		for _, rr := range runnerRequests(t, c) {
			if rr.Kind == k {
				out[i]++
			}
		}
	}
	return out
}

func (f *readFixture) transcriptList(t *testing.T) *protocol.TranscriptResponse {
	t.Helper()
	conn := f.client()
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_TranscriptList, RequestId: 3}}
	req.SetTranscriptList(protocol.TranscriptListRequest{TaskId: f.tid})
	f.h.Handle(conn, encodeTaskControlRequest(t, req))
	r := lastTaskControlResponse(t, conn)
	tl := r.TranscriptList()
	if tl == nil {
		t.Fatalf("response kind %v, want transcript_list", r.Kind)
	}
	return tl
}

func TestTranscriptAfterRunnerRestart(t *testing.T) {
	host := RunnerHost{Key: testRunnerKey(t), Hostname: "box"}
	isolated := RunnerHost{Key: host.Key, Hostname: "box", IsolatedState: true}

	t.Run("match: the runner on the host answers, and the answer says so", func(t *testing.T) {
		f := newReadFixture(t, host, host)
		r := f.transcriptList(t)
		if r.Status != protocol.TranscriptStatus_Ok || !r.AnsweredBy.OtherRunner() {
			t.Fatalf("status %v other_runner=%t, want ok from another runner", r.Status, r.AnsweredBy.OtherRunner())
		}
		if got := f.requestsTo(t, protocol.RunnerRequestType_Transcript); got[0] != 1 {
			t.Fatalf("transcript requests per runner %v, want [1]", got)
		}
	})
	t.Run("none: runner_offline as before", func(t *testing.T) {
		f := newReadFixture(t, host)
		if r := f.transcriptList(t); r.Status != protocol.TranscriptStatus_RunnerOffline || r.AnsweredBy.OtherRunner() {
			t.Fatalf("status %v other_runner=%t, want runner_offline", r.Status, r.AnsweredBy.OtherRunner())
		}
	})
	t.Run("two: refused, and neither is asked", func(t *testing.T) {
		f := newReadFixture(t, host, host, host)
		if r := f.transcriptList(t); r.Status != protocol.TranscriptStatus_RunnerAmbiguous {
			t.Fatalf("status %v, want runner_ambiguous", r.Status)
		}
		if got := f.requestsTo(t, protocol.RunnerRequestType_Transcript); got[0]+got[1] != 0 {
			t.Fatalf("transcript requests per runner %v, want none", got)
		}
	})
	t.Run("sandbox differs: the isolated slot is not asked", func(t *testing.T) {
		f := newReadFixture(t, host, isolated)
		if r := f.transcriptList(t); r.Status != protocol.TranscriptStatus_RunnerOffline {
			t.Fatalf("status %v, want runner_offline", r.Status)
		}
		if got := f.requestsTo(t, protocol.RunnerRequestType_Transcript); got[0] != 0 {
			t.Fatalf("the isolated slot got %d transcript requests", got[0])
		}
	})
	t.Run("the task's own runner: no note", func(t *testing.T) {
		f := newReadFixture(t, host, host)
		f.h.Tasks.Assign(f.taskHex, testRunnerID("newa"), host, "", nil, false)
		if r := f.transcriptList(t); r.Status != protocol.TranscriptStatus_Ok || r.AnsweredBy.OtherRunner() {
			t.Fatalf("status %v other_runner=%t, want ok from the task's own runner", r.Status, r.AnsweredBy.OtherRunner())
		}
	})
}

// git reads a finished task's retained branch: the case the fallback exists for.
func TestGitQueryAfterRunnerRestart(t *testing.T) {
	host := RunnerHost{Key: testRunnerKey(t), Hostname: "box"}
	f := newReadFixture(t, host, host)
	f.h.Tasks.Finish(f.taskHex, 0, nil)
	req := protocol.GitQueryRequest{TaskId: f.tid, Kind: protocol.GitQueryKind_Log}
	resp := f.h.handleGitQuery(f.client(), admittedPermit(f.tid), &req)
	if resp.Status != protocol.GitQueryStatus_Ok || !resp.AnsweredBy.OtherRunner() {
		t.Fatalf("status %v other_runner=%t, want ok from another runner", resp.Status, resp.AnsweredBy.OtherRunner())
	}
	if got := f.requestsTo(t, protocol.RunnerRequestType_GitQuery); got[0] != 1 {
		t.Fatalf("git requests per runner %v, want [1]", got)
	}

	amb := newReadFixture(t, host, host, host)
	if resp := amb.h.handleGitQuery(amb.client(), admittedPermit(amb.tid), &protocol.GitQueryRequest{TaskId: amb.tid, Kind: protocol.GitQueryKind_Log}); resp.Status != protocol.GitQueryStatus_RunnerAmbiguous {
		t.Fatalf("two runners on the host: status %v, want runner_ambiguous", resp.Status)
	}
}

// Reading the worktree may go to the runner on the host; writing it never
// does — not even when that runner is the only one there.
func TestFileTransferFallsBackOnlyForReads(t *testing.T) {
	host := RunnerHost{Key: testRunnerKey(t), Hostname: "box"}
	for _, d := range []protocol.FileTransferDirection{protocol.FileTransferDirection_Pull, protocol.FileTransferDirection_DirPull} {
		f := newReadFixture(t, host, host)
		resp := f.h.handleOpenFileTransfer(f.client(), admittedPermit(f.tid), &protocol.OpenFileTransferRequest{TaskId: f.tid, Direction: d})
		if resp.Status != protocol.OpenFileTransferStatus_Ok || !resp.AnsweredBy.OtherRunner() {
			t.Fatalf("%v: status %v other_runner=%t, want ok from another runner", d, resp.Status, resp.AnsweredBy.OtherRunner())
		}
	}
	for _, d := range []protocol.FileTransferDirection{
		protocol.FileTransferDirection_Push, protocol.FileTransferDirection_Delete, protocol.FileTransferDirection_DirPush,
		protocol.FileTransferDirection_DirDelete, protocol.FileTransferDirection_Mkdir,
	} {
		f := newReadFixture(t, host, host)
		resp := f.h.handleOpenFileTransfer(f.client(), admittedPermit(f.tid), &protocol.OpenFileTransferRequest{TaskId: f.tid, Direction: d})
		if resp.Status != protocol.OpenFileTransferStatus_RunnerOffline {
			t.Fatalf("%v: status %v, want runner_offline (a write never goes to another runner)", d, resp.Status)
		}
		if got := f.requestsTo(t, protocol.RunnerRequestType_OpenFileTransfer); got[0] != 0 {
			t.Fatalf("%v reached the other runner", d)
		}
	}

	f := newReadFixture(t, host, host)
	lresp := f.h.handleListFiles(f.client(), admittedPermit(f.tid), &protocol.ListFilesRequest{TaskId: f.tid})
	if lresp.Status != protocol.ListFilesStatus_Ok || !lresp.AnsweredBy.OtherRunner() {
		t.Fatalf("ls: status %v other_runner=%t, want ok from another runner", lresp.Status, lresp.AnsweredBy.OtherRunner())
	}
}

// exec runs something: it stays on the task's runner.
func TestExecNeverFallsBack(t *testing.T) {
	host := RunnerHost{Key: testRunnerKey(t), Hostname: "box"}
	f := newReadFixture(t, host, host)
	var body protocol.ExecRunBody
	var a protocol.ExecArg
	a.SetArg([]byte("true"))
	body.Argv.Argv = []protocol.ExecArg{a}
	body.Argv.ArgvLen = 1
	resp := f.h.openExecRun(gate.TestPermit[gate.Condition](f.taskHex, 0), f.client(), &protocol.ExecRunRequest{TaskId: f.tid}, &body, nil)
	if resp.Status != protocol.ExecRunStatus_RunnerUnreachable {
		t.Fatalf("status %v, want runner_unreachable", resp.Status)
	}
	if got := len(runnerRequests(t, f.runners[0])); got != 0 {
		t.Fatalf("the other runner got %d requests", got)
	}
}

func TestHostLogAfterRunnerRestart(t *testing.T) {
	host := RunnerHost{Key: testRunnerKey(t), Hostname: "box"}
	h := newTestHandler(t)
	// The old process registered and left: the registry remembers its host.
	addReadRunner(t, h.Registry, "old", host, "9600")
	h.Registry.Remove(tcid("old"))
	nc := addReadRunner(t, h.Registry, "new", host, "9601")
	conn := opFake(h, &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9602-1"), nextStreamID: 200})
	resp := sendHostLogReq(t, h, conn, protocol.HostLogRequest{Target: protocol.HostLogTarget_Runner, RunnerId: testRunnerID("old")})
	hl := resp.HostLog()
	if hl == nil || hl.Status != protocol.HostLogStatus_Ok || !hl.AnsweredBy.OtherRunner() {
		t.Fatalf("response %+v, want ok from another runner", hl)
	}
	n := 0
	for _, rr := range runnerRequests(t, nc) {
		if rr.Kind == protocol.RunnerRequestType_HostLog {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("the runner on the host got %d host_log requests, want 1", n)
	}
	// A second runner on the host makes it ambiguous.
	addReadRunner(t, h.Registry, "new2", host, "9603")
	resp = sendHostLogReq(t, h, conn, protocol.HostLogRequest{Target: protocol.HostLogTarget_Runner, RunnerId: testRunnerID("old")})
	if hl := resp.HostLog(); hl == nil || hl.Status != protocol.HostLogStatus_RunnerAmbiguous {
		t.Fatalf("response %+v, want runner_ambiguous", hl)
	}
}

// After a server restart the registry remembers nothing; the task records
// where the stale identity ran.
func TestHostLogFindsTheHostFromATask(t *testing.T) {
	host := RunnerHost{Key: testRunnerKey(t), Hostname: "box"}
	f := newReadFixture(t, host, host)
	if _, ok := f.h.Registry.HostOf(testRunnerID("old")); ok {
		t.Fatal("fixture: the registry already knows the stale identity; the test proves nothing")
	}
	resp := sendHostLogReq(t, f.h, f.client(), protocol.HostLogRequest{Target: protocol.HostLogTarget_Runner, RunnerId: testRunnerID("old")})
	if hl := resp.HostLog(); hl == nil || hl.Status != protocol.HostLogStatus_Ok || !hl.AnsweredBy.OtherRunner() {
		t.Fatalf("response %+v, want ok from the runner on the task's recorded host", hl)
	}
}

// The host survives a server restart in the task_assigned record, and a
// resume (a new run, no runner yet) forgets it.
func TestAssignedHostReplaysFromWAL(t *testing.T) {
	host := RunnerHost{Key: testRunnerKey(t), Hostname: "box", IsolatedState: true}
	dir := t.TempDir()
	path := filepath.Join(dir, "tasks.wal")
	w, err := OpenWAL(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewTaskStore()
	s.SetWAL(w)
	id := s.Create("/r", "p", protocol.TaskKind_Interactive, protocol.ClientKind_Cli,
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All}, "")
	s.Assign(id, testRunnerID("old"), host, "/wt", nil, false)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	events, _, err := ReadWAL(path)
	if err != nil {
		t.Fatal(err)
	}
	re := NewTaskStore()
	re.ReplayEvents(events)
	got, ok := re.Get(id)
	if !ok {
		t.Fatal("task not replayed")
	}
	if !got.AssignedHost.Same(host) {
		t.Fatalf("replayed host %+v, want %+v", got.AssignedHost, host)
	}
}
