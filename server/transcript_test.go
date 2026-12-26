package server

import (
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// transcriptFixture: a task assigned to a registered runner, and a caller
// connection that is either the operator (no principal) or an agent task with
// the given grant.
type transcriptFixture struct {
	h        *TaskHandler
	runner   *fakeConn
	taskHex  string
	callerID int
}

func newTranscriptServerFixture(t *testing.T, runnerServes bool, also ...func(*RunnerEntry)) *transcriptFixture {
	t.Helper()
	h := newTestHandler(t)
	rc := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9140-1"), nextStreamID: 100}
	now := time.Now()
	e := &RunnerEntry{
		ID: tcid("R"), Identity: testRunnerID("R"), Hostname: "h", AllowedRoots: []string{"/r"}, MaxTasks: 4,
		ActiveTasks: map[string]struct{}{}, ConnectedAt: now, LastTaskActivity: now, Conn: rc,
		Transcripts: runnerServes,
	}
	for _, f := range also {
		f(e)
	}
	h.Registry.Add(e)
	id := h.Tasks.Create("/r", "p", protocol.TaskKind_Interactive, protocol.OperatorOn(protocol.ClientSurface_Cli),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All}, "")
	h.Tasks.Assign(id, testRunnerID("R"), RunnerHost{}, "/r/.harness-worktrees/"+id, nil, false)
	return &transcriptFixture{h: h, runner: rc, taskHex: id}
}

// agentCaller wires a caller connection whose principal is a new task holding
// caps over scope.
func (f *transcriptFixture) agentCaller(t *testing.T, caps protocol.Capability, scope authority.Scope) *fakeConn {
	t.Helper()
	self := f.h.Tasks.Create("/r", "me", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: caps, Scope: scope}, "")
	f.callerID++
	conn := &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9150-" + string(rune('0'+f.callerID))), nextStreamID: 100}
	f.h.recordIdentity(conn.ConnectionID(), f.h.connGenOf(conn.ConnectionID()), gate.TaskIdentity(hexToTaskID(t, self), [32]byte{}))
	return conn
}

func (f *transcriptFixture) operator(t *testing.T) *fakeConn {
	return opFake(f.h, &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9160-1"), nextStreamID: 100})
}

func (f *transcriptFixture) list(t *testing.T, conn *fakeConn) protocol.TaskControlResponse {
	t.Helper()
	var body protocol.TranscriptListRequest
	body.TaskId = hexToTaskID(t, f.taskHex)
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_TranscriptList, RequestId: 3}}
	req.SetTranscriptList(body)
	// The fakes hand out one stream per arming; each request needs its own.
	f.runner.nextStreamID, conn.nextStreamID = 100, 200
	f.h.Handle(conn, encodeTaskControlRequest(t, req))
	return lastTaskControlResponse(t, conn)
}

func transcriptStatus(t *testing.T, r protocol.TaskControlResponse) protocol.TranscriptStatus {
	t.Helper()
	tl := r.TranscriptList()
	if tl == nil {
		t.Fatalf("response kind %v, want a transcript_list answer", r.Kind)
	}
	return tl.Status
}

func (f *transcriptFixture) sentTranscriptRequests(t *testing.T) []protocol.RunnerTranscriptRequest {
	t.Helper()
	var out []protocol.RunnerTranscriptRequest
	for _, rr := range runnerRequests(t, f.runner) {
		if tr := rr.Transcript(); rr.Kind == protocol.RunnerRequestType_Transcript && tr != nil {
			out = append(out, *tr)
		}
	}
	return out
}

func TestTranscriptKindsRequireTranscriptRead(t *testing.T) {
	for _, k := range []protocol.TaskControlKind{protocol.TaskControlKind_TranscriptList, protocol.TaskControlKind_TranscriptGet, protocol.TaskControlKind_TranscriptMessages, protocol.TaskControlKind_TranscriptTiming, protocol.TaskControlKind_TranscriptUsage} {
		if got, ok := authority.CentralCap(k); !ok || got != protocol.Capability_TranscriptRead {
			t.Fatalf("%v requires %v (gated %v), want transcript_read", k, got, ok)
		}
	}
}

// B-D10: exec_view shows screens; it does not read transcripts.
func TestTranscriptNeedsTranscriptRead(t *testing.T) {
	f := newTranscriptServerFixture(t, true)
	conn := f.agentCaller(t, protocol.Capability_ExecView, authority.Scope{Base: protocol.ScopeBase_Global})
	if r := f.list(t, conn); r.Kind != protocol.TaskControlKind_PermissionDenied {
		t.Fatalf("exec_view alone: %v, want PermissionDenied", r.Kind)
	}
	if n := len(f.sentTranscriptRequests(t)); n != 0 {
		t.Fatalf("%d requests reached the runner", n)
	}
}

func TestTranscriptOutOfScopeIsNoSuchTask(t *testing.T) {
	f := newTranscriptServerFixture(t, true)
	conn := f.agentCaller(t, protocol.Capability_TranscriptRead, authority.Scope{Base: protocol.ScopeBase_None})
	if st := transcriptStatus(t, f.list(t, conn)); st != protocol.TranscriptStatus_NoSuchTask {
		t.Fatalf("out of scope: %v, want no_such_task", st)
	}
	if n := len(f.sentTranscriptRequests(t)); n != 0 {
		t.Fatalf("%d requests reached the runner", n)
	}
}

func TestTranscriptRunnerOfflineWhenUnassigned(t *testing.T) {
	f := newTranscriptServerFixture(t, true)
	other := f.h.Tasks.Create("/r", "q", protocol.TaskKind_Interactive, protocol.OperatorOn(protocol.ClientSurface_Cli),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All}, "")
	f.taskHex = other // queued: no assigned runner
	if st := transcriptStatus(t, f.list(t, f.operator(t))); st != protocol.TranscriptStatus_RunnerOffline {
		t.Fatalf("unassigned: %v, want runner_offline", st)
	}
}

// A runner that predates transcripts is never sent the request: an unknown
// request type would have the server drop its connection (review of Task 1, I3).
func TestTranscriptRunnerUnsupportedWithoutHelloBit(t *testing.T) {
	f := newTranscriptServerFixture(t, false)
	if st := transcriptStatus(t, f.list(t, f.operator(t))); st != protocol.TranscriptStatus_RunnerUnsupported {
		t.Fatalf("old runner: %v, want runner_unsupported", st)
	}
	if n := len(f.sentTranscriptRequests(t)); n != 0 {
		t.Fatalf("%d requests reached an old runner", n)
	}
}

// The registry learns the bit from the runner's hello.
func TestRunnerEntryRecordsTranscriptsFromHello(t *testing.T) {
	var hello protocol.RunnerHello
	hello.SetTranscripts(true)
	if e := runnerEntryFromHello(tcid("R"), hello, 1, time.Now()); !e.Transcripts {
		t.Fatal("RunnerEntry.Transcripts not set from the hello")
	}
}

// Every field the server relays reaches the runner.
func TestRunnerTranscriptRequestCopiesEveryField(t *testing.T) {
	tid := protocol.TaskID{Id: [16]byte{1, 2, 3}}
	r := runnerTranscriptRequest(tid, protocol.TranscriptOp_Get, []byte("sess"), []byte("file"), transcriptParams{}, allStores(t), "/repo", 77, nil)
	if r.TaskId != tid || r.Op != protocol.TranscriptOp_Get || string(r.Session) != "sess" || string(r.File) != "file" ||
		string(r.RepoPath) != "/repo" || r.StreamId != 77 || r.Messages() != nil || r.Timing() != nil {
		t.Fatalf("relayed %+v", r)
	}
	var p protocol.TranscriptMessagesParams
	p.Last = 7
	p.Roles.SetAssistant(true)
	p.Roles.SetToolUse(true)
	m := runnerTranscriptRequest(tid, protocol.TranscriptOp_Messages, nil, nil, transcriptParams{messages: &p}, allStores(t), "/repo", 78, nil)
	if got := m.Messages(); m.Op != protocol.TranscriptOp_Messages || got == nil || got.Last != 7 ||
		!got.Roles.Assistant() || !got.Roles.ToolUse() || got.Roles.User() || got.Roles.Thinking() {
		t.Fatalf("messages relayed %+v", m)
	}
	tp := protocol.TranscriptTimingParams{Top: 13}
	tm := runnerTranscriptRequest(tid, protocol.TranscriptOp_Timing, []byte("s"), nil, transcriptParams{timing: &tp}, allStores(t), "/repo", 79, nil)
	if got := tm.Timing(); tm.Op != protocol.TranscriptOp_Timing || got == nil || got.Top != 13 || tm.Messages() != nil || string(tm.Session) != "s" {
		t.Fatalf("timing relayed %+v", tm)
	}
	// It survives the encoding the runner decodes.
	enc, err := tm.Append(nil)
	if err != nil {
		t.Fatal(err)
	}
	var back protocol.RunnerTranscriptRequest
	if err := back.DecodeExact(enc); err != nil || back.Timing() == nil || back.Timing().Top != 13 {
		t.Fatalf("decoded %+v, %v", back, err)
	}
}

// The registry learns from the hello whether a runner answers timing, apart
// from messages.
func TestRunnerEntryRecordsTranscriptTimingFromHello(t *testing.T) {
	hello := protocol.RunnerHello{Version: 3}
	hello.SetTranscripts(true)
	var f protocol.RunnerFeatures
	f.SetTranscriptMessages(true)
	hello.SetFeatures(f)
	if e := runnerEntryFromHello(tcid("R"), hello, 1, time.Now()); e.TranscriptTiming || !e.TranscriptMessages {
		t.Fatalf("messages alone: %+v", e)
	}
	f.SetTranscriptTiming(true)
	hello.SetFeatures(f)
	if e := runnerEntryFromHello(tcid("R"), hello, 1, time.Now()); !e.TranscriptTiming {
		t.Fatal("RunnerEntry.TranscriptTiming not set from the hello")
	}
}

// A runner that answers messages but not timing (built before it) is never
// sent a timing request, and the caller is told the runner predates it; a
// newer runner is sent the caller's top and session.
func TestTranscriptTimingOnlyToARunnerThatSaysSo(t *testing.T) {
	ask := func(f *transcriptFixture) protocol.TranscriptStatus {
		var body protocol.TranscriptTimingRequest
		body.TaskId = hexToTaskID(t, f.taskHex)
		body.SetSession([]byte("sess-1"))
		body.Params.Top = 4
		req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_TranscriptTiming, RequestId: 7}}
		req.SetTranscriptTiming(body)
		conn := f.operator(t)
		f.runner.nextStreamID, conn.nextStreamID = 100, 200
		f.h.Handle(conn, encodeTaskControlRequest(t, req))
		r := lastTaskControlResponse(t, conn)
		m := r.TranscriptTiming()
		if m == nil {
			t.Fatalf("response kind %v, want transcript_timing", r.Kind)
		}
		return m.Status
	}
	old := newTranscriptServerFixture(t, true, func(e *RunnerEntry) { e.TranscriptMessages = true })
	if st := ask(old); st != protocol.TranscriptStatus_RunnerUnsupported {
		t.Fatalf("a runner without the feature: %v, want runner_unsupported", st)
	}
	if n := len(old.sentTranscriptRequests(t)); n != 0 {
		t.Fatalf("%d requests reached it", n)
	}
	f := newTranscriptServerFixture(t, true, func(e *RunnerEntry) { e.TranscriptTiming = true })
	if st := ask(f); st != protocol.TranscriptStatus_Ok {
		t.Fatalf("a runner with it: %v", st)
	}
	sent := f.sentTranscriptRequests(t)
	if len(sent) != 1 || sent[0].Op != protocol.TranscriptOp_Timing || sent[0].Timing() == nil ||
		sent[0].Timing().Top != 4 || string(sent[0].Session) != "sess-1" {
		t.Fatalf("sent %+v", sent)
	}
}

// The registry learns from the hello whether a runner answers messages.
func TestRunnerEntryRecordsTranscriptMessagesFromHello(t *testing.T) {
	hello := protocol.RunnerHello{Version: 3}
	hello.SetTranscripts(true)
	if e := runnerEntryFromHello(tcid("R"), hello, 1, time.Now()); e.TranscriptMessages {
		t.Fatal("a hello without the feature byte set reads as answering messages")
	}
	var f protocol.RunnerFeatures
	f.SetTranscriptMessages(true)
	hello.SetFeatures(f)
	if e := runnerEntryFromHello(tcid("R"), hello, 1, time.Now()); !e.TranscriptMessages {
		t.Fatal("RunnerEntry.TranscriptMessages not set from the hello")
	}
	v2 := protocol.RunnerHello{Version: 2}
	v2.SetTranscripts(true)
	if e := runnerEntryFromHello(tcid("R"), v2, 1, time.Now()); e.TranscriptMessages || !e.Transcripts {
		t.Fatalf("a version-2 runner: %+v", e)
	}
}

// A runner that answers transcripts but not messages (built before them) is
// never sent a messages request, and the caller is told the runner predates
// it; a newer runner is sent the caller's count and roles.
func TestTranscriptMessagesOnlyToARunnerThatSaysSo(t *testing.T) {
	ask := func(f *transcriptFixture) protocol.TranscriptStatus {
		var body protocol.TranscriptMessagesRequest
		body.TaskId = hexToTaskID(t, f.taskHex)
		body.Params.Last = 3
		body.Params.Roles.SetAssistant(true)
		req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_TranscriptMessages, RequestId: 6}}
		req.SetTranscriptMessages(body)
		conn := f.operator(t)
		f.runner.nextStreamID, conn.nextStreamID = 100, 200
		f.h.Handle(conn, encodeTaskControlRequest(t, req))
		r := lastTaskControlResponse(t, conn)
		m := r.TranscriptMessages()
		if m == nil {
			t.Fatalf("response kind %v, want transcript_messages", r.Kind)
		}
		return m.Status
	}
	old := newTranscriptServerFixture(t, true)
	if st := ask(old); st != protocol.TranscriptStatus_RunnerUnsupported {
		t.Fatalf("a runner without the feature: %v, want runner_unsupported", st)
	}
	if n := len(old.sentTranscriptRequests(t)); n != 0 {
		t.Fatalf("%d requests reached it", n)
	}
	f := newTranscriptServerFixture(t, true, func(e *RunnerEntry) { e.TranscriptMessages = true })
	if st := ask(f); st != protocol.TranscriptStatus_Ok {
		t.Fatalf("a runner with it: %v", st)
	}
	sent := f.sentTranscriptRequests(t)
	if len(sent) != 1 || sent[0].Op != protocol.TranscriptOp_Messages || sent[0].Messages() == nil ||
		sent[0].Messages().Last != 3 || !sent[0].Messages().Roles.Assistant() {
		t.Fatalf("sent %+v", sent)
	}
}

// Names past the bounds are refused here with the status the runner would
// give, before a relay that could not fit one datagram is built — never an
// internal_error that depends on the transport (Task 5 review, I2).
func TestTranscriptOverlongNamesRefusedBeforeTheRunner(t *testing.T) {
	f := newTranscriptServerFixture(t, true)
	conn := f.operator(t)
	tid := hexToTaskID(t, f.taskHex)

	var list protocol.TranscriptListRequest
	list.TaskId = tid
	list.SetSession([]byte(strings.Repeat("s", protocol.TranscriptSessionMax+1)))
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_TranscriptList, RequestId: 4}}
	req.SetTranscriptList(list)
	f.h.Handle(conn, encodeTaskControlRequest(t, req))
	if st := transcriptStatus(t, lastTaskControlResponse(t, conn)); st != protocol.TranscriptStatus_NoSuchSession {
		t.Fatalf("overlong session: %v, want no_such_session", st)
	}

	var get protocol.TranscriptGetRequest
	get.TaskId = tid
	get.SetSession([]byte("s"))
	get.SetFile([]byte(strings.Repeat("f", protocol.TranscriptFileMax+1)))
	req = &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_TranscriptGet, RequestId: 5}}
	req.SetTranscriptGet(get)
	f.h.Handle(conn, encodeTaskControlRequest(t, req))
	r := lastTaskControlResponse(t, conn)
	if g := r.TranscriptGet(); g == nil || g.Status != protocol.TranscriptStatus_NoSuchFile {
		t.Fatalf("overlong file: %+v, want no_such_file", r)
	}
	if n := len(f.sentTranscriptRequests(t)); n != 0 {
		t.Fatalf("%d requests reached the runner", n)
	}
}

// The registry learns from the hello whether a runner sums tokens; one that
// does not is never asked, and the caller is told it predates the verb.
func TestTranscriptUsageOnlyToARunnerThatSaysSo(t *testing.T) {
	hello := protocol.RunnerHello{Version: 3}
	var ft protocol.RunnerFeatures
	ft.SetTranscriptTiming(true)
	hello.SetFeatures(ft)
	if runnerEntryFromHello(tcid("R"), hello, 1, time.Now()).TranscriptUsage {
		t.Fatal("timing alone reads as usage")
	}
	ft.SetTranscriptUsage(true)
	hello.SetFeatures(ft)
	if !runnerEntryFromHello(tcid("R"), hello, 1, time.Now()).TranscriptUsage {
		t.Fatal("RunnerEntry.TranscriptUsage not set from the hello")
	}
	ask := func(f *transcriptFixture) protocol.TranscriptStatus {
		body := protocol.TranscriptUsageRequest{TaskId: hexToTaskID(t, f.taskHex)}
		body.SetSession([]byte("sess-1"))
		req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_TranscriptUsage, RequestId: 7}}
		req.SetTranscriptUsage(body)
		conn := f.operator(t)
		f.runner.nextStreamID, conn.nextStreamID = 100, 200
		f.h.Handle(conn, encodeTaskControlRequest(t, req))
		r := lastTaskControlResponse(t, conn)
		if r.TranscriptUsage() == nil {
			t.Fatalf("response kind %v, want transcript_usage", r.Kind)
		}
		return r.TranscriptUsage().Status
	}
	old := newTranscriptServerFixture(t, true, func(e *RunnerEntry) { e.TranscriptTiming = true })
	if st := ask(old); st != protocol.TranscriptStatus_RunnerUnsupported || len(old.sentTranscriptRequests(t)) != 0 {
		t.Fatalf("a runner without the feature: %v, want runner_unsupported and nothing sent", st)
	}
	f := newTranscriptServerFixture(t, true, func(e *RunnerEntry) { e.TranscriptUsage = true })
	if st := ask(f); st != protocol.TranscriptStatus_Ok {
		t.Fatalf("a runner with it: %v", st)
	}
	if sent := f.sentTranscriptRequests(t); len(sent) != 1 || sent[0].Op != protocol.TranscriptOp_Usage || string(sent[0].Session) != "sess-1" {
		t.Fatalf("sent %+v", sent)
	}
}
