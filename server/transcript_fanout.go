package server

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/trsf"
)

// transcriptFanoutWait bounds each asked runner's answer header. A runner that
// says nothing in time is counted as one that failed, so one hung runner does
// not hold the caller's merged list forever.
const transcriptFanoutWait = 60 * time.Second

// transcriptFanout answers a transcript request from several runners, the
// task's own being offline (pillar B spec, Amendment 2), on client:
//
//   - sessions: every runner is asked at once; the rows of those that answer
//     ok are merged in asked order, each labelled with its runner (its index
//     in ReadRunnerAnswer.asked, and its identity when rv shows it). A runner that
//     answers otherwise adds no rows and its reason goes into the message. No
//     ok answer at all passes the first runner's failure on.
//   - files and get: runners are asked in order and the first ok answer is
//     passed on whole (a get's bytes after its header). None ok passes on the
//     first failure that is not no_such_session / no_such_file, else the first.
//
// request builds the runner request for one runner's stream id.
func transcriptFanout(client trsf.BidirectionalStream, asked []RunnerEntry, op protocol.TranscriptOp, request func(uint64) *protocol.RunnerRequest, rv gate.RunnerView, idHex string) {
	defer client.CloseBoth()
	var res protocol.TranscriptResult
	if op == protocol.TranscriptOp_Sessions {
		res = mergeTranscriptSessions(askAll(asked, request, idHex), asked, rv)
	} else if done := firstOkTranscript(client, asked, op, request, idHex, &res); done {
		return
	}
	hdr, err := res.Append(nil)
	if err != nil {
		slog.Error("transcript: encode merged answer", "task_id", idHex, "err", err)
		return
	}
	if err := client.AppendData(true, hdr); err != nil {
		slog.Warn("transcript: write merged answer", "task_id", idHex, "err", err)
	}
}

// transcriptAnswer is one runner's answer header, or why there is none.
type transcriptAnswer struct {
	res protocol.TranscriptResult
	err error
}

// askAll sends request to every runner at once and reads each answer header.
func askAll(asked []RunnerEntry, request func(uint64) *protocol.RunnerRequest, idHex string) []transcriptAnswer {
	out := make([]transcriptAnswer, len(asked))
	var wg sync.WaitGroup
	for i, r := range asked {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, rd, err := openTranscriptAsk(r, request)
			if err != nil {
				out[i].err = err
				return
			}
			defer st.CloseBoth()
			out[i].res, out[i].err = readTranscriptHeader(rd)
			if out[i].err != nil {
				slog.Warn("transcript: runner answer unreadable", "task_id", idHex, "runner", r.Identity.Hex(), "err", out[i].err)
			}
		}()
	}
	wg.Wait()
	return out
}

// mergeTranscriptSessions is the sessions answer the caller gets from the
// answers of asked, in the same order.
func mergeTranscriptSessions(answers []transcriptAnswer, asked []RunnerEntry, rv gate.RunnerView) protocol.TranscriptResult {
	var rows []protocol.TranscriptSession
	var notes []string
	var failed *protocol.TranscriptResult
	anyOk := false
	for i, a := range answers {
		label := fmt.Sprintf("runner #%d", i+1)
		switch {
		case a.err != nil:
			notes = append(notes, label+": "+a.err.Error())
			if failed == nil {
				failed = &protocol.TranscriptResult{Status: protocol.TranscriptStatus_InternalError}
			}
			continue
		case a.res.Status != protocol.TranscriptStatus_Ok:
			notes = append(notes, label+": "+a.res.Status.String()+messageSuffix(a.res.Message))
			if failed == nil || failed.Status == protocol.TranscriptStatus_InternalError {
				r := a.res
				failed = &r
			}
			continue
		}
		anyOk = true
		if len(a.res.Message) > 0 {
			notes = append(notes, label+": "+string(a.res.Message))
		}
		var id protocol.RunnerID
		if rv.Shows(asked[i].Key) {
			id = asked[i].Identity
		}
		if b := a.res.Sessions(); b != nil {
			for _, s := range b.Sessions {
				s.SetRunnerPresent(true)
				s.SetRunnerIndex(uint8(i))
				s.SetRunner(id)
				rows = append(rows, s)
			}
		}
	}
	out := protocol.TranscriptResult{Status: protocol.TranscriptStatus_Ok, Op: protocol.TranscriptOp_Sessions}
	if !anyOk && failed != nil {
		out.Status = failed.Status
	}
	out.SetMessage([]byte(joinNoteText(notes)))
	var body protocol.TranscriptSessionsBody
	body.SetSessions(rows)
	out.SetSessions(body)
	return out
}

// firstOkTranscript asks asked in order and passes the first ok answer on to
// client whole, reporting true once it has (or once client failed). Otherwise
// *res is the failure to send.
func firstOkTranscript(client trsf.BidirectionalStream, asked []RunnerEntry, op protocol.TranscriptOp, request func(uint64) *protocol.RunnerRequest, idHex string, res *protocol.TranscriptResult) bool {
	var first, firstOther *protocol.TranscriptResult
	var notes []string
	for i, r := range asked {
		label := fmt.Sprintf("runner #%d", i+1)
		st, rd, err := openTranscriptAsk(r, request)
		if err != nil {
			notes = append(notes, label+": "+err.Error())
			continue
		}
		a, err := readTranscriptHeader(rd)
		if err != nil {
			st.CloseBoth()
			notes = append(notes, label+": "+err.Error())
			continue
		}
		if a.Status == protocol.TranscriptStatus_Ok {
			if op == protocol.TranscriptOp_Usage && len(asked) > 1 {
				// Not merged: two runners of one host read the same files.
				a.SetMessage([]byte(joinNoteText([]string{string(a.Message),
					fmt.Sprintf("counted from the stores %s reads; %d other runners could hold more", label, len(asked)-1)})))
			}
			passTranscriptOn(client, st, rd, a, idHex)
			return true
		}
		st.CloseBoth()
		notes = append(notes, label+": "+a.Status.String()+messageSuffix(a.Message))
		if first == nil {
			c := a
			first = &c
		}
		if firstOther == nil && a.Status != protocol.TranscriptStatus_NoSuchSession && a.Status != protocol.TranscriptStatus_NoSuchFile {
			c := a
			firstOther = &c
		}
	}
	switch {
	case firstOther != nil:
		*res = *firstOther
	case first != nil:
		*res = *first
	default:
		*res = transcriptFailResult(op, protocol.TranscriptStatus_InternalError)
	}
	res.SetMessage([]byte(joinNoteText(notes)))
	return false
}

// transcriptFailResult is an empty answer of status st for op, shaped as a
// runner's failure is (the op's arm present and empty), so it encodes.
func transcriptFailResult(op protocol.TranscriptOp, st protocol.TranscriptStatus) protocol.TranscriptResult {
	res := protocol.TranscriptResult{Status: st, Op: op}
	switch op {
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
	default:
		res.SetSessions(protocol.TranscriptSessionsBody{})
	}
	return res
}

// passTranscriptOn writes a's header to client and, for a get, the bytes the
// runner sends after it, then half-closes client.
func passTranscriptOn(client, runner trsf.BidirectionalStream, rd io.Reader, a protocol.TranscriptResult, idHex string) {
	defer runner.CloseBoth()
	hdr, err := a.Append(nil)
	if err != nil {
		slog.Error("transcript: re-encode answer", "task_id", idHex, "err", err)
		return
	}
	if err := client.AppendData(false, hdr); err != nil {
		return
	}
	if g := a.Get(); a.Op == protocol.TranscriptOp_Get && g != nil && g.Size > 0 {
		if _, err := io.CopyN(streamWriter{client}, rd, int64(g.Size)); err != nil {
			slog.Warn("transcript: get cut", "task_id", idHex, "err", err)
			return
		}
	}
	_ = client.AppendData(true)
}

// openTranscriptAsk opens a stream to r, sends it the request and returns a
// reader of its answer, bounded by transcriptFanoutWait.
func openTranscriptAsk(r RunnerEntry, request func(uint64) *protocol.RunnerRequest) (trsf.BidirectionalStream, io.Reader, error) {
	if r.Conn == nil {
		return nil, nil, fmt.Errorf("not connected")
	}
	st := r.Conn.CreateBidirectionalStream()
	if st == nil {
		return nil, nil, fmt.Errorf("no stream")
	}
	if err := sendRunnerRequest(r.Conn, request(uint64(st.ID()))); err != nil {
		st.CloseBoth()
		return nil, nil, fmt.Errorf("send: %w", err)
	}
	return st, &streamReader{st: st}, nil
}

// readTranscriptHeader reads one TranscriptResult header from rd within
// transcriptFanoutWait.
func readTranscriptHeader(rd io.Reader) (protocol.TranscriptResult, error) {
	sr, _ := rd.(*streamReader)
	if sr != nil {
		ctx, cancel := context.WithTimeout(context.Background(), transcriptFanoutWait)
		defer cancel()
		sr.ctx = ctx
		defer func() { sr.ctx = nil }()
	}
	var res protocol.TranscriptResult
	if err := res.Read(rd); err != nil {
		return res, fmt.Errorf("answer cut before its header: %w", err)
	}
	return res, nil
}

// streamReader reads a stream as an io.Reader, under ctx when one is set.
type streamReader struct {
	st  trsf.BidirectionalStream
	ctx context.Context
	buf []byte
	eof bool
}

func (r *streamReader) Read(p []byte) (int, error) {
	for len(r.buf) == 0 {
		if r.eof {
			return 0, io.EOF
		}
		ctx := r.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		data, eof, err := r.st.ReadDirectContext(ctx, 64<<10)
		if err != nil {
			return 0, err
		}
		r.buf, r.eof = data, eof
	}
	n := copy(p, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}

// streamWriter writes to a stream without closing it.
type streamWriter struct{ st trsf.BidirectionalStream }

func (w streamWriter) Write(p []byte) (int, error) {
	if err := w.st.AppendData(false, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func messageSuffix(m []byte) string {
	if len(m) == 0 {
		return ""
	}
	return ": " + string(m)
}

// joinNoteText joins non-empty notes with "; ".
func joinNoteText(notes []string) string {
	out := ""
	for _, n := range notes {
		if n == "" {
			continue
		}
		if out != "" {
			out += "; "
		}
		out += n
	}
	return out
}
