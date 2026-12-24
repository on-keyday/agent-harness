package server

import (
	"encoding/hex"
	"log/slog"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// handleTranscript answers transcript_list, transcript_get,
// transcript_messages, transcript_timing and transcript_usage (pillar B,
// docs/superpowers/specs/2026-11-14-pillar-b-transcripts-design.md).
//
// The bit (transcript_read) is enforced centrally via authority.CentralCap; the TARGET
// is gated here against the bit's own scope, so a task out of scope answers
// no_such_task, as git_query does. A --no-worktree task's directory is the
// repo itself, and its sessions are read under the same bit (2026-12-20
// amendment to B-D2). The answer is never parsed here: it is
// spliced from the runner's stream to the caller's, as git queries are.
func (h *TaskHandler) handleTranscript(who caller, conn ConnHandle, target gate.TaskPermit, req *protocol.TaskControlRequest) {
	resp := protocol.TaskControlResponse{Kind: req.Header.Kind, RequestId: req.Header.RequestId}
	var (
		taskID        protocol.TaskID
		op            protocol.TranscriptOp
		session, file []byte
		params        transcriptParams
	)
	switch req.Header.Kind {
	case protocol.TaskControlKind_TranscriptList:
		r := req.TranscriptList()
		if r == nil {
			slog.Error("TaskHandler: TranscriptList variant is nil")
			return
		}
		taskID, session, op = r.TaskId, r.Session, protocol.TranscriptOp_Sessions
		if len(session) > 0 {
			op = protocol.TranscriptOp_Files
		}
	case protocol.TaskControlKind_TranscriptGet:
		r := req.TranscriptGet()
		if r == nil {
			slog.Error("TaskHandler: TranscriptGet variant is nil")
			return
		}
		taskID, session, file, op = r.TaskId, r.Session, r.File, protocol.TranscriptOp_Get
	case protocol.TaskControlKind_TranscriptMessages:
		r := req.TranscriptMessages()
		if r == nil {
			slog.Error("TaskHandler: TranscriptMessages variant is nil")
			return
		}
		taskID, session, op, params.messages = r.TaskId, r.Session, protocol.TranscriptOp_Messages, &r.Params
	case protocol.TaskControlKind_TranscriptTiming:
		r := req.TranscriptTiming()
		if r == nil {
			slog.Error("TaskHandler: TranscriptTiming variant is nil")
			return
		}
		taskID, session, op, params.timing = r.TaskId, r.Session, protocol.TranscriptOp_Timing, &r.Params
	case protocol.TaskControlKind_TranscriptUsage:
		r := req.TranscriptUsage()
		if r == nil {
			slog.Error("TaskHandler: TranscriptUsage variant is nil")
			return
		}
		taskID, session, op = r.TaskId, r.Session, protocol.TranscriptOp_Usage
	default:
		return
	}
	out := protocol.TranscriptResponse{Status: protocol.TranscriptStatus_NoSuchTask}
	// A name past the bounds answers the status the runner would give, before
	// a relay that could not fit one datagram (Task 5 review, I2).
	// The gate admitted transcript_read and the task in its scope.
	switch {
	case len(session) > protocol.TranscriptSessionMax:
		out.Status = protocol.TranscriptStatus_NoSuchSession
	case len(file) > protocol.TranscriptFileMax:
		out.Status = protocol.TranscriptStatus_NoSuchFile
	default:
		stores, v := who.RequireTranscriptStores(target, req.Header.Kind)
		if v.Kind == gate.Allowed {
			out = h.transcriptQuery(conn, target, taskID, op, session, file, params, stores, who.RunnerView())
		}
	}
	h.withholdAsked(who.RunnerView(), &out.AnsweredBy)
	switch req.Header.Kind {
	case protocol.TaskControlKind_TranscriptList:
		resp.SetTranscriptList(out)
	case protocol.TaskControlKind_TranscriptMessages:
		resp.SetTranscriptMessages(out)
	case protocol.TaskControlKind_TranscriptTiming:
		resp.SetTranscriptTiming(out)
	case protocol.TaskControlKind_TranscriptUsage:
		resp.SetTranscriptUsage(out)
	default:
		resp.SetTranscriptGet(out)
	}
	conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
}

// transcriptQuery forwards one request to the task's assigned runner and
// bridges the two streams, like handleGitQuery. Statuses here cover only what
// the server decides alone; the runner's answer arrives on the stream.
//
// rv decides, per row, whether a merged row may carry its runner's identity
// (withholdAsked does the same for the response).
func (h *TaskHandler) transcriptQuery(conn ConnHandle, target gate.TaskPermit, taskID protocol.TaskID, op protocol.TranscriptOp, session, file []byte, params transcriptParams, stores gate.TranscriptStores, rv gate.RunnerView) protocol.TranscriptResponse {
	fail := func(s protocol.TranscriptStatus) protocol.TranscriptResponse {
		return protocol.TranscriptResponse{Status: s}
	}
	idHex := hex.EncodeToString(taskID.Id[:])
	task, ok := taskFor(h, target)
	if !ok {
		return fail(protocol.TranscriptStatus_NoSuchTask)
	}
	// The task's assigned runner (B-D6), or once that is gone the runners a
	// resume would place it on (Amendment 2): the stores are the host's, not
	// the process's. A resumed task waiting in the queue has none and answers
	// runner_offline until it is placed again.
	runners, answer := readRunnersOf(h, target, task)
	switch answer {
	case ReadOffline:
		return fail(protocol.TranscriptStatus_RunnerOffline)
	case ReadAmbiguous:
		return fail(protocol.TranscriptStatus_RunnerAmbiguous)
	}
	// A runner from before pillar B would drop the connection over an
	// unknown request type: never send it one.
	//
	// A runner from before TranscriptOp.messages (or .timing, .usage) answers it
	// with a header a client cannot tell from a cut stream: it is asked only
	// by one that says it answers it, and runner_unsupported names the skew
	// otherwise.
	//
	// One from before stores_present would ignore the bit and read every store,
	// so a restricted request goes only to a runner that says it honours it.
	_, limited := stores.Limited()
	var asked []RunnerEntry
	for _, r := range runners {
		if r.Transcripts && runnerAnswersTranscriptOp(r, op) && (!limited || r.TranscriptStores) {
			asked = append(asked, r)
		}
	}
	if len(asked) == 0 {
		return fail(protocol.TranscriptStatus_RunnerUnsupported)
	}
	if conn == nil {
		slog.Error("transcript: nil client conn (programmer error)")
		return fail(protocol.TranscriptStatus_InternalError)
	}
	clientStream := conn.CreateBidirectionalStream()
	if clientStream == nil {
		return fail(protocol.TranscriptStatus_InternalError)
	}
	request := func(streamID uint64) *protocol.RunnerRequest {
		rreq := protocol.RunnerRequest{Kind: protocol.RunnerRequestType_Transcript}
		rreq.SetTranscript(runnerTranscriptRequest(taskID, op, session, file, params, stores, task.RepoPath, streamID, task.recordedMode()))
		return &rreq
	}
	okResp := protocol.TranscriptResponse{Status: protocol.TranscriptStatus_Ok, StreamId: uint64(clientStream.ID()), AnsweredBy: answeredBy(answer, asked...)}
	if len(asked) > 1 {
		go transcriptFanout(clientStream, asked, op, request, rv, idHex)
		return okResp
	}
	runner := asked[0]
	runnerStream := runner.Conn.CreateBidirectionalStream()
	if runnerStream == nil {
		_ = clientStream.CloseBoth()
		return fail(protocol.TranscriptStatus_InternalError)
	}
	if err := sendRunnerRequest(runner.Conn, request(uint64(runnerStream.ID()))); err != nil {
		_ = clientStream.CloseBoth()
		_ = runnerStream.CloseBoth()
		slog.Error("transcript: send to runner failed", "task_id", idHex, "err", err)
		return fail(protocol.TranscriptStatus_InternalError)
	}
	go spliceBidiHalfClose(clientStream, runnerStream, idHex)
	return okResp
}

// runnerAnswersTranscriptOp: r's hello says it answers op. Every runner with
// transcripts answers sessions, files and get.
func runnerAnswersTranscriptOp(r RunnerEntry, op protocol.TranscriptOp) bool {
	switch op {
	case protocol.TranscriptOp_Messages:
		return r.TranscriptMessages
	case protocol.TranscriptOp_Timing:
		return r.TranscriptTiming
	case protocol.TranscriptOp_Usage:
		return r.TranscriptUsage
	}
	return true
}

// transcriptParams are the op's own parameters, at most one set: messages'
// for op messages, timing's for op timing.
type transcriptParams struct {
	messages *protocol.TranscriptMessagesParams
	timing   *protocol.TranscriptTimingParams
}

// runnerTranscriptRequest builds the runner's request: one relay site for a
// struct that may grow, so a test asserts every field reaches it.
func runnerTranscriptRequest(taskID protocol.TaskID, op protocol.TranscriptOp, session, file []byte, params transcriptParams, stores gate.TranscriptStores, repoPath string, streamID uint64, mode *WorkMode) protocol.RunnerTranscriptRequest {
	r := protocol.RunnerTranscriptRequest{TaskId: taskID, StreamId: streamID, Op: op}
	present, noWorktree, _ := modeBits(mode)
	r.SetModePresent(present)
	r.SetNoWorktree(noWorktree)
	r.SetRepoPath([]byte(repoPath))
	r.SetSession(session)
	r.SetFile(file)
	if params.messages != nil {
		r.SetMessages(*params.messages)
	}
	if params.timing != nil {
		r.SetTiming(*params.timing)
	}
	if kinds, limited := stores.Limited(); limited {
		r.SetStoresPresent(true)
		r.SetStores(authority.StoreSetToWire(kinds))
	}
	return r
}
