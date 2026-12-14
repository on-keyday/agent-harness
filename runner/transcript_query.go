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
	}
	return res
}

// noTranscriptStoreMsg: no profile names a store the helper knows.
const noTranscriptStoreMsg = "no profile on this runner names a transcript store (--agent-transcript-store; preset key transcriptStore) — a slot restarted with an argv from before transcripts needs a restart through its unit"

// helperOps is the wire op each helper op answers.
var helperOps = map[protocol.TranscriptOp]transcriptproto.Op{
	protocol.TranscriptOp_Sessions: transcriptproto.OpSessions,
	protocol.TranscriptOp_Files:    transcriptproto.OpFiles,
	protocol.TranscriptOp_Get:      transcriptproto.OpGet,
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

	// The task's directory, and whether it is shared (B-D2): a worktree is the
	// task's alone; a --no-worktree task ran in the repo itself.
	dir := filepath.Join(repo, ".harness-worktrees", hex.EncodeToString(req.TaskId.Id[:]))
	shared := false
	if s.modeFor(repo, req.ModePresent(), req.NoWorktree(), false).noWorktree {
		dir, shared = repo, true
	}
	if shared && !req.IncludeShared() {
		if op == protocol.TranscriptOp_Sessions {
			res := transcriptFail(op, protocol.TranscriptStatus_Ok,
				"this task ran in the shared repo directory, so its sessions are listed only to a caller holding exec_run on it")
			return res, nil
		}
		return transcriptFail(op, protocol.TranscriptStatus_NoSuchSession, "a shared session needs exec_run"), nil
	}

	stores := s.Profiles.TranscriptStores()
	if len(stores) == 0 {
		return transcriptFail(op, protocol.TranscriptStatus_StoreError, noTranscriptStoreMsg), nil
	}
	if op != protocol.TranscriptOp_Sessions && session == "" {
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
	resp, body, err := askTranscriptHelper(ctx, helper, s.transcriptEnv, transcriptproto.Request{
		Op: hop, Dir: dir, Session: session, File: file, Stores: stores,
	})
	if err != nil {
		return transcriptFail(op, protocol.TranscriptStatus_StoreError, err.Error()), nil
	}
	if resp.Status == transcriptproto.StatusNoStore {
		return transcriptFail(op, protocol.TranscriptStatus_StoreError, noTranscriptStoreMsg), nil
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
	}
	return res, body
}
