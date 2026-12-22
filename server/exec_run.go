package server

import (
	"encoding/hex"
	"errors"
	"log/slog"

	"github.com/on-keyday/agent-harness/actiondef"
	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/trsf"
)

// handleOpenExecRun starts one out-of-band exec: allocate an id, create the
// data stream toward the client and the runner plus a control stream toward the
// client, tell the runner, register, answer.
//
// Same shape as handleGitQuery, with two differences. An exec needs a SECOND
// stream toward the client, because its exit code cannot ride the exec frame
// protocol — that protocol has no exit shape and deliberately does not grow
// one. And it is registered, because it lives long enough to be listed and
// killed.
func (h *TaskHandler) handleOpenExecRun(conn ConnHandle, p gate.Principal, admitted gate.TaskPermit, req *protocol.ExecRunRequest) protocol.ExecRunResponse {
	errResp := func(s protocol.ExecRunStatus) protocol.ExecRunResponse {
		return protocol.ExecRunResponse{Status: s}
	}
	// The command rides its own stream (ExecRunRequest.payload_stream_id): an
	// argv has no bound that fits one UDP datagram. Read it first, so a body
	// that cannot be had is refused before anything is allocated.
	body, st := readExecBody(conn, req.PayloadStreamId)
	if st != protocol.ExecRunStatus_Ok {
		return errResp(st)
	}
	argv, act, permit, st := h.execGate(p, admitted, req.Host(), body)
	if st != protocol.ExecRunStatus_Ok {
		return errResp(st)
	}
	if act != nil {
		req, body = actionRun(req, body, argv)
	}
	return h.openExecRun(permit, conn, req, body, act)
}

// execGate is an exec's object gate, decided once the body is in hand
// (grant conditions spec C7). The bit is the one of the exec's place
// (exec-place spec P1): exec_host for host, exec_run otherwise. The dispatch
// admitted the target in that bit's scope with its condition left unapplied,
// so every answer here is about an object on a target already in reach, and
// none is an existence oracle for tasks.
//
//   - An action: it must exist (no_such_action), the caller's condition on
//     the place's bit must admit its id (outside_condition), and its values
//     must fit its params (bad_action_values); the argv is resolved here, on
//     the server (C8).
//   - A raw argv: it passes only through an unconditioned bit — inScope
//     reaches nothing through a conditioned one, so an ActionSet holder is
//     refused outside_condition.
//
// The permit it returns is what the open's effects take (openExecRun).
func (h *TaskHandler) execGate(p gate.Principal, admitted gate.TaskPermit, host bool, body *protocol.ExecRunBody) ([]string, *execAction, gate.Permit[gate.Condition], protocol.ExecRunStatus) {
	var none gate.Permit[gate.Condition]
	place := authority.ExecPlaceCap(host)
	if !body.ActionPresent() {
		if body.Argv.ArgvLen == 0 {
			return nil, nil, none, protocol.ExecRunStatus_EmptyArgv
		}
		permit, v := p.RequireUnconditioned(admitted, protocol.TaskControlKind_OpenExecRun, place)
		if v.Kind != gate.Allowed {
			return nil, nil, none, protocol.ExecRunStatus_OutsideCondition
		}
		return execArgvStrings(body.Argv), nil, permit, protocol.ExecRunStatus_Ok
	}
	inv := body.Action()
	if inv == nil || body.Argv.ArgvLen != 0 {
		return nil, nil, none, protocol.ExecRunStatus_BadBody
	}
	rec, ok := h.actionFor(admitted, inv.Id.Id)
	if !ok {
		return nil, nil, none, protocol.ExecRunStatus_NoSuchAction
	}
	permit, v := p.RequireObject(admitted, protocol.TaskControlKind_OpenExecRun, place,
		authority.Object{Kind: protocol.ConditionKind_ActionSet, Action: inv.Id.Id})
	if v.Kind != gate.Allowed {
		return nil, nil, none, protocol.ExecRunStatus_OutsideCondition
	}
	argv, err := actiondef.Resolve(&rec.Definition, inv.Values)
	if err != nil {
		slog.Info("exec_run: action values refused", "action", string(rec.Definition.Name), "err", err)
		return nil, nil, none, protocol.ExecRunStatus_BadActionValues
	}
	return argv, &execAction{id: inv.Id.Id, revision: rec.Revision, name: string(rec.Definition.Name)}, permit, protocol.ExecRunStatus_Ok
}

// actionRun is the request and body an action runs as (C12, C17): the
// resolved argv, no shell, no PTY, no stdin, no sshd parent and no TERM,
// whatever the client asked for. Copies, so the caller's values are untouched.
func actionRun(req *protocol.ExecRunRequest, body *protocol.ExecRunBody, argv []string) (*protocol.ExecRunRequest, *protocol.ExecRunBody) {
	r := *req
	r.SetShellLine(false)
	r.SetSshdParent(false)
	r.SetPty(false)
	r.SetStdinEnabled(false)
	b := protocol.ExecRunBody{}
	for _, a := range argv {
		var one protocol.ExecArg
		one.SetArg([]byte(a))
		b.Argv.Argv = append(b.Argv.Argv, one)
	}
	b.Argv.ArgvLen = uint16(len(b.Argv.Argv))
	return &r, &b
}

// readExecBody reads and decodes an exec's command body, or says why not.
func readExecBody(conn ConnHandle, id uint64) (*protocol.ExecRunBody, protocol.ExecRunStatus) {
	raw, err := readAgentPayloadStream(conn, id, execBodyMax)
	if err != nil {
		slog.Warn("exec_run: command body", "err", err)
		return nil, execBodyStatus(err)
	}
	var body protocol.ExecRunBody
	if err := body.DecodeExactCopy(raw); err != nil {
		slog.Warn("exec_run: command body decode", "err", err)
		return nil, protocol.ExecRunStatus_BadBody
	}
	return &body, protocol.ExecRunStatus_Ok
}

// writeRunnerExecBody writes the runner's copy of the command and ends the
// stream. On a failure the stream is still CLOSED: the runner reads it to EOF,
// and an unended stream would leave it reading forever instead of reporting the
// exec failed.
func writeRunnerExecBody(st trsf.SendStream, encoded []byte) error {
	err := st.AppendData(false, encoded)
	if err == nil {
		err = st.AppendData(true)
	}
	if err != nil {
		_ = st.Close()
	}
	return err
}

// openExecRun is handleOpenExecRun once the command body is in hand.
// act is the action this exec runs (nil for a raw argv), recorded on the
// registration for the listing and for kill's object gate.
func (h *TaskHandler) openExecRun(p gate.Permit[gate.Condition], conn ConnHandle, req *protocol.ExecRunRequest, body *protocol.ExecRunBody, act *execAction) protocol.ExecRunResponse {
	errResp := func(s protocol.ExecRunStatus) protocol.ExecRunResponse {
		return protocol.ExecRunResponse{Status: s}
	}
	if body.Argv.ArgvLen == 0 {
		return errResp(protocol.ExecRunStatus_EmptyArgv)
	}
	taskIDHex := hex.EncodeToString(req.TaskId.Id[:])
	if !p.Covers(taskIDHex, uint64(protocol.TaskControlKind_OpenExecRun)) {
		return errResp(protocol.ExecRunStatus_NotFound)
	}
	task, ok := taskFor(h, p)
	if !ok {
		return errResp(protocol.ExecRunStatus_NotFound)
	}
	// exec_run is bound to the task's run (exec-place spec P11), by the rule
	// file transfer and forwards go by (handleOpenFileTransfer,
	// handleOpenPortForward): the task is running or detached. What an
	// exec_run grant hands over is "run where T's agent runs", and an ended
	// run has no such place: its sandbox is gone, and for a task that ran on
	// the host the same request would be a host process in a tree nobody is
	// working in. That tree is exec_host's to reach, ended or not.
	if !req.Host() && task.Status != protocol.TaskStatus_Running && task.Status != protocol.TaskStatus_Detached {
		return errResp(protocol.ExecRunStatus_TaskEnded)
	}
	runner, ok := runnerOf(h, p, task)
	if !ok || runner.Conn == nil {
		return errResp(protocol.ExecRunStatus_RunnerUnreachable)
	}
	if conn == nil {
		slog.Error("exec_run: nil client conn (programmer error)")
		return errResp(protocol.ExecRunStatus_InternalError)
	}

	dataStream := conn.CreateBidirectionalStream()
	if dataStream == nil {
		return errResp(protocol.ExecRunStatus_InternalError)
	}
	// A SEND stream, like the ExecRunList body's: the outcome only ever flows
	// server to client, and asking for a bidirectional one would be actively
	// wrong here. Finishing a bidi stream means CloseBoth, whose recv half
	// cancels the PEER's send half of the same id — and GetBidirectionalStream
	// resolves an id only while BOTH halves exist, so the client would lose the
	// ability to look this stream up seconds before it reads it. That raced and
	// was reproduced in trsf directly (TestCloseBothKeepsTheStreamResolvableByID).
	// A unidirectional stream has no peer send half to cancel.
	//
	// It carries nothing until the exec ends, so the client deliberately does
	// not look for it until the output is over. See (*Client).ExecRun.
	ctrlStream := conn.CreateSendStream()
	if ctrlStream == nil {
		_ = dataStream.CloseBoth()
		return errResp(protocol.ExecRunStatus_InternalError)
	}
	runnerStream := runner.Conn.CreateBidirectionalStream()
	if runnerStream == nil {
		_ = dataStream.CloseBoth()
		_ = ctrlStream.Close()
		return errResp(protocol.ExecRunStatus_InternalError)
	}

	e := &execRun{
		taskIDHex:  taskIDHex,
		runnerID:   task.AssignedTo,
		runnerCID:  runner.ID.String(),
		argv:       execArgvStrings(body.Argv),
		control:    ctrlStream,
		data:       dataStream,
		clientCID:  conn.ConnectionID(),
		clientGen:  h.connGenFor(conn),
		clientKind: h.lookupClientKind(conn.ConnectionID()),
		pty:        req.Pty(),
		host:       req.Host(),
		action:     act,
	}
	execID := h.execs().add(e)
	if execID == 0 {
		// The client's connection was torn down while this open was reading
		// its body; nobody is left to read the outcome or to stop the child.
		_ = dataStream.CloseBoth()
		_ = ctrlStream.Close()
		_ = runnerStream.CloseBoth()
		return errResp(protocol.ExecRunStatus_InternalError)
	}

	// The child runs in the task's worktree AS that task, so it carries the
	// task's own ticket — looked up, never reissued, see boardTaskTicket. A
	// task with no registered ticket — one whose agent has ended, which exec
	// --host still serves as long as the worktree is there — yields the zero value,
	// and BuildAgentEnv omits the variable rather than advertising a
	// credential that cannot work.
	ticket, _ := boardTaskTicket(h.Board, runner.Identity, req.TaskId)

	// The runner gets the command the same way: a small envelope and a body
	// stream, AssignTask's pattern, because a runner can be on UDP too.
	bodyStream := runner.Conn.CreateSendStream()
	if bodyStream == nil {
		h.removeExec(gate.RollbackOf(p, execID), execID, protocol.ExecEventKind_Failed, -1)
		_ = dataStream.CloseBoth()
		_ = ctrlStream.Close()
		_ = runnerStream.CloseBoth()
		return errResp(protocol.ExecRunStatus_InternalError)
	}
	env, rbody := runnerExecRunMessages(body, req, execID, task.RepoPath, task.AgentProfile, uint64(runnerStream.ID()), uint64(bodyStream.ID()), ticket, task.recordedMode())
	rreq := protocol.RunnerRequest{Kind: protocol.RunnerRequestType_OpenExecRun}
	rreq.SetOpenExecRun(env)
	if err := sendRunnerRequest(runner.Conn, &rreq); err != nil {
		h.removeExec(gate.RollbackOf(p, execID), execID, protocol.ExecEventKind_Failed, -1)
		_ = dataStream.CloseBoth()
		_ = ctrlStream.Close()
		_ = runnerStream.CloseBoth()
		_ = bodyStream.Close()
		slog.Error("exec_run: send to runner failed", "task_id", taskIDHex, "err", err)
		return errResp(protocol.ExecRunStatus_InternalError)
	}
	encoded, eerr := rbody.EncodeCopy(nil)
	if eerr == nil {
		eerr = writeRunnerExecBody(bodyStream, encoded)
	} else {
		_ = bodyStream.Close()
	}
	if eerr != nil {
		// The runner reports an unreadable body itself — it holds the exec id —
		// so the client still gets an outcome; nothing more to unwind here.
		slog.Error("exec_run: body to runner failed", "task_id", taskIDHex, "err", eerr)
	}
	// The connection may have been torn down between add and the send above:
	// its DropExecRunsForConn then removed this exec and asked the runner to
	// stop an id the runner had not heard of yet. Stop it now, after the open,
	// so the runner sees the two in order.
	if rb := gate.RollbackOf(p, execID); !h.execRegistered(rb, execID) {
		h.stopExecOnRunner(rb, e, "client disconnected")
		return errResp(protocol.ExecRunStatus_InternalError)
	}
	// The runner's connection may have ended before add: its
	// DropExecRunsForRunner then ran over a registry without this exec, and
	// nothing else would ever write its outcome. The registration is removed
	// before ConnectionEnded runs, so this sees it whenever the drop missed.
	// Only this open's own exec goes, by its rollback permit.
	if !(gateFacts{h}).RunnerConnCurrent(runner.ID) {
		rb := gate.RollbackOf(p, execID)
		if _, still := h.removeExec(rb, execID, protocol.ExecEventKind_Killed, -1); still {
			h.stopExecOnRunner(rb, e, "runner disconnected")
			_ = dataStream.CloseBoth()
			_ = ctrlStream.Close()
			_ = runnerStream.CloseBoth()
			return errResp(protocol.ExecRunStatus_RunnerUnreachable)
		}
	}
	// Announced only once the runner has been told, so a send failure does not
	// publish an exec that never started — the same rule the remote forward's
	// registered event follows around its bind result.
	h.emitExecEvent(protocol.StatusEventKind_ExecStarted, e)

	// spliceExecCounted keeps the half-close teardown, not spliceBidi's: the
	// full-teardown variant closes BOTH streams the moment either direction
	// ends, and for a command that finishes in milliseconds that can tear the
	// client's data stream down before the client has resolved it by id. git_query and the file transfers splice the
	// same way for the same reason — a request/response exchange, not an
	// interactive PTY where a dead direction should end everything.
	e.beginOutput()
	go spliceExecCounted(dataStream, runnerStream, e)

	return protocol.ExecRunResponse{
		Status:          protocol.ExecRunStatus_Ok,
		ExecId:          execID,
		DataStreamId:    uint64(dataStream.ID()),
		ControlStreamId: uint64(ctrlStream.ID()),
	}
}

// execArgvStrings flattens the wire argv for the registry's listing.
func execArgvStrings(a protocol.ExecArgv) []string {
	out := make([]string, 0, a.ArgvLen)
	for i := range a.Argv {
		out = append(out, string(a.Argv[i].Arg))
	}
	return out
}

// runnerExecRunMessages relays the client's request to the runner as an
// envelope and a body, adding the exec id, the stream ids and the repo path the
// server holds.
//
// A separate function so a test can assert EVERY field survives: one relay site
// for a growing struct is the shape that has silently dropped a new field on
// this project before — runnerGitRequest carries the same note for the same
// reason.
//
// That guard did not catch auth_ticket, and the reason is worth keeping: the
// ticket is not RELAYED from the client's request, it is supplied by the
// server, so a test asking "did every field of req survive?" cannot see it
// missing. It is a parameter rather than something read off req for exactly
// that reason — a caller has to pass it, and one that forgets is a compile
// error rather than a zero. agentProfile is one for the same reason: it is the
// task record's, and with host=0 it is what the runner finds the task's agent's
// place by (exec-place spec P3).
func runnerExecRunMessages(body *protocol.ExecRunBody, req *protocol.ExecRunRequest, execID uint64, repoPath, agentProfile string, dataStreamID, bodyStreamID uint64, authTicket [16]byte, mode *WorkMode) (protocol.RunnerExecRunRequest, protocol.RunnerExecRunBody) {
	env := protocol.RunnerExecRunRequest{
		ExecId:       execID,
		TaskId:       req.TaskId,
		StreamId:     dataStreamID,
		BodyStreamId: bodyStreamID,
	}
	env.SetShellLine(req.ShellLine())
	env.SetSshdParent(req.SshdParent())
	env.SetStdinEnabled(req.StdinEnabled())
	env.SetPty(req.Pty())
	env.SetHost(req.Host())
	present, noWorktree, _ := modeBits(mode)
	env.SetModePresent(present)
	env.SetNoWorktree(noWorktree)
	rb := protocol.RunnerExecRunBody{AuthTicket: authTicket, Argv: body.Argv}
	rb.SetRepoPath([]byte(repoPath))
	rb.SetTerm(body.Term)
	rb.SetAgentProfile([]byte(agentProfile))
	return env, rb
}

// execBodyMax is the most the server reads of an exec's command: Linux's usual
// total ARG_MAX, so no command a runner's OS would run is refused here first,
// and a bound, because an unbounded read is a free allocation.
const execBodyMax = 2 << 20

// execBodyStatus maps a failure to read the command body to what the client is
// told: "too large" is actionable, anything else is a body the server could not
// read.
func execBodyStatus(err error) protocol.ExecRunStatus {
	if errors.Is(err, errPayloadTooLarge) {
		return protocol.ExecRunStatus_BodyTooLarge
	}
	return protocol.ExecRunStatus_BadBody
}

// handleExecRunFinished accepts network reports only from the runner that owns
// this exec. Execs can outlive their task, so use the exec's stored assignment.
func (h *TaskHandler) handleExecRunFinished(report gate.RunnerExecReport, fin *protocol.ExecRunFinished) {
	h.onExecRunFinished(report, fin)
}

// onExecRunFinished delivers the outcome to the waiting client and
// deregisters. An unknown id is a no-op: the client may have gone away first,
// taking the registration with it.
func (h *TaskHandler) onExecRunFinished(by gate.ExecEnd, fin *protocol.ExecRunFinished) {
	e, ok := h.removeExec(by, fin.ExecId, fin.Kind, fin.ExitCode)
	if !ok {
		return
	}
	writeExecEvent(e, fin.Kind, fin.ExitCode, string(fin.Detail))
}

// writeExecEvent puts the one ExecEvent on the control stream and closes it.
// The close is what tells a reading client the outcome is complete; there is
// never a second record.
func writeExecEvent(e *execRun, kind protocol.ExecEventKind, code int32, detail string) {
	ev := protocol.ExecEvent{Kind: kind, ExitCode: code}
	ev.Detail = []byte(detail)
	body, err := ev.Append(nil)
	if err != nil {
		slog.Error("exec_run: encode event", "exec_id", e.execID, "err", err)
		// EOF anyway: a client blocked on this stream would otherwise wait out
		// its whole deadline for bytes that are never coming.
		_ = e.control.AppendData(true)
		return
	}
	// Body then EOF, exactly as handleExecRunList writes its rows. NOT Close():
	// the EOF frame IS the end-of-outcome signal, and a separate close would
	// only add the cancel this stream shape exists to avoid.
	if werr := e.control.AppendData(false, body); werr != nil {
		slog.Info("exec_run: client gone before the outcome landed", "exec_id", e.execID)
	}
	if werr := e.control.AppendData(true); werr != nil {
		slog.Info("exec_run: client gone before the outcome EOF landed", "exec_id", e.execID)
	}
}

// handleExecRunList reports the running execs the caller may be told about
// (visibleExecRuns: the reach of exec_run or exec_tap, not task visibility).
// The rows travel on their own send stream rather than inline, as
// ListPortForwards' and ls' do: a listing whose rows carry whole argvs has no
// bound that fits a UDP path MTU.
func (h *TaskHandler) handleExecRunList(conn ConnHandle, requestID uint32, p gate.Principal, filter protocol.TaskID) {
	respond := func(streamID uint64) {
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_ExecRunList, RequestId: requestID}
		resp.SetExecRunList(protocol.ExecRunListResponse{StreamId: streamID})
		out := resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})
		conn.SendMessage(out) //nolint:errcheck
	}

	var body protocol.ExecRunListBody
	body.SetExecs(h.visibleExecRuns(p, filter))

	bodyBytes, err := body.EncodeCopy(nil)
	if err != nil {
		slog.Error("ExecRunList: encode body failed", "err", err)
		respond(0)
		return
	}
	stream := conn.CreateSendStream()
	if stream == nil {
		respond(0)
		return
	}
	if werr := stream.AppendData(false, bodyBytes); werr != nil {
		slog.Warn("ExecRunList: stream write failed", "err", werr)
		_ = stream.Close()
		respond(0)
		return
	}
	if werr := stream.AppendData(true); werr != nil {
		slog.Warn("ExecRunList: stream EOF failed", "err", werr)
		_ = stream.Close()
		respond(0)
		return
	}
	respond(uint64(stream.ID()))
}

// visibleExecRuns returns the registrations p may be told about.
//
// The request needs no bit of its own, but a row is bounded by gate's
// ExecListed — the scope of the exec's place bit or exec_tap — not by task visibility: a
// row carries the argv (a value passed on the command line, a token among
// them) and the origin of the exec, and seeing a task is not a grant to read
// what it runs. What `ls` shows of an exec is its count (execs=N), which needs
// neither.
func (h *TaskHandler) visibleExecRuns(p gate.Principal, filter protocol.TaskID) []protocol.ExecRunInfo {
	taskFilter := ""
	if filter.Id != ([16]byte{}) {
		taskFilter = hex.EncodeToString(filter.Id[:])
	}
	out := make([]protocol.ExecRunInfo, 0, 8)
	for _, e := range h.execs().list(taskFilter) {
		if !h.execVisibleTo(p, e) {
			continue
		}
		out = append(out, execRunInfo(e))
	}
	return out
}

// execVisibleTo reports whether p may be told about e. Factored out of the
// listing so execs.status gates delivery with the SAME predicate — a
// subscriber must not be told about an exec the listing would deny, which is
// the rule publishConnEvent already states for conns.
func (h *TaskHandler) execVisibleTo(p gate.Principal, e *execRun) bool {
	return p.ExecListed(execFacts(e))
}

// execRunInfo renders one registration for the listing.
func execRunInfo(e *execRun) protocol.ExecRunInfo {
	info := protocol.ExecRunInfo{
		ExecId:        e.execID,
		StartedUnixMs: uint64(e.startedAt.UnixMilli()),
		OriginKind:    e.clientKind,
	}
	if raw, err := hex.DecodeString(e.taskIDHex); err == nil && len(raw) == 16 {
		copy(info.TaskId.Id[:], raw)
	}
	var argv protocol.ExecArgv
	for _, a := range e.argv {
		var one protocol.ExecArg
		one.SetArg([]byte(a))
		argv.Argv = append(argv.Argv, one)
	}
	argv.ArgvLen = uint16(len(argv.Argv))
	info.Argv = argv
	info.SetOriginCid([]byte(e.clientCID.String()))
	info.StdinBytes, info.StdoutBytes, info.StderrBytes, info.LastActivityUnixMs = e.counters()
	info.Taps = e.tapCount()
	info.SetPty(e.pty)
	info.SetHost(e.host)
	if e.action != nil {
		info.SetActionPresent(true)
		info.SetActionId(protocol.ActionID{Id: e.action.id})
		info.SetActionRevision(e.action.revision)
		info.SetActionName([]byte(e.action.name))
	}
	return info
}

// handleExecRunKill stops one.
//
// Gated on the bit of the exec's place (exec_run, or exec_host for one opened
// on the host) against the TARGET TASK rather than on who started it: the
// bit that authorizes running commands in a tree authorizes stopping them, and
// requiring `cancel` instead would leave a holder able to start what it cannot
// stop. An out-of-scope target is reported as absent, because answering
// "denied" would confirm that an exec the caller may not see exists.
func (h *TaskHandler) handleExecRunKill(p gate.Principal, req *protocol.ExecRunKillRequest) protocol.ExecRunKillResponse {
	// The check (the place's bit against the exec's task, for what it was
	// started with) is RequireExec's; the effects touch only the exec it admitted.
	permit, v := p.RequireExec(req.ExecId)
	if v.Kind != gate.Allowed {
		return protocol.ExecRunKillResponse{Status: protocol.ExecRunStatus_NotFound}
	}
	by := gate.EndExec(permit)
	e, still := h.removeExec(by, req.ExecId, protocol.ExecEventKind_Killed, -1)
	if !still {
		return protocol.ExecRunKillResponse{Status: protocol.ExecRunStatus_NotFound}
	}
	h.stopExecOnRunner(by, e, "exec kill")
	// The client is told regardless: it asked for a stop and the registration
	// is gone either way, so leaving it waiting on a runner that may never
	// answer would be the worse failure.
	writeExecEvent(e, protocol.ExecEventKind_Killed, -1, "killed by exec kill")
	return protocol.ExecRunKillResponse{Status: protocol.ExecRunStatus_Ok}
}

// stopExecOnRunner asks the runner to cancel a child. The caller has already
// dropped the registration; this is the half that reaches the process.
//
// It needs its own request rather than a stream close: closing the exec's
// stream does NOT stop the child — the runner's frame pump reads the EOF and
// ends its input goroutine while the process runs on. Same reason
// ClosePortForward exists.
func (h *TaskHandler) stopExecOnRunner(by gate.ExecEnd, e *execRun, why string) {
	if by == nil || !by.CoversExec(execFacts(e)) {
		slog.Error("exec_run: stop without a permit covering the exec", "exec_id", e.execID, "why", why)
		return
	}
	runner, ok := h.Registry.GetByIdentity(e.runnerID)
	if !ok || runner.Conn == nil {
		slog.Info("exec_run: runner gone, cannot stop the child", "exec_id", e.execID, "why", why)
		return
	}
	rreq := protocol.RunnerRequest{Kind: protocol.RunnerRequestType_CloseExecRun}
	rreq.SetCloseExecRun(protocol.CloseExecRunRequest{ExecId: e.execID})
	if err := sendRunnerRequest(runner.Conn, &rreq); err != nil {
		slog.Error("exec_run: close request to runner failed", "exec_id", e.execID, "why", why, "err", err)
	}
}

// DropExecRunsForConn kills every exec this connection started, and is what
// makes "an exec dies with its caller" true rather than merely intended.
//
// Nothing else can do it. The client's data stream ending is NOT the signal —
// see stopExecOnRunner — and a client that dies abruptly closes nothing at all:
// SIGKILL, or the SIGHUP a terminal sends its foreground group when its window
// is closed.
//
// Verified live before this existed: SIGINT to a `harness-cli exec … -- sh -c
// 'sleep 121'` left the registration in `exec ls` and the `sleep` running under
// the runner indefinitely. Same hook, same reason and the same live symptom as
// DropPortForwardsForConn, which sits beside this one in handleConnection's
// teardown.
//
// No outcome is written back: the stream it would go on belongs to the
// connection that just died.
func (h *TaskHandler) DropExecRunsForConn(connID objproto.ConnectionID, gen uint64) {
	// Marked FIRST: an open still in flight for this connection registers
	// after this point only to be refused, and one that registered before it
	// is in the list below.
	h.execs().markConnGone(connID, gen)
	gone, ok := gate.OnConnGone(gateFacts{h}, connID, gen)
	if !ok {
		slog.Error("exec_run: drop for a connection that still has an identity", "cid", connID)
		return
	}
	for _, e := range h.execs().list("") {
		if e.clientCID != connID || e.clientGen != gen {
			continue
		}
		if _, still := h.removeExec(gone, e.execID, protocol.ExecEventKind_Killed, -1); !still {
			continue
		}
		h.stopExecOnRunner(gone, e, "client disconnected")
	}
}

// DropExecRunsForRunner ends every exec opened on a runner connection that has
// ended, and tells each one's client: killed, -1.
//
// The runner cannot report these itself. One killed with SIGKILL (or cut off
// by the network) sends no exec_run_finished and no wire close, so the
// client's `exec` sat on its outcome stream for good (TestRunnerKillEndsExec:
// still parked 10s after the SIGKILL, its child's first line printed and
// nothing after it). `forward -L` did not have this problem: the task fails
// with its runner and its forwards end with it, but an exec is not part of the
// task's run and nothing ended it.
//
// Its data stream is on the dead connection too, so a runner that reconnects
// cannot resume it: killed is what happened from where the client stands. The
// stop request still goes out, and reaches a runner that came back on a new
// connection while the child runs on; a dead runner is logged and skipped.
func (h *TaskHandler) DropExecRunsForRunner(runnerConn objproto.ConnectionID) {
	gone, ok := gate.OnRunnerGone(gateFacts{h}, runnerConn)
	if !ok {
		slog.Error("exec_run: runner drop for a connection that still carries a current runner", "cid", runnerConn)
		return
	}
	cid := runnerConn.String()
	for _, e := range h.execs().list("") {
		if e.runnerCID != cid {
			continue
		}
		if _, still := h.removeExec(gone, e.execID, protocol.ExecEventKind_Killed, -1); !still {
			continue
		}
		h.stopExecOnRunner(gone, e, "runner disconnected")
		writeExecEvent(e, protocol.ExecEventKind_Killed, -1, "runner disconnected")
		// The client reads its outcome only once its data stream has ended,
		// and the splice ends that only when BOTH directions have: the
		// runner's has (its connection is gone), but the client's half is
		// open until the client finishes — which it is waiting to do. Close
		// it here, after the outcome is written, so the client reads both.
		if e.data != nil {
			_ = e.data.CloseBoth()
		}
	}
}
