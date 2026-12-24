package runner

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"path/filepath"

	"github.com/on-keyday/agent-harness/peer"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/runner/transcriptproto"
	"github.com/on-keyday/objtrsf/trsf"
)

// handleTranscript answers one transcript request on the stream the server
// allocated, shaped like handleGitQuery: wait for the stream, always write an
// answer, always close.
func (s *Session) handleTranscript(ctx context.Context, req *protocol.RunnerTranscriptRequest) {
	log := s.logger()
	stream := peer.WaitForBidirectionalStream(ctx, s.Streams, trsf.StreamID(req.StreamId))
	if stream == nil {
		log.Error("transcript: stream not visible", "stream_id", req.StreamId)
		return
	}
	defer stream.CloseBoth()
	if err := s.writeTranscriptAnswer(ctx, req, stream); err != nil {
		log.Error("transcript: write answer", "err", err)
		return
	}
	if err := stream.AppendData(true); err != nil {
		log.Error("transcript: half-close", "err", err)
	}
}

// writeTranscriptAnswer writes the TranscriptResult header and, for a get,
// the bytes after it. A file is copied in chunks, never held whole.
func (s *Session) writeTranscriptAnswer(ctx context.Context, req *protocol.RunnerTranscriptRequest, w io.Writer) error {
	res, body := s.transcriptAnswer(ctx, req)
	hdr, err := res.Append(nil)
	if err != nil {
		if body != nil {
			body.Close()
		}
		return err
	}
	if _, err := w.Write(hdr); err != nil {
		if body != nil {
			body.Close()
		}
		return err
	}
	if body == nil {
		return nil
	}
	defer body.Close()
	_, err = io.CopyBuffer(w, body, make([]byte, 64<<10))
	return err
}

func transcriptFail(op protocol.TranscriptOp, st protocol.TranscriptStatus, msg string) protocol.TranscriptResult {
	res := protocol.TranscriptResult{Status: st, Op: op}
	res.SetMessage([]byte(msg))
	switch op {
	case protocol.TranscriptOp_Sessions:
		res.SetSessions(protocol.TranscriptSessionsBody{})
	case protocol.TranscriptOp_Files:
		res.SetFiles(protocol.TranscriptFilesBody{})
	case protocol.TranscriptOp_Get:
		res.SetGet(protocol.TranscriptGetBody{})
	case protocol.TranscriptOp_Messages:
		res.SetMessages(protocol.TranscriptMessagesBody{})
	case protocol.TranscriptOp_Timing:
		res.SetTiming(protocol.TranscriptTimingBody{})
	case protocol.TranscriptOp_Usage:
		res.SetUsage(protocol.TranscriptUsageBody{})
	}
	return res
}

// transcriptTimingBody is a helper's timing answer as the wire carries it.
// The helper bounds every list (transcriptproto's Timing* constants); a
// longer one is a helper this runner does not match, not something to cut.
func transcriptTimingBody(resp transcriptproto.Response) (protocol.TranscriptTimingBody, error) {
	var b protocol.TranscriptTimingBody
	b.SetAgent([]byte(resp.Agent))
	b.SetSession([]byte(resp.Session))
	t := resp.Timing
	if t == nil {
		return b, fmt.Errorf("the transcript helper answered a timing request without its timing")
	}
	if t.Unsupported {
		b.Support = protocol.TranscriptTimingSupport_AgentUnsupported
		b.ReadNs = uint64(max(t.ReadNs, 0))
		b.SetTools(nil)
		b.SetTop(nil)
		return b, nil
	}
	if len(t.Tools) > transcriptproto.TimingMaxTools || len(t.Top) > transcriptproto.TimingMaxTop {
		return b, fmt.Errorf("the transcript helper answered %d tools and %d calls, past this runner's bounds (%d, %d)",
			len(t.Tools), len(t.Top), transcriptproto.TimingMaxTools, transcriptproto.TimingMaxTop)
	}
	ns := func(v int64) uint64 { return uint64(max(v, 0)) }
	b.Support = protocol.TranscriptTimingSupport_Measured
	b.FirstNs, b.LastNs, b.ReadNs = ns(t.FirstNs), ns(t.LastNs), ns(t.ReadNs)
	b.ToolNs, b.ModelNs, b.GapNs = ns(t.ToolNs), ns(t.ModelNs), ns(t.GapNs)
	b.Calls, b.OpenCalls = uint32(t.Calls), uint32(t.OpenCalls)
	b.ToolsOmitted = uint32(t.ToolsOmitted)
	tools := make([]protocol.TranscriptTimingTool, 0, len(t.Tools))
	for _, x := range t.Tools {
		var row protocol.TranscriptTimingTool
		if !row.SetName([]byte(x.Name)) {
			return b, fmt.Errorf("the transcript helper answered a tool name of %d bytes, past the wire's bound", len(x.Name))
		}
		row.Count = uint32(x.Count)
		row.TotalNs = ns(x.TotalNs)
		tools = append(tools, row)
	}
	b.SetTools(tools)
	top := make([]protocol.TranscriptTimingCall, 0, len(t.Top))
	for _, c := range t.Top {
		var row protocol.TranscriptTimingCall
		if !row.SetName([]byte(c.Name)) {
			return b, fmt.Errorf("the transcript helper answered a tool name of %d bytes, past the wire's bound", len(c.Name))
		}
		row.StartNs, row.DurationNs = ns(c.StartNs), ns(c.DurationNs)
		row.SetOpen(c.Open)
		row.ArgsSize = uint32(c.ArgsSize)
		if !row.SetArgs([]byte(c.Args)) {
			return b, fmt.Errorf("the transcript helper answered a call's arguments of %d bytes, past the wire's bound", len(c.Args))
		}
		top = append(top, row)
	}
	b.SetTop(top)
	return b, nil
}

// transcriptMessagesBody is a helper's messages answer as the wire carries it.
func transcriptMessagesBody(resp transcriptproto.Response) (protocol.TranscriptMessagesBody, error) {
	var b protocol.TranscriptMessagesBody
	b.SetAgent([]byte(resp.Agent))
	b.SetSession([]byte(resp.Session))
	b.SetTruncated(resp.Truncated)
	b.TotalSize = uint64(resp.TotalSize)
	rows := make([]protocol.TranscriptMessage, 0, len(resp.Messages))
	for _, m := range resp.Messages {
		var row protocol.TranscriptMessage
		known := false
		for _, r := range transcriptRoles {
			if r.name == m.Role {
				row.Role, known = r.role, true
			}
		}
		if !known {
			return b, fmt.Errorf("the transcript helper answered role %q, which this runner does not know", m.Role)
		}
		row.SetName([]byte(m.Name))
		row.TimeNs = uint64(max(m.TimeNs, 0))
		row.Size = uint64(m.Size)
		row.SetText([]byte(m.Text))
		rows = append(rows, row)
	}
	b.SetMessages(rows)
	return b, nil
}

// noTranscriptStoreMsg: no profile names a store the helper knows.
const noTranscriptStoreMsg = "no profile on this runner names a transcript store (--agent-transcript-store; preset key transcriptStore) — a slot restarted with an argv from before transcripts needs a restart through its unit"

// noPermittedStoreMsg: the runner has stores, none the caller may read. It
// does not name them.
const noPermittedStoreMsg = "no transcript store on this runner is one your transcript_read condition names (harness-cli whoami shows it)"

// permittedStores is the stores whose kind want names; nil want names none.
func permittedStores(stores []transcriptproto.Store, want *protocol.StoreSetCondition) []transcriptproto.Store {
	var out []transcriptproto.Store
	if want == nil {
		return nil
	}
	for _, s := range stores {
		for _, w := range want.Stores {
			if s.Kind == string(w.Bytes) {
				out = append(out, s)
				break
			}
		}
	}
	return out
}

// helperOps is the wire op each helper op answers.
var helperOps = map[protocol.TranscriptOp]transcriptproto.Op{
	protocol.TranscriptOp_Sessions: transcriptproto.OpSessions,
	protocol.TranscriptOp_Files:    transcriptproto.OpFiles,
	protocol.TranscriptOp_Get:      transcriptproto.OpGet,
	protocol.TranscriptOp_Messages: transcriptproto.OpMessages,
	protocol.TranscriptOp_Timing:   transcriptproto.OpTiming,
	protocol.TranscriptOp_Usage:    transcriptproto.OpUsage,
}

// transcriptRoles pairs each wire role with the helper's name for it, in the
// enum's order. The roles are shared by every store; which a client asks for
// is the client's, so the runner only translates.
var transcriptRoles = []struct {
	role protocol.TranscriptRole
	name string
	in   func(*protocol.TranscriptRoles) bool
	set  func(*protocol.TranscriptRoles)
}{
	{protocol.TranscriptRole_Assistant, "assistant", (*protocol.TranscriptRoles).Assistant, func(r *protocol.TranscriptRoles) { r.SetAssistant(true) }},
	{protocol.TranscriptRole_User, "user", (*protocol.TranscriptRoles).User, func(r *protocol.TranscriptRoles) { r.SetUser(true) }},
	{protocol.TranscriptRole_ToolUse, "tool_use", (*protocol.TranscriptRoles).ToolUse, func(r *protocol.TranscriptRoles) { r.SetToolUse(true) }},
	{protocol.TranscriptRole_ToolResult, "tool_result", (*protocol.TranscriptRoles).ToolResult, func(r *protocol.TranscriptRoles) { r.SetToolResult(true) }},
	{protocol.TranscriptRole_Thinking, "thinking", (*protocol.TranscriptRoles).Thinking, func(r *protocol.TranscriptRoles) { r.SetThinking(true) }},
}

// helperStatuses is the wire status each helper status answers with.
// StatusNoStore and StatusBadRequest are not here: the first has its own
// message, and the second is a fault between runner and helper.
var helperStatuses = map[transcriptproto.Status]protocol.TranscriptStatus{
	transcriptproto.StatusOK:            protocol.TranscriptStatus_Ok,
	transcriptproto.StatusNoSuchSession: protocol.TranscriptStatus_NoSuchSession,
	transcriptproto.StatusNoSuchFile:    protocol.TranscriptStatus_NoSuchFile,
	transcriptproto.StatusStoreError:    protocol.TranscriptStatus_StoreError,
}

// transcriptAnswer checks the request, resolves the task's directory and the
// stores this runner's profiles name, and has the transcript helper read them
// (B-D1, B-D2, B-D8). What a store holds and how it is read is the helper's
// (runner/transcriptproto); this keeps what is about the task and the wire.
func (s *Session) transcriptAnswer(ctx context.Context, req *protocol.RunnerTranscriptRequest) (protocol.TranscriptResult, io.ReadCloser) {
	op := req.Op
	repo := string(req.RepoPath)
	if s.rootsConfigured() && !s.heldOrRoot(repo, hex.EncodeToString(req.TaskId.Id[:])) {
		return transcriptFail(op, protocol.TranscriptStatus_StoreError, "repo "+repo+" is not one of this runner's roots"), nil
	}
	session, file := string(req.Session), string(req.File)
	if len(session) > protocol.TranscriptSessionMax {
		return transcriptFail(op, protocol.TranscriptStatus_NoSuchSession, "session id too long"), nil
	}
	if len(file) > protocol.TranscriptFileMax {
		return transcriptFail(op, protocol.TranscriptStatus_NoSuchFile, "file name too long"), nil
	}

	// The task's directory: its worktree, or for a --no-worktree task the repo
	// itself, where other sessions run in the repo are recorded too. Either is
	// read under transcript_read on the task alone (2026-12-20 amendment);
	// shared only marks the rows of the repo itself.
	dir := filepath.Join(repo, ".harness-worktrees", hex.EncodeToString(req.TaskId.Id[:]))
	shared := false
	if s.modeFor(repo, req.ModePresent(), req.NoWorktree(), false).noWorktree {
		dir, shared = repo, true
	}

	// The profiles in use now, so a store added to one is read for the tasks
	// already recorded, and the task's own, so removing one hides nothing
	// (agents-reload spec A12).
	stores := s.profilesNowAndOf(hex.EncodeToString(req.TaskId.Id[:])).TranscriptStores()
	if len(stores) == 0 {
		return transcriptFail(op, protocol.TranscriptStatus_StoreError, noTranscriptStoreMsg), nil
	}
	// The helper reads the stores it is given and no other, the choice of the
	// newest session included, so this is the whole restriction.
	if req.StoresPresent() {
		if stores = permittedStores(stores, req.Stores()); len(stores) == 0 {
			return transcriptFail(op, protocol.TranscriptStatus_StoreError, noPermittedStoreMsg), nil
		}
	}
	// A messages or timing request without a session reads the newest one; a
	// usage request, every one that is the task's.
	if (op == protocol.TranscriptOp_Files || op == protocol.TranscriptOp_Get) && session == "" {
		return transcriptFail(op, protocol.TranscriptStatus_NoSuchSession, "no session named"), nil
	}
	hop, ok := helperOps[op]
	if !ok {
		return transcriptFail(op, protocol.TranscriptStatus_InternalError, fmt.Sprintf("unknown op %v", op)), nil
	}

	helper, err := ResolveTranscriptHelper(s.TranscriptHelper)
	if err != nil {
		return transcriptFail(op, protocol.TranscriptStatus_StoreError,
			"transcript helper not found (`make build` writes bin/"+TranscriptHelperName+"; --transcript-helper names another): "+err.Error()), nil
	}
	hreq := transcriptproto.Request{Op: hop, Dir: dir, Session: session, File: file, Stores: stores}
	if p := req.Messages(); p != nil {
		hreq.Last = int(p.Last)
		for _, r := range transcriptRoles {
			if r.in(&p.Roles) {
				hreq.Roles = append(hreq.Roles, r.name)
			}
		}
	}
	if p := req.Timing(); p != nil {
		hreq.Top = int(p.Top)
	}
	hreq.Newest = op == protocol.TranscriptOp_Usage && shared
	resp, body, err := askTranscriptHelper(ctx, helper, s.transcriptEnv, hreq)
	if err != nil {
		return transcriptFail(op, protocol.TranscriptStatus_StoreError, err.Error()), nil
	}
	if resp.Status == transcriptproto.StatusNoStore {
		return transcriptFail(op, protocol.TranscriptStatus_StoreError, noTranscriptStoreMsg), nil
	}
	if hop == transcriptproto.OpMessages && resp.Status == transcriptproto.StatusBadRequest && resp.Message == `unknown op "messages"` {
		return transcriptFail(op, protocol.TranscriptStatus_StoreError,
			"the transcript helper "+helper+" predates `transcript get --last` (rebuild it: `make build`; the runner needs no restart)"), nil
	}
	if hop == transcriptproto.OpTiming && resp.Status == transcriptproto.StatusBadRequest && resp.Message == `unknown op "timing"` {
		return transcriptFail(op, protocol.TranscriptStatus_StoreError,
			"the transcript helper "+helper+" predates `transcript time` (rebuild it: `make build`; the runner needs no restart)"), nil
	}
	if hop == transcriptproto.OpUsage && resp.Status == transcriptproto.StatusBadRequest && resp.Message == `unknown op "usage"` {
		return transcriptFail(op, protocol.TranscriptStatus_StoreError,
			"the transcript helper "+helper+" predates `transcript usage` (rebuild it: `make build`; the runner needs no restart)"), nil
	}
	st, ok := helperStatuses[resp.Status]
	if !ok {
		if body != nil {
			body.Close()
		}
		return transcriptFail(op, protocol.TranscriptStatus_InternalError,
			fmt.Sprintf("transcript helper %s answered %s: %s", helper, resp.Status, resp.Message)), nil
	}
	res := transcriptFail(op, st, resp.Message)
	switch op {
	case protocol.TranscriptOp_Sessions:
		var rows []protocol.TranscriptSession
		for _, x := range resp.Sessions {
			var row protocol.TranscriptSession
			row.SetAgent([]byte(x.Agent))
			row.SetId([]byte(x.ID))
			row.CreatedNs = uint64(x.CreatedNs)
			row.UpdatedNs = uint64(x.UpdatedNs)
			row.Size = uint64(x.Size)
			row.SetShared(shared)
			row.SetSizeKnown(x.SizeKnown)
			rows = append(rows, row)
		}
		var b protocol.TranscriptSessionsBody
		b.SetSessions(rows)
		res.SetSessions(b)
	case protocol.TranscriptOp_Files:
		var rows []protocol.TranscriptFile
		for _, f := range resp.Files {
			var row protocol.TranscriptFile
			row.SetName([]byte(f.Name))
			row.Size = uint64(f.Size)
			row.SetSizeKnown(f.SizeKnown)
			rows = append(rows, row)
		}
		var b protocol.TranscriptFilesBody
		b.SetFiles(rows)
		res.SetFiles(b)
	case protocol.TranscriptOp_Get:
		res.SetGet(protocol.TranscriptGetBody{Size: uint64(resp.Size)})
	case protocol.TranscriptOp_Messages:
		b, err := transcriptMessagesBody(resp)
		if err != nil {
			return transcriptFail(op, protocol.TranscriptStatus_InternalError, err.Error()), nil
		}
		res.SetMessages(b)
	case protocol.TranscriptOp_Timing:
		// A failure carries no timing: its arm stays the empty one
		// transcriptFail set, as every other op's does.
		if st != protocol.TranscriptStatus_Ok {
			break
		}
		b, err := transcriptTimingBody(resp)
		if err != nil {
			return transcriptFail(op, protocol.TranscriptStatus_InternalError, err.Error()), nil
		}
		res.SetTiming(b)
	case protocol.TranscriptOp_Usage:
		if st != protocol.TranscriptStatus_Ok {
			break
		}
		b, err := transcriptUsageBody(resp, shared)
		if err != nil {
			return transcriptFail(op, protocol.TranscriptStatus_InternalError, err.Error()), nil
		}
		res.SetUsage(b)
	}
	return res, body
}
