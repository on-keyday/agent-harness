package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/trsf"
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
	h          *TaskHandler
	taskHex    string
	tid        protocol.TaskID
	runners    []*fakeConn
	lastClient *fakeConn
}

func newReadFixture(t *testing.T, recorded RunnerHost, present ...RunnerHost) *readFixture {
	t.Helper()
	h := newTestHandler(t)
	f := &readFixture{h: h}
	for i, rh := range present {
		f.runners = append(f.runners, addReadRunner(t, h.Registry, "new"+string(rune('a'+i)), rh, "94"+string(rune('0'+i))+"0"))
	}
	f.taskHex = h.Tasks.Create("/r", "p", protocol.TaskKind_Interactive, protocol.OperatorOn(protocol.ClientSurface_Cli),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All}, "")
	h.Tasks.Assign(f.taskHex, testRunnerID("old"), recorded, "/r/.harness-worktrees/"+f.taskHex, nil, false)
	f.tid = hexToTaskID(t, f.taskHex)
	return f
}

func (f *readFixture) client() *fakeConn {
	f.lastClient = opFake(f.h, &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9500-1"), nextStreamID: 200})
	return f.lastClient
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
	t.Run("two: both are asked, and the answer names both", func(t *testing.T) {
		f := newReadFixture(t, host, host, host)
		r := f.transcriptList(t)
		if r.Status != protocol.TranscriptStatus_Ok || !r.AnsweredBy.OtherRunner() || len(r.AnsweredBy.Asked) != 2 {
			t.Fatalf("status %v other_runner=%t asked=%d, want ok asking both", r.Status, r.AnsweredBy.OtherRunner(), len(r.AnsweredBy.Asked))
		}
		f.waitFanout(t)
		if got := f.requestsTo(t, protocol.RunnerRequestType_Transcript); got[0] != 1 || got[1] != 1 {
			t.Fatalf("transcript requests per runner %v, want [1 1]", got)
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
	id := s.Create("/r", "p", protocol.TaskKind_Interactive, protocol.OperatorOn(protocol.ClientSurface_Cli),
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

// waitFanout waits for the merged answer on the fixture's last client stream
// to be written and closed (transcriptFanout runs on its own goroutine).
func (f *readFixture) waitFanout(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if f.lastClient != nil && len(f.lastClient.bidiStreams) > 0 && f.lastClient.bidiStreams[0].closed.Load() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the merged answer was never closed")
}

// addRootRunner registers a connected runner on host h serving roots, each
// with the mode modes gives it (nil = a runner from before per-root modes),
// offering profiles (nil = none advertised).
func addRootRunner(t *testing.T, r *Registry, label string, h RunnerHost, port string, roots []string, modes []protocol.TaskWorkMode, profiles []string) *fakeConn {
	t.Helper()
	c := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:" + port + "-1"), nextStreamID: 100}
	now := time.Now()
	if _, err := r.Add(&RunnerEntry{
		ID: tcid(label), Identity: testRunnerID(label), Hostname: h.Hostname, Key: h.Key, IsolatedState: h.IsolatedState,
		AllowedRoots: roots, RootModes: modes, AgentProfiles: profiles, AgentBin: "claude", MaxTasks: 4, ActiveTasks: map[string]struct{}{},
		ConnectedAt: now, LastTaskActivity: now, Conn: c, Transcripts: true, HostLogs: true,
	}); err != nil {
		t.Fatal(err)
	}
	return c
}

// Where a read goes once the task's runner is gone: where an unflagged resume
// would place the task (pillar B spec, Amendment 2).
func TestReadCandidates(t *testing.T) {
	host := RunnerHost{Key: testRunnerKey(t), Hostname: "box"}
	other := RunnerHost{Key: testRunnerKey(t), Hostname: "elsewhere"}
	isolated := RunnerHost{Key: host.Key, Hostname: "box", IsolatedState: true}
	wt := []protocol.TaskWorkMode{workMode(false, true)}
	type runner struct {
		h        RunnerHost
		roots    []string
		profiles []string
	}
	cases := []struct {
		name     string
		present  []runner
		profile  string     // the task's recorded profile
		recorded RunnerHost // the task's AssignedHost
		want     int
	}{
		{name: "a runner serving the repo", present: []runner{{h: host, roots: []string{"/r"}}}, want: 1},
		{name: "runners on any host serving the repo", present: []runner{{h: host, roots: []string{"/r"}}, {h: other, roots: []string{"/r"}}}, want: 2},
		{name: "a runner serving another repo", present: []runner{{h: host, roots: []string{"/other"}}}, want: 0},
		{name: "a root above the repo is not the repo", present: []runner{{h: host, roots: []string{"/"}}}, want: 0},
		{name: "the task's profile is offered", present: []runner{{h: host, roots: []string{"/r"}, profiles: []string{"claude", "codex"}}}, profile: "codex", want: 1},
		{name: "the task's profile is not offered", present: []runner{{h: host, roots: []string{"/r"}, profiles: []string{"claude"}}}, profile: "codex", want: 0},
		{name: "unrecorded isolation reads as host-state: an isolated slot is not asked", present: []runner{{h: isolated, roots: []string{"/r"}}}, want: 0},
		{name: "a recorded isolated task asks the isolated slot only",
			present: []runner{{h: host, roots: []string{"/r"}}, {h: isolated, roots: []string{"/r"}}}, recorded: isolated, want: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := NewRegistry()
			for i, p := range tc.present {
				addRootRunner(t, r, "new"+string(rune('a'+i)), p.h, "93"+string(rune('0'+i))+"0", p.roots, wt, p.profiles)
			}
			got := r.ReadCandidates(TaskEntry{ID: "00112233445566778899aabbccddeeff", RepoPath: "/r", AgentProfile: tc.profile, AssignedHost: tc.recorded})
			if len(got) != tc.want {
				t.Fatalf("%d candidates, want %d", len(got), tc.want)
			}
		})
	}
	t.Run("a runner bound to other tasks is not asked", func(t *testing.T) {
		r := NewRegistry()
		addRootRunner(t, r, "newa", host, "9390", []string{"/r"}, wt, nil)
		e, _ := r.GetByIdentity(testRunnerID("newa"))
		e.Bound = map[string]struct{}{"ff": {}}
		if _, err := r.Add(&e); err != nil {
			t.Fatal(err)
		}
		if got := r.ReadCandidates(TaskEntry{ID: "00112233445566778899aabbccddeeff", RepoPath: "/r"}); len(got) != 0 {
			t.Fatalf("%d candidates, want none", len(got))
		}
	})
}

// newUnrecordedFixture is newReadFixture for a task assigned before
// AssignedHost existed: the stale identity "old" ran it and nothing records
// its host.
func newUnrecordedFixture(t *testing.T, worktreeDir func(taskHex string) string, present ...RunnerHost) *readFixture {
	t.Helper()
	h := newTestHandler(t)
	f := &readFixture{h: h}
	for i, rh := range present {
		f.runners = append(f.runners, addRootRunner(t, h.Registry, "new"+string(rune('a'+i)), rh, "95"+string(rune('0'+i))+"0",
			[]string{"/r"}, []protocol.TaskWorkMode{workMode(false, true)}, nil))
	}
	f.taskHex = h.Tasks.Create("/r", "p", protocol.TaskKind_Interactive, protocol.OperatorOn(protocol.ClientSurface_Cli),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All}, "")
	h.Tasks.Assign(f.taskHex, testRunnerID("old"), RunnerHost{}, worktreeDir(f.taskHex), nil, false)
	f.tid = hexToTaskID(t, f.taskHex)
	return f
}

func inWorktree(id string) string { return "/r/.harness-worktrees/" + id }
func inRepo(string) string        { return "/r" }

func TestReadsForATaskWithNoRecordedHost(t *testing.T) {
	host := RunnerHost{Key: testRunnerKey(t), Hostname: "box"}
	other := RunnerHost{Key: testRunnerKey(t), Hostname: "elsewhere"}

	t.Run("transcripts: answered by the one candidate, which the answer names", func(t *testing.T) {
		f := newUnrecordedFixture(t, inWorktree, host)
		r := f.transcriptList(t)
		if r.Status != protocol.TranscriptStatus_Ok || !r.AnsweredBy.OtherRunner() || len(r.AnsweredBy.Asked) != 1 || r.AnsweredBy.Asked[0] != testRunnerID("newa") {
			t.Fatalf("status %v other_runner=%t asked=%v, want ok from newa", r.Status, r.AnsweredBy.OtherRunner(), r.AnsweredBy.Asked)
		}
		if got := f.requestsTo(t, protocol.RunnerRequestType_Transcript); got[0] != 1 {
			t.Fatalf("transcript requests per runner %v, want [1]", got)
		}
	})
	t.Run("git on the retained branch: answered by the one candidate", func(t *testing.T) {
		f := newUnrecordedFixture(t, inWorktree, host)
		f.h.Tasks.Finish(f.taskHex, 0, nil)
		resp := f.h.handleGitQuery(f.client(), admittedPermit(f.tid), &protocol.GitQueryRequest{TaskId: f.tid, Kind: protocol.GitQueryKind_Log})
		if resp.Status != protocol.GitQueryStatus_Ok || len(resp.AnsweredBy.Asked) != 1 {
			t.Fatalf("status %v asked=%v, want ok from one runner", resp.Status, resp.AnsweredBy.Asked)
		}
	})
	t.Run("git with two candidates: runner_ambiguous, nothing to merge", func(t *testing.T) {
		f := newUnrecordedFixture(t, inWorktree, host, other)
		resp := f.h.handleGitQuery(f.client(), admittedPermit(f.tid), &protocol.GitQueryRequest{TaskId: f.tid, Kind: protocol.GitQueryKind_Log})
		if resp.Status != protocol.GitQueryStatus_RunnerAmbiguous {
			t.Fatalf("status %v, want runner_ambiguous", resp.Status)
		}
	})
	t.Run("a worktree task with candidates on two hosts: both asked", func(t *testing.T) {
		f := newUnrecordedFixture(t, inWorktree, host, other)
		r := f.transcriptList(t)
		if r.Status != protocol.TranscriptStatus_Ok || len(r.AnsweredBy.Asked) != 2 {
			t.Fatalf("status %v asked=%d, want ok asking both", r.Status, len(r.AnsweredBy.Asked))
		}
		f.waitFanout(t)
	})
	// Operator, 2026-12-11: the repo itself holds each host's own sessions,
	// which a runner on another host would return as the task's.
	t.Run("a no-worktree task with candidates on two hosts: runner_ambiguous, none asked", func(t *testing.T) {
		f := newUnrecordedFixture(t, inRepo, host, other)
		if r := f.transcriptList(t); r.Status != protocol.TranscriptStatus_RunnerAmbiguous || len(r.AnsweredBy.Asked) != 0 {
			t.Fatalf("status %v asked=%d, want runner_ambiguous naming none", r.Status, len(r.AnsweredBy.Asked))
		}
		if got := f.requestsTo(t, protocol.RunnerRequestType_Transcript); got[0]+got[1] != 0 {
			t.Fatalf("transcript requests per runner %v, want none", got)
		}
	})
	t.Run("a no-worktree task with two candidates on one host: both asked", func(t *testing.T) {
		f := newUnrecordedFixture(t, inRepo, host, host)
		if r := f.transcriptList(t); r.Status != protocol.TranscriptStatus_Ok || len(r.AnsweredBy.Asked) != 2 {
			t.Fatalf("status %v asked=%d, want ok asking both", r.Status, len(r.AnsweredBy.Asked))
		}
		f.waitFanout(t)
	})
	t.Run("a no-worktree task with one candidate: it answers", func(t *testing.T) {
		f := newUnrecordedFixture(t, inRepo, other)
		if r := f.transcriptList(t); r.Status != protocol.TranscriptStatus_Ok {
			t.Fatalf("status %v, want ok", r.Status)
		}
	})
	t.Run("writes never go to a candidate", func(t *testing.T) {
		f := newUnrecordedFixture(t, inWorktree, host)
		resp := f.h.handleOpenFileTransfer(f.client(), admittedPermit(f.tid), &protocol.OpenFileTransferRequest{TaskId: f.tid, Direction: protocol.FileTransferDirection_Push})
		if resp.Status != protocol.OpenFileTransferStatus_RunnerOffline {
			t.Fatalf("push: status %v, want runner_offline", resp.Status)
		}
		if got := f.requestsTo(t, protocol.RunnerRequestType_OpenFileTransfer); got[0] != 0 {
			t.Fatal("push reached a candidate")
		}
	})
	t.Run("nothing is written: the task still names its old runner", func(t *testing.T) {
		f := newUnrecordedFixture(t, inWorktree, host)
		f.transcriptList(t)
		if cur, _ := f.h.Tasks.Get(f.taskHex); cur.AssignedTo != testRunnerID("old") || cur.AssignedHost.Known() {
			t.Fatalf("task now assigned %s host %+v, want the old identity and no host", cur.AssignedTo.Hex(), cur.AssignedHost)
		}
	})
	t.Run("a queued task names no runner and is read by none", func(t *testing.T) {
		h := newTestHandler(t)
		addRootRunner(t, h.Registry, "newa", host, "9560", []string{"/r"}, []protocol.TaskWorkMode{workMode(false, true)}, nil)
		id := h.Tasks.Create("/r", "p", protocol.TaskKind_Interactive, protocol.OperatorOn(protocol.ClientSurface_Cli),
			protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All}, "")
		task, _ := h.Tasks.Get(id)
		if _, a := readRunnersOf(h, admittedPermit(hexToTaskID(t, id)), task); a != ReadOffline {
			t.Fatalf("answer %v, want offline", a)
		}
	})
}

// answeringStream is a runner's end of a transcript stream: one read returns
// answer and EOF; writes are recorded.
type answeringStream struct {
	*recordingBidiStream
	answer []byte
	read   bool
}

func (s *answeringStream) ReadDirectContext(context.Context, uint64) ([]byte, bool, error) {
	if s.read {
		return nil, true, nil
	}
	s.read = true
	return s.answer, true, nil
}
func (s *answeringStream) ReadDirect(n uint64) ([]byte, bool, error) {
	return s.ReadDirectContext(context.Background(), n)
}
func (s *answeringStream) CloseBoth() error { return nil }

func sessionsAnswer(t *testing.T, ids ...string) []byte {
	t.Helper()
	var rows []protocol.TranscriptSession
	for _, id := range ids {
		var s protocol.TranscriptSession
		s.SetAgent([]byte("claude"))
		s.SetId([]byte(id))
		rows = append(rows, s)
	}
	res := protocol.TranscriptResult{Status: protocol.TranscriptStatus_Ok, Op: protocol.TranscriptOp_Sessions}
	var b protocol.TranscriptSessionsBody
	b.SetSessions(rows)
	res.SetSessions(b)
	out, err := res.Append(nil)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Several candidates: the rows of all are merged in asked order, each with
// its runner; a runner that has nothing adds nothing.
func TestTranscriptFanoutMergesAndLabels(t *testing.T) {
	asked := []RunnerEntry{{Identity: testRunnerID("a"), Key: keyOut}, {Identity: testRunnerID("b")}, {Identity: testRunnerID("c"), Key: keyIn}}
	h := newTestHandler(t)
	limited := pOf(h, limitedCaller(t, h, "ws:127.0.0.1:9520-1", 0, shownScope(t, 0, keyIn))).RunnerView()
	answers := []transcriptAnswer{}
	for _, b := range [][]byte{sessionsAnswer(t, "s1"), sessionsAnswer(t), sessionsAnswer(t, "s2", "s3")} {
		var r protocol.TranscriptResult
		if err := r.Read(bytes.NewReader(b)); err != nil {
			t.Fatal(err)
		}
		answers = append(answers, transcriptAnswer{res: r})
	}
	for sees, rv := range map[string]gate.RunnerView{"every runner": operatorRunnerView(h), "none": {}, "c alone": limited} {
		got := mergeTranscriptSessions(answers, asked, rv)
		rows := got.Sessions().Sessions
		if got.Status != protocol.TranscriptStatus_Ok || len(rows) != 3 {
			t.Fatalf("sees %s: status %v rows %d, want ok and 3", sees, got.Status, len(rows))
		}
		wantIdx := []uint8{0, 2, 2}
		for i, r := range rows {
			if !r.RunnerPresent() || *r.RunnerIndex() != wantIdx[i] {
				t.Fatalf("sees %s row %d: runner index %v, want %d", sees, i, r.RunnerIndex(), wantIdx[i])
			}
			want := protocol.RunnerID{}
			if sees == "every runner" || (sees == "c alone" && wantIdx[i] == 2) {
				want = asked[wantIdx[i]].Identity
			}
			if *r.Runner() != want {
				t.Fatalf("sees %s row %d: runner %s, want %s", sees, i, r.Runner().Hex(), want.Hex())
			}
		}
		if _, err := got.Append(nil); err != nil {
			t.Fatalf("merged answer does not encode: %v", err)
		}
	}
	// No runner ok: the first failure is passed on, every reason kept.
	bad := protocol.TranscriptResult{Status: protocol.TranscriptStatus_StoreError, Op: protocol.TranscriptOp_Sessions}
	bad.SetMessage([]byte("no store"))
	bad.SetSessions(protocol.TranscriptSessionsBody{})
	got := mergeTranscriptSessions([]transcriptAnswer{{res: bad}, {err: io.EOF}}, asked[:2], operatorRunnerView(h))
	if got.Status != protocol.TranscriptStatus_StoreError || !strings.Contains(string(got.Message), "runner #1") || !strings.Contains(string(got.Message), "runner #2") {
		t.Fatalf("status %v message %q, want store_error naming both runners", got.Status, got.Message)
	}
}

// A get goes to the first candidate that has the session; its bytes are
// passed on after its header.
func TestTranscriptFanoutGetTakesTheFirstOk(t *testing.T) {
	miss := transcriptFailResult(protocol.TranscriptOp_Get, protocol.TranscriptStatus_NoSuchSession)
	missB, _ := miss.Append(nil)
	hit := protocol.TranscriptResult{Status: protocol.TranscriptStatus_Ok, Op: protocol.TranscriptOp_Get}
	hit.SetGet(protocol.TranscriptGetBody{Size: 5})
	hitB, _ := hit.Append(nil)
	hitB = append(hitB, "hello"...)

	var conns []*fakeConn
	var asked []RunnerEntry
	for i, b := range [][]byte{missB, hitB} {
		c := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:961" + string(rune('0'+i)) + "-1"),
			nextBidi: &answeringStream{recordingBidiStream: newRecordingBidiStream(trsf.StreamID(10 + i)), answer: b}}
		conns = append(conns, c)
		asked = append(asked, RunnerEntry{Identity: testRunnerID("r" + string(rune('0'+i))), Conn: c})
	}
	client := newRecordingBidiStream(99)
	req := func(sid uint64) *protocol.RunnerRequest {
		rr := protocol.RunnerRequest{Kind: protocol.RunnerRequestType_Transcript}
		rr.SetTranscript(protocol.RunnerTranscriptRequest{StreamId: sid, Op: protocol.TranscriptOp_Get})
		return &rr
	}
	transcriptFanout(client, asked, protocol.TranscriptOp_Get, req, gate.RunnerView{}, "t")
	rd := bytes.NewReader(client.Written())
	var res protocol.TranscriptResult
	if err := res.Read(rd); err != nil || res.Status != protocol.TranscriptStatus_Ok {
		t.Fatalf("header %v err %v, want ok", res.Status, err)
	}
	if rest, _ := io.ReadAll(rd); string(rest) != "hello" {
		t.Fatalf("body %q, want hello", rest)
	}
	for i, c := range conns {
		if n := len(runnerRequests(t, c)); n != 1 {
			t.Fatalf("runner %d got %d requests, want 1", i, n)
		}
	}
}

// A usage answer is the first runner's, as a get's is, and says that the
// others were not counted; one runner alone says nothing.
func TestTranscriptFanoutUsageSaysWhatItLeftOut(t *testing.T) {
	hit := protocol.TranscriptResult{Status: protocol.TranscriptStatus_Ok, Op: protocol.TranscriptOp_Usage}
	hit.SetUsage(protocol.TranscriptUsageBody{Support: protocol.UsageSupport_Measured, Total: protocol.TokenCounts{Requests: 3}})
	b, err := hit.Append(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{1, 3} {
		var asked []RunnerEntry
		for i := range n {
			c := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:963" + string(rune('0'+i)) + "-1"),
				nextBidi: &answeringStream{recordingBidiStream: newRecordingBidiStream(trsf.StreamID(10 + i)), answer: b}}
			asked = append(asked, RunnerEntry{Identity: testRunnerID("r" + string(rune('0'+i))), Conn: c})
		}
		client := newRecordingBidiStream(99)
		transcriptFanout(client, asked, protocol.TranscriptOp_Usage, func(sid uint64) *protocol.RunnerRequest {
			rr := protocol.RunnerRequest{Kind: protocol.RunnerRequestType_Transcript}
			rr.SetTranscript(protocol.RunnerTranscriptRequest{StreamId: sid, Op: protocol.TranscriptOp_Usage})
			return &rr
		}, gate.RunnerView{}, "t")
		var res protocol.TranscriptResult
		if err := res.Read(bytes.NewReader(client.Written())); err != nil || res.Usage() == nil || res.Usage().Total.Requests != 3 {
			t.Fatalf("%d runners: %+v %v", n, res, err)
		}
		if got := strings.Contains(string(res.Message), "2 other runners"); got != (n == 3) {
			t.Errorf("%d runners: note %q", n, res.Message)
		}
	}
}

// A WAL written before AssignedHost existed (no runner_key / runner_hostname
// / runner_isolated on task_assigned) replays to a task that a candidate
// reads.
func TestPreHostWALTaskIsReadByACandidate(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	path := filepath.Join(t.TempDir(), "tasks.wal")
	old := `{"type":"task_created","task_id":"` + id + `","repo_path":"/r","prompt":"p","kind":1,"origin_kind":1,"capabilities":1,"ts":1}
{"type":"task_assigned","task_id":"` + id + `","runner_id":"` + testRunnerID("old").Hex() + `","worktree_dir":"/r/.harness-worktrees/` + id + `","ts":2}
{"type":"task_finished","task_id":"` + id + `","exit_code":0,"ts":3}
`
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	events, report, err := ReadWAL(path)
	if err != nil || !report.Empty() {
		t.Fatalf("ReadWAL: %v %+v", err, report)
	}
	h := newTestHandler(t)
	h.Tasks.ReplayEvents(events)
	task, ok := h.Tasks.Get(id)
	if !ok {
		t.Fatal("task not replayed")
	}
	if task.AssignedHost.Known() || task.AssignedTo != testRunnerID("old") {
		t.Fatalf("fixture: replayed host %+v assigned %s; want no host, the old identity", task.AssignedHost, task.AssignedTo.Hex())
	}
	addRootRunner(t, h.Registry, "newa", RunnerHost{Key: testRunnerKey(t), Hostname: "box"}, "9580", []string{"/r"}, []protocol.TaskWorkMode{workMode(false, true)}, nil)
	rs, a := readRunnersOf(h, admittedPermit(hexToTaskID(t, id)), task)
	if a != ReadOther || len(rs) != 1 || rs[0].Identity != testRunnerID("newa") {
		t.Fatalf("answer %v from %d runners, want newa", a, len(rs))
	}
}
