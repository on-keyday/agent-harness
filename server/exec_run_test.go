package server

import (
	"bytes"
	"errors"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// The control stream double is port_forward_test.go's recordingBidiStream: it
// captures writes and records end-of-stream, which is exactly what an ExecEvent
// assertion needs. It is a bidi double standing in for a SendStream — the real
// control stream is unidirectional on purpose (see handleOpenExecRun).

// The exit code reaches the client as ONE ExecEvent on the control stream, and
// the registration is dropped in the same step: an entry lives exactly as long
// as its exec, so a finished one must not linger in `exec ls`.
func TestExecRunFinishedPushesEventAndDrops(t *testing.T) {
	h := &TaskHandler{}
	recordOperator(h, objproto.ConnectionID{})
	ctrl := newRecordingBidiStream(1)
	id := h.execs().add(&execRun{taskIDHex: "aaaa", argv: []string{"false"}, control: ctrl})

	h.onExecRunFinished(gate.EndExec(gate.TestPermit[gate.ExecKill]("", 0)), &protocol.ExecRunFinished{
		ExecId: id, ExitCode: 1, Kind: protocol.ExecEventKind_Exited,
	})

	if _, ok := h.execs().get(id); ok {
		t.Error("a finished exec must be dropped from the registry")
	}
	var ev protocol.ExecEvent
	if err := ev.DecodeExactCopy(ctrl.Written()); err != nil {
		t.Fatalf("control stream did not carry exactly one ExecEvent: %v", err)
	}
	if ev.Kind != protocol.ExecEventKind_Exited || ev.ExitCode != 1 {
		t.Errorf("event = kind %v code %d, want exited/1", ev.Kind, ev.ExitCode)
	}
	if !ctrl.Ended() {
		t.Error("the control stream must end after its one event — the EOF is what tells the client the outcome is complete")
	}
}

// An exec dies with its caller. The client's stream ending is not the signal —
// the runner reads that as end-of-input while the child runs on — and a client
// that dies abruptly closes nothing, so the connection teardown is the only
// place this can happen. Verified live before the hook existed: a SIGINT'd
// `harness-cli exec` left its row in `exec ls` and its `sleep` on the runner.
func TestDropExecRunsForConnDropsOnlyThatConnection(t *testing.T) {
	h := &TaskHandler{Registry: NewRegistry()}
	recordOperator(h, objproto.ConnectionID{})
	mine := h.execs().add(&execRun{taskIDHex: "aaaa", clientCID: objproto.MustParseConnectionID("ws:1.2.3.4:1-1"),
		control: newRecordingBidiStream(1)})
	theirs := h.execs().add(&execRun{taskIDHex: "aaaa", clientCID: objproto.MustParseConnectionID("ws:5.6.7.8:2-2"),
		control: newRecordingBidiStream(2)})

	h.DropExecRunsForConn(objproto.MustParseConnectionID("ws:1.2.3.4:1-1"), 0)

	if _, ok := h.execs().get(mine); ok {
		t.Error("an exec whose client connection died must be dropped")
	}
	if _, ok := h.execs().get(theirs); !ok {
		t.Error("another connection's exec must survive")
	}
	if n := h.execs().countForTask("aaaa"); n != 1 {
		t.Errorf("exec_count = %d, want 1 — the surviving one", n)
	}
}

// Dropping is idempotent and survives a runner that has gone away: the
// registration is removed either way, because leaving it would report a command
// that nothing can still be running.
func TestDropExecRunsForConnWithNoRunner(t *testing.T) {
	h := &TaskHandler{Registry: NewRegistry()}
	recordOperator(h, objproto.ConnectionID{})
	id := h.execs().add(&execRun{taskIDHex: "bbbb", runnerID: testRunnerID("gone"), clientCID: tcid("c")})

	h.DropExecRunsForConn(tcid("c"), 0)
	h.DropExecRunsForConn(tcid("c"), 0)

	if _, ok := h.execs().get(id); ok {
		t.Error("the registration must be gone even when the runner is unreachable")
	}
}

// A runner connection that ends ends the execs opened on it, and tells each
// client: a SIGKILLed runner reports nothing, and the client's `exec` waited on
// its outcome stream for good. The client's data stream is closed too, after
// the outcome, because the client reads its outcome only once that stream ends.
func TestDropExecRunsForRunnerEndsOnlyThatRunnersExecs(t *testing.T) {
	h := &TaskHandler{Registry: NewRegistry()}
	recordOperator(h, objproto.ConnectionID{})
	deadRunner, liveRunner := tcid("runner-a"), tcid("runner-b")
	ctrl, data := newRecordingBidiStream(1), newRecordingBidiStream(2)
	mine := h.execs().add(&execRun{taskIDHex: "aaaa", runnerCID: deadRunner.String(), clientCID: tcid("c"),
		control: ctrl, data: data})
	theirs := h.execs().add(&execRun{taskIDHex: "aaaa", runnerCID: liveRunner.String(), clientCID: tcid("c"),
		control: newRecordingBidiStream(3), data: newRecordingBidiStream(4)})

	h.DropExecRunsForRunner(deadRunner)

	if _, ok := h.execs().get(mine); ok {
		t.Error("an exec whose runner connection ended must be dropped")
	}
	if _, ok := h.execs().get(theirs); !ok {
		t.Error("an exec on another runner connection must survive")
	}
	var ev protocol.ExecEvent
	if err := ev.DecodeExactCopy(ctrl.Written()); err != nil {
		t.Fatalf("control stream did not carry exactly one ExecEvent: %v", err)
	}
	if ev.Kind != protocol.ExecEventKind_Killed || ev.ExitCode != -1 {
		t.Errorf("event = kind %v code %d, want killed/-1", ev.Kind, ev.ExitCode)
	}
	if !ctrl.Ended() {
		t.Error("the control stream must end after its one event")
	}
	if !data.Ended() {
		t.Error("the client's data stream must be closed, or the client never reaches its outcome")
	}
}

// A failure carries -1 and its reason, not an invented exit code: 127 is a
// shell's convention and there is no shell in this path.
func TestExecRunFinishedFailedCarriesDetail(t *testing.T) {
	h := &TaskHandler{}
	recordOperator(h, objproto.ConnectionID{})
	ctrl := newRecordingBidiStream(1)
	id := h.execs().add(&execRun{taskIDHex: "aaaa", control: ctrl})

	h.onExecRunFinished(gate.EndExec(gate.TestPermit[gate.ExecKill]("", 0)), &protocol.ExecRunFinished{
		ExecId: id, ExitCode: -1, Kind: protocol.ExecEventKind_Failed,
		Detail: []byte(`exec "nope": executable file not found in $PATH`),
	})

	var ev protocol.ExecEvent
	if err := ev.DecodeExactCopy(ctrl.Written()); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if ev.Kind != protocol.ExecEventKind_Failed || ev.ExitCode != -1 {
		t.Errorf("event = kind %v code %d, want failed/-1", ev.Kind, ev.ExitCode)
	}
	if !bytes.Contains(ev.Detail, []byte("executable file not found")) {
		t.Errorf("detail = %q, want the OS error", ev.Detail)
	}
}

// An unknown exec id is a no-op, not a panic: a runner can report a finish for
// an exec whose client already went away and took the registration with it.
func TestExecRunFinishedUnknownIDIsIgnored(t *testing.T) {
	h := &TaskHandler{}
	recordOperator(h, objproto.ConnectionID{})
	h.onExecRunFinished(gate.EndExec(gate.TestPermit[gate.ExecKill]("", 0)), &protocol.ExecRunFinished{ExecId: 999, Kind: protocol.ExecEventKind_Exited})
}

// Every field of the client's request must survive the relay to the runner —
// one relay site for a growing struct is the shape that has silently dropped a
// new field on this project before.
func TestRunnerExecRunRequestCarriesEveryField(t *testing.T) {
	var argv protocol.ExecArgv
	for _, a := range []string{"sh", "-c", "echo hi"} {
		var one protocol.ExecArg
		one.SetArg([]byte(a))
		argv.Argv = append(argv.Argv, one)
	}
	argv.ArgvLen = uint16(len(argv.Argv))

	in := &protocol.ExecRunRequest{TaskId: protocol.TaskID{Id: [16]byte{9}}}
	in.SetStdinEnabled(true)
	// Every flag set to the NON-default, so a relay that drops one is caught by
	// the assertion rather than passing on the zero value it would have had.
	in.SetShellLine(true)
	in.SetSshdParent(true)
	in.SetPty(true)
	in.SetHost(true)
	body := &protocol.ExecRunBody{Argv: argv}
	body.SetTerm([]byte("xterm-256color"))

	out, ob := runnerExecRunMessages(body, in, 7, "/repo", "profile-a", 42, 43, [16]byte{}, nil)
	// Where it runs (exec-place spec P3): the flag the gate chose the bit by,
	// and the profile the runner reads the task's place from.
	if !out.Host() {
		t.Error("host did not survive the relay — the runner would run a host exec where the task's agent runs")
	}
	if string(ob.AgentProfile) != "profile-a" {
		t.Errorf("agent profile = %q, want profile-a — the runner cannot tell where the task's agent runs without it", ob.AgentProfile)
	}
	if out.ExecId != 7 || out.StreamId != 42 || out.BodyStreamId != 43 {
		t.Errorf("exec id / stream id / body stream = %d / %d / %d, want 7 / 42 / 43", out.ExecId, out.StreamId, out.BodyStreamId)
	}
	if string(ob.RepoPath) != "/repo" {
		t.Errorf("repo path = %q, want /repo — a terminal task's worktree cannot be resolved without it", ob.RepoPath)
	}
	if out.TaskId.Id != in.TaskId.Id {
		t.Error("task id did not survive the relay")
	}
	if ob.Argv.ArgvLen != 3 || string(ob.Argv.Argv[2].Arg) != "echo hi" {
		t.Errorf("argv did not survive the relay: %+v", ob.Argv)
	}
	if !out.StdinEnabled() {
		t.Error("stdin_enabled did not survive the relay")
	}
	if !out.ShellLine() {
		t.Error("shell_line did not survive the relay")
	}
	if !out.SshdParent() {
		t.Error("sshd_parent did not survive the relay")
	}
	if !out.Pty() {
		t.Error("pty did not survive the relay")
	}
	if string(ob.Term) != "xterm-256color" {
		t.Errorf("term = %q, did not survive the relay", ob.Term)
	}
}

// An empty argv is refused before anything is allocated: there is no command
// to run and no reason to open three streams to discover that.
func TestOpenExecRunRefusesEmptyArgv(t *testing.T) {
	h := &TaskHandler{}
	recordOperator(h, objproto.ConnectionID{})
	resp := h.openExecRun(gate.TestPermit[gate.Condition]("", 0), nil, &protocol.ExecRunRequest{}, &protocol.ExecRunBody{}, nil)
	if resp.Status != protocol.ExecRunStatus_EmptyArgv {
		t.Errorf("status = %v, want empty_argv", resp.Status)
	}
}

// The listing renders what the operator needs to tell two identical commands
// apart: whose it is, and against which task.
func TestExecRunInfoCarriesOrigin(t *testing.T) {
	e := &execRun{
		execID:    3,
		taskIDHex: "00112233445566778899aabbccddeeff",
		argv:      []string{"make", "test"},
		clientCID: objproto.MustParseConnectionID("ws:127.0.0.1:8539-7"),
		caller:    protocol.OperatorOn(protocol.ClientSurface_Tui),
	}
	info := execRunInfo(e)
	if info.ExecId != 3 {
		t.Errorf("ExecId = %d, want 3", info.ExecId)
	}
	if info.Origin != protocol.OperatorOn(protocol.ClientSurface_Tui) || string(info.OriginCid) != "ws:127.0.0.1:8539-7" {
		t.Errorf("origin = %v %q, want tui and the cid", info.Origin, info.OriginCid)
	}
	if info.Argv.ArgvLen != 2 || string(info.Argv.Argv[1].Arg) != "test" {
		t.Errorf("argv = %+v, want [make test]", info.Argv)
	}
	if got := info.TaskId.Id[0]; got != 0x00 {
		t.Errorf("task id first byte = %#x", got)
	}
	if info.TaskId.Id[15] != 0xff {
		t.Error("task id did not decode from hex")
	}
}

// An exec child runs in the task's worktree as that task, so it carries the
// task's OWN auth ticket — the same credential the agent got when the task was
// assigned, not a fresh one, which would overwrite the running agent's.
//
// Before this, the field was simply never set. That is not the miss
// runnerExecRunMessages's "every field survives" test was built for: the ticket
// is not relayed from the client's request, it is added by the SERVER, so a
// relay-completeness test could not see it missing. The symptom was
// HARNESS_AUTH_TICKET=000…0 inside the child and `psk: server rejected:
// BadTicket` from any harness-cli it ran — the PSK gate correctly refusing a
// zero ticket.
func TestRunnerExecRunRequestCarriesTheTasksTicket(t *testing.T) {
	var ticket [16]byte
	for i := range ticket {
		ticket[i] = byte(i + 1)
	}
	in := &protocol.ExecRunRequest{TaskId: protocol.TaskID{Id: [16]byte{9}}}
	_, out := runnerExecRunMessages(&protocol.ExecRunBody{}, in, 7, "/repo", "", 42, 43, ticket, nil)
	if out.AuthTicket != ticket {
		t.Fatalf("auth ticket = %x, want %x — a zero ticket is refused by the PSK gate, "+
			"and blocks the PSK fallback that would otherwise work", out.AuthTicket, ticket)
	}
}

// exec ls says which execs run under a terminal: their stderr is always 0, and
// a row that did not say why would read as a command that writes no errors.
func TestExecRunInfoCarriesPty(t *testing.T) {
	info := execRunInfo(&execRun{execID: 3, taskIDHex: "00000000000000000000000000000001", pty: true})
	if !info.Pty() {
		t.Fatal("execRunInfo dropped pty")
	}
	pipe := execRunInfo(&execRun{execID: 4})
	if pipe.Pty() {
		t.Fatal("a pipe exec listed as pty")
	}
}

// A body past the cap is refused by name, not as internal_error: the caller can
// act on "too large" and cannot act on "internal".
func TestOpenExecRunRefusesAnOversizeBody(t *testing.T) {
	if st := execBodyStatus(errPayloadTooLarge); st != protocol.ExecRunStatus_BodyTooLarge {
		t.Fatalf("status = %v, want body_too_large", st)
	}
}

func TestOpenExecRunRefusesAMalformedBody(t *testing.T) {
	if st := execBodyStatus(errors.New("decode")); st != protocol.ExecRunStatus_BadBody {
		t.Fatalf("status = %v, want bad_body", st)
	}
}
