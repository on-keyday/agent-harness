package server

import (
	"encoding/hex"
	"errors"
	"fmt"
	"math/bits"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/agent-harness/topics"
	"github.com/on-keyday/objtrsf/objproto"
)

// The three caps-request verbs (docs/superpowers/specs/2026-12-10-caps-request-design.md):
// a task asks for bits for itself (D8: no bit, its own entries only), a caller
// lists what it may see, and a decider approves -- a caps set adding the bits
// (D9) -- or rejects. The refusals that feed the same list are
// caps_request_record.go.

// capsRequestReasonReadMax bounds the reason stream: the limit at four UTF-8
// bytes a code point, and the stream's own framing.
const capsRequestReasonReadMax = protocol.CapsRequestReasonMax*4 + 16

func capsRequestRefusal(st protocol.CapsRequestStatus, format string, args ...any) protocol.CapsRequestResponse {
	r := protocol.CapsRequestResponse{Status: st}
	if format != "" {
		r.SetMessage([]byte(fmt.Sprintf(format, args...)))
	}
	return r
}

func (h *TaskHandler) serveCapsRequest(c *call) {
	h.handleCapsRequest(callerOf(c), c.Conn(), c.Req())
}

func (h *TaskHandler) handleCapsRequest(who caller, conn ConnHandle, req *protocol.TaskControlRequest) {
	kind := req.Header.Kind
	send := func(r protocol.CapsRequestResponse) {
		resp := protocol.TaskControlResponse{Kind: kind, RequestId: req.Header.RequestId}
		switch kind {
		case protocol.TaskControlKind_CapsRequest:
			resp.SetCapsRequest(r)
		case protocol.TaskControlKind_CapsRequestList:
			resp.SetCapsRequestList(r)
		case protocol.TaskControlKind_CapsRequestDecide:
			resp.SetCapsRequestDecide(r)
		}
		conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
	}
	if h.CapsRequests == nil {
		discardPayloadStreams(conn, req)
		send(capsRequestRefusal(protocol.CapsRequestStatus_InternalError, "this server keeps no caps requests"))
		return
	}
	switch kind {
	case protocol.TaskControlKind_CapsRequest:
		r := req.CapsRequest()
		if r == nil {
			discardPayloadStreams(conn, req)
			send(capsRequestRefusal(protocol.CapsRequestStatus_InternalError, "empty request"))
			return
		}
		want, streamID := r.Caps, r.ReasonStreamId
		if who.IsOperator() || who.Actor().Id == ([16]byte{}) {
			discardPayloadStreams(conn, req)
			send(capsRequestRefusal(protocol.CapsRequestStatus_Operator, "the operator holds every bit; only a task asks for one"))
			return
		}
		if streamID == 0 {
			send(h.capsRequestFile(who, want, ""))
			return
		}
		// Off the receive loop: the stream's frames arrive on the loop this
		// runs on.
		go func() {
			reason, st, msg := readCapsRequestReason(conn, streamID)
			if st != protocol.CapsRequestStatus_Ok {
				send(capsRequestRefusal(st, "%s", msg))
				return
			}
			send(h.capsRequestFile(who, want, reason))
		}()
	case protocol.TaskControlKind_CapsRequestList:
		body := h.capsRequestListBody(who)
		respondWithBody(conn, "caps request list", &body, func(streamID uint64) {
			send(protocol.CapsRequestResponse{Status: protocol.CapsRequestStatus_Ok, StreamId: streamID})
		})
	case protocol.TaskControlKind_CapsRequestDecide:
		r := req.CapsRequestDecide()
		if r == nil {
			discardPayloadStreams(conn, req)
			send(capsRequestRefusal(protocol.CapsRequestStatus_InternalError, "empty request"))
			return
		}
		if r.ScopeStreamId != 0 && (r.Action != protocol.CapsRequestAction_Decide || !r.Approve()) {
			discardStream(conn, r.ScopeStreamId)
			send(capsRequestRefusal(protocol.CapsRequestStatus_BadScope, "only an approval carries a scope (--scope-for / --grant-condition)"))
			return
		}
		switch r.Action {
		case protocol.CapsRequestAction_Withdraw:
			send(h.capsRequestWithdraw(who, r.Caps))
		case protocol.CapsRequestAction_Forget:
			send(h.capsRequestForget(who, r.TaskId, r.Caps))
		case protocol.CapsRequestAction_Decide:
			task, caps, approve, streamID := r.TaskId, r.Caps, r.Approve(), r.ScopeStreamId
			if streamID == 0 {
				h.capsRequestDecide(who, conn, task, caps, approve, nil, send)
				return
			}
			// Off the receive loop: the stream's frames arrive on the loop
			// this runs on. The request's fields were copied above.
			go func() {
				scope, msg := readCapsApproveScope(conn, streamID)
				if scope == nil {
					send(capsRequestRefusal(protocol.CapsRequestStatus_BadScope, "%s", msg))
					return
				}
				h.capsRequestDecide(who, conn, task, caps, approve, scope, send)
			}()
		default:
			send(capsRequestRefusal(protocol.CapsRequestStatus_InternalError, "unknown action %v", r.Action))
		}
	}
}

// readCapsApproveScope reads an approval's scope stream, bounded: the body,
// or nil and why it was refused.
func readCapsApproveScope(conn ConnHandle, streamID uint64) (*protocol.CapsApproveScope, string) {
	raw, err := readAgentPayloadStream(conn, streamID, protocol.CapsApproveScopeMax)
	if errors.Is(err, errPayloadTooLarge) {
		return nil, fmt.Sprintf("the scope stream exceeds %d bytes", protocol.CapsApproveScopeMax)
	}
	if err != nil {
		return nil, "scope stream: " + err.Error()
	}
	var b protocol.CapsApproveScope
	if err := b.DecodeExactCopy(raw); err != nil {
		return nil, "scope: " + err.Error()
	}
	return &b, ""
}

// readCapsRequestReason reads the reason a request named on streamID, bounded,
// and checks its limit: refused, never cut.
func readCapsRequestReason(conn ConnHandle, streamID uint64) (string, protocol.CapsRequestStatus, string) {
	raw, err := readAgentPayloadStream(conn, streamID, capsRequestReasonReadMax)
	if errors.Is(err, errPayloadTooLarge) {
		return "", protocol.CapsRequestStatus_BadReason, fmt.Sprintf("the reason stream exceeds %d bytes", capsRequestReasonReadMax)
	}
	if err != nil {
		return "", protocol.CapsRequestStatus_BadReason, "reason stream: " + err.Error()
	}
	var b protocol.CapsRequestReason
	if err := b.DecodeExactCopy(raw); err != nil {
		return "", protocol.CapsRequestStatus_BadReason, "reason: " + err.Error()
	}
	switch st, n := protocol.CheckCapsRequestReason(b.Reason); {
	case st == protocol.CapsRequestStatus_Ok:
	case n == 0:
		return "", st, "the reason is not valid UTF-8"
	default:
		return "", st, fmt.Sprintf("the reason is %d code points (at most %d)", n, protocol.CapsRequestReasonMax)
	}
	return string(b.Reason), protocol.CapsRequestStatus_Ok, ""
}

// capsRequestFile is caps_request: one entry per bit the caller lacks.
func (h *TaskHandler) capsRequestFile(who caller, want protocol.Capability, reason string) protocol.CapsRequestResponse {
	if want == 0 {
		return capsRequestRefusal(protocol.CapsRequestStatus_NoBits, "name at least one capability")
	}
	var known protocol.Capability
	for _, b := range authority.Bits(want) {
		known |= b
	}
	if known == 0 {
		return capsRequestRefusal(protocol.CapsRequestStatus_NoBits, "%#x names no capability this server defines", uint64(want))
	}
	want = known
	missing := want &^ who.Held().Caps()
	if missing == 0 {
		return capsRequestRefusal(protocol.CapsRequestStatus_Held, "this task already holds %s", authority.CapsLabel(want))
	}
	task := who.Actor()
	taskHex := hex.EncodeToString(task.Id[:])
	var recorded, rejected, tooMany, full protocol.Capability
	for _, b := range authority.Bits(missing) {
		switch h.CapsRequests.Note(taskHex, b, CapsRequestFromRequest, 0, reason, false) {
		case CapsNoteRecorded:
			recorded |= b
		case CapsNoteRejected:
			rejected |= b
		case CapsNoteTooMany:
			tooMany |= b
		case CapsNoteFull:
			full |= b
		}
	}
	resp := protocol.CapsRequestResponse{Status: protocol.CapsRequestStatus_Ok, Bits: recorded}
	var notes []string
	if rejected != 0 {
		notes = append(notes, "rejected by the operator earlier: "+authority.CapsLabel(rejected))
	}
	if tooMany != 0 {
		notes = append(notes, fmt.Sprintf("not recorded, this task already has %d pending: %s", protocol.CapsRequestPendingPerTask, authority.CapsLabel(tooMany)))
	}
	if full != 0 {
		notes = append(notes, "not recorded, the server's list is full: "+authority.CapsLabel(full))
	}
	if held := want &^ missing; held != 0 {
		notes = append(notes, "already held: "+authority.CapsLabel(held))
	}
	switch {
	case tooMany != 0:
		resp.Status = protocol.CapsRequestStatus_TooMany
	case full != 0:
		resp.Status = protocol.CapsRequestStatus_Full
	case recorded == 0:
		resp.Status = protocol.CapsRequestStatus_Rejected
	}
	if len(notes) > 0 {
		msg := notes[0]
		for _, n := range notes[1:] {
			msg += "; " + n
		}
		resp.SetMessage([]byte(msg))
	}
	return resp
}

// capsRequestSees is D8's listing rule: the operator sees every entry; a task
// its own, and those of the tasks it could caps-set.
func (h *TaskHandler) capsRequestSees(who caller) func(taskHex string) bool {
	if who.IsOperator() {
		return func(string) bool { return true }
	}
	actor := who.Actor()
	self := hex.EncodeToString(actor.Id[:])
	return func(taskHex string) bool {
		if taskHex == self {
			return true
		}
		_, ok := who.RequireRegrant(taskHex)
		return ok
	}
}

func (h *TaskHandler) capsRequestListBody(who caller) protocol.CapsRequestListBody {
	sees := h.capsRequestSees(who)
	dropped, _ := h.CapsRequests.Dropped("")
	body := protocol.CapsRequestListBody{Dropped: dropped}
	seen := map[string]bool{}
	for _, e := range h.CapsRequests.List() {
		ok, known := seen[e.Task]
		if !known {
			ok = sees(e.Task)
			seen[e.Task] = ok
		}
		if !ok {
			continue
		}
		body.Rows = append(body.Rows, capsRequestRow(e, h.CapsRequests))
	}
	body.RowsLen = uint16(len(body.Rows))
	return body
}

func capsRequestRow(e CapsRequestEntry, st *CapsRequestStore) protocol.CapsRequestRow {
	_, perTask := st.Dropped(e.Task)
	row := protocol.CapsRequestRow{TaskId: taskIDFromHex(e.Task), Bit: e.Bit, EntryState: e.State,
		Count: e.Count, FirstAt: unixNano(e.FirstAt), LastAt: unixNano(e.LastAt), LastKind: e.LastKind, TaskDropped: perTask}
	row.SetFromRequest(e.Sources&CapsRequestFromRequest != 0)
	row.SetFromDenial(e.Sources&CapsRequestFromDenial != 0)
	row.SetReason([]byte(e.Reason))
	row.DecidedAt = unixNano(e.DecidedAt)
	return row
}

// capsRequestDecide is caps_request_decide. Out of the caller's caps-set reach
// answers no_such_task, as caps set answers not_found (R4: no existence oracle).
//
// scope, non-nil only on an approval, is its --scope-for overrides and their
// conditions: each override's mask must lie within the bits decided here
// (bad_scope otherwise, before anything is written), and applySetCaps adds
// them to the task's scope.
func (h *TaskHandler) capsRequestDecide(who caller, conn ConnHandle, task protocol.TaskID, named protocol.Capability, approve bool, scope *protocol.CapsApproveScope, send func(protocol.CapsRequestResponse)) {
	taskHex := hex.EncodeToString(task.Id[:])
	if !(gateFacts{h}).TaskExists(taskHex) {
		send(capsRequestRefusal(protocol.CapsRequestStatus_NoSuchTask, "no task %s within your reach", short(taskHex)))
		return
	}
	if _, ok := who.RequireRegrant(taskHex); !ok {
		send(capsRequestRefusal(protocol.CapsRequestStatus_NoSuchTask, "no task %s within your reach", short(taskHex)))
		return
	}
	decide := h.CapsRequests.Decidable(taskHex, named, approve)
	if decide == 0 {
		what := "pending"
		if named != 0 {
			what = authority.CapsLabel(named)
		}
		send(capsRequestRefusal(protocol.CapsRequestStatus_NothingPending, "task %s has no %s caps request to decide", short(taskHex), what))
		return
	}
	if !approve {
		changed := h.CapsRequests.Decide(taskHex, decide, CapsRequestRejected)
		send(protocol.CapsRequestResponse{Status: protocol.CapsRequestStatus_Ok, Bits: changed})
		return
	}
	// The approval is a caps set (D9): the caller's own caps-set path, with
	// only the caps half written, current caps with the decided bits -- and,
	// with a scope, the scope half too: the task's own with these overrides
	// added (applySetCaps).
	sc := &protocol.SetCapsRequest{TaskId: task}
	var conds protocol.GrantConditions
	if scope != nil {
		for _, o := range scope.Overrides {
			if o.Caps == 0 {
				send(capsRequestRefusal(protocol.CapsRequestStatus_BadScope, "a --scope-for override names no capability"))
				return
			}
			if extra := o.Caps &^ decide; extra != 0 {
				send(capsRequestRefusal(protocol.CapsRequestStatus_BadScope,
					"--scope-for %s names %s, which this approval does not grant (it grants %s)",
					authority.CapsLabel(o.Caps), authority.CapsLabel(extra), authority.CapsLabel(decide)))
				return
			}
		}
		if len(scope.Overrides) == 0 && len(scope.GrantConditions.Conditions) != 0 {
			send(capsRequestRefusal(protocol.CapsRequestStatus_BadScope, "a --grant-condition attaches to a --scope-for override, and the approval names none"))
			return
		}
		if len(scope.Overrides) != 0 {
			// The overrides alone; approvalScope puts the task's own scope under them.
			sc.Grant.PutScope(protocol.TaskScope{}, scope.Overrides)
		}
		conds = scope.GrantConditions
	}
	var status protocol.SetCapsStatus
	var msg string
	after := h.applySetCaps(conn, who.cid, who.Principal, sc, conds, decide,
		func(st protocol.SetCapsStatus, _ []string, _ uint32, m string) { status, msg = st, m }, nil)
	if status != protocol.SetCapsStatus_Ok {
		r := capsRequestRefusal(protocol.CapsRequestStatus_SetCapsRefused, "%s", msg)
		r.SetCapsStatus = status
		if msg == "" {
			r.SetMessage([]byte("caps set refused: " + status.String()))
		}
		send(r)
		return
	}
	// finishSetCaps marked the pending entries approved; a rejected one named
	// explicitly is approved here.
	h.CapsRequests.Decide(taskHex, decide, CapsRequestApproved)
	send(protocol.CapsRequestResponse{Status: protocol.CapsRequestStatus_Ok, Bits: decide, CapsAfter: after})
}

// capsRequestWithdraw removes the caller's own pending entries (caps 0 =
// every one). Only a task has entries to withdraw; a decided entry is never
// withdrawn (D6: removing a rejection would let the task ask again at once).
func (h *TaskHandler) capsRequestWithdraw(who caller, caps protocol.Capability) protocol.CapsRequestResponse {
	actor := who.Actor()
	if who.IsOperator() || actor.Id == ([16]byte{}) {
		return capsRequestRefusal(protocol.CapsRequestStatus_Operator, "only a task withdraws its own caps request; the operator forgets one with `caps requests --forget`")
	}
	removed := h.CapsRequests.Withdraw(hex.EncodeToString(actor.Id[:]), caps)
	if removed == 0 {
		what := "pending"
		if caps != 0 {
			what = "pending " + authority.CapsLabel(caps)
		}
		return capsRequestRefusal(protocol.CapsRequestStatus_NothingToForget,
			"no %s caps request of this task to withdraw (a decided one stays until it expires or is forgotten)", what)
	}
	return protocol.CapsRequestResponse{Status: protocol.CapsRequestStatus_Ok, Bits: removed}
}

// capsRequestForget removes a task's entries in any state (caps 0 = every
// one), so the next refusal of the bit asks again. Its reach is approve's:
// the operator, or a task that could caps-set the asker (RequireRegrant).
func (h *TaskHandler) capsRequestForget(who caller, task protocol.TaskID, caps protocol.Capability) protocol.CapsRequestResponse {
	taskHex := hex.EncodeToString(task.Id[:])
	if !(gateFacts{h}).TaskExists(taskHex) {
		// A pruned task's entries are already gone on the next read.
		return capsRequestRefusal(protocol.CapsRequestStatus_NoSuchTask, "no task %s within your reach", short(taskHex))
	}
	if _, ok := who.RequireRegrant(taskHex); !ok {
		return capsRequestRefusal(protocol.CapsRequestStatus_NoSuchTask, "no task %s within your reach", short(taskHex))
	}
	removed := h.CapsRequests.Forget(taskHex, caps)
	if removed == 0 {
		what := "caps request"
		if caps != 0 {
			what = authority.CapsLabel(caps) + " caps request"
		}
		return capsRequestRefusal(protocol.CapsRequestStatus_NothingToForget, "task %s has no %s to forget", short(taskHex), what)
	}
	return protocol.CapsRequestResponse{Status: protocol.CapsRequestStatus_Ok, Bits: removed}
}

// capsRequestEventVisibleTo is whether the subscriber on cid is told of a
// change to task's entries: its caps_request_list would show them.
func (h *TaskHandler) capsRequestEventVisibleTo(cid objproto.ConnectionID, taskHex string) bool {
	who := caller{gate.Resolve(gateFacts{h}, h.identityOf(cid)), cid}
	return h.capsRequestSees(who)(taskHex)
}

// capsRequestPendingCount is a task's pending count for the status event,
// saturated at the field's width.
func capsRequestPendingCount(pending protocol.Capability) uint8 {
	n := bits.OnesCount64(uint64(pending))
	if n > 255 {
		n = 255
	}
	return uint8(n)
}

// capsRequestChanged publishes a task's entries changing on
// caps_requests.status, to the subscribers whose list shows that task.
func (s *Server) capsRequestChanged(taskHex string) {
	if s.pubsub == nil || s.taskHandler == nil || s.cfg.CapsRequests == nil {
		return
	}
	ev := protocol.CapsRequestStatusEvent{Kind: protocol.StatusEventKind_CapsRequestChanged,
		TaskId: taskIDFromHex(taskHex), Ts: unixNano(time.Now()),
		Pending: capsRequestPendingCount(s.cfg.CapsRequests.Pending(taskHex))}
	s.pubsub.PublishFiltered("server", topics.CapsRequestsStatus(), ev.MustAppend(nil), func(cid objproto.ConnectionID) bool {
		return s.taskHandler.capsRequestEventVisibleTo(cid, taskHex)
	})
}
