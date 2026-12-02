package server

import (
	"encoding/hex"
	"errors"
	"log/slog"
	"math"
	"sort"
	"time"

	"github.com/on-keyday/agent-harness/agentboard"
	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// handleBoardTopics returns the agentboard topic overview (metadata only).
// Cap (board_observe) is enforced centrally via authority.CentralCap before dispatch.
func (h *TaskHandler) handleBoardTopics(conn ConnHandle, requestID uint32, read gate.TopicRead) {
	var rows []protocol.BoardTopicRow
	var retained []protocol.BoardTopicRetention
	for _, r := range h.boardListTopics(read) {
		row := protocol.BoardTopicRow{LastSeq: r.LastSeq}
		// Zero for a topic nothing was published to — one board retain
		// created. The zero time's UnixMilli is negative and would wrap.
		if !r.LastPublishedAt.IsZero() {
			row.LastPublishedAtUnixMs = uint64(r.LastPublishedAt.UnixMilli())
		}
		row.SetName([]byte(r.Name))
		if r.MsgCount > 65535 {
			row.MsgCount = 65535
		} else {
			row.MsgCount = uint16(r.MsgCount)
		}
		// Withdrawn messages are counted separately, never folded into
		// MsgCount: MsgCount answers "how much would a subscriber receive",
		// which is what every agent-facing path reports.
		if n, found := h.boardRetractedCount(read, r.Name); found {
			if n > 65535 {
				row.RetractedCount = 65535
			} else {
				row.RetractedCount = uint16(n)
			}
		}
		rows = append(rows, row)
		if ret, disk, ok := h.boardRetentionOf(read, r.Name); ok {
			rr := protocol.BoardTopicRetention{SetBy: ret.SetBy, DiskBytes: uint64(disk)}
			if at := ret.ExpiresAt(r.LastPublishedAt); !at.IsZero() {
				rr.ExpiresAtUnixMs = uint64(at.UnixMilli())
			}
			rr.RingFloor = h.boardRingFloor(read, r.Name)
			rr.SetName([]byte(r.Name))
			if ret.Forever {
				rr.SetForever(true)
			} else {
				rr.TtlMs = uint64(ret.TTL.Milliseconds())
			}
			retained = append(retained, rr)
		}
	}
	body := &protocol.BoardTopicsBody{}
	body.SetTopics(rows)
	body.SetRetention(retained)
	respondWithBody(conn, "board_topics", body, func(streamID uint64) {
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_BoardTopics, RequestId: requestID}
		resp.SetBoardTopics(protocol.BoardTopicsResponse{RequestId: requestID, StreamId: streamID})
		respondAgent(conn, resp)
	})
}

// handleBoardSubscribers reports each task's agentboard subscription set,
// optionally narrowed to the tasks a publish to one topic would reach. Cap
// (board_observe) is enforced centrally via authority.CentralCap before dispatch, matching
// its board_topics / board_read siblings: this is a sweep across every task on
// the board.
//
// Unlike list_conns there is no own-subtree narrowing for confined callers.
// board_topics does not narrow either, and a partial subscriber list would
// answer "is anyone listening" wrongly rather than incompletely.
func (h *TaskHandler) handleBoardSubscribers(conn ConnHandle, requestID uint32, read gate.TopicRead, topic string) {
	var rows []protocol.BoardSubscriberRow
	for _, r := range h.boardListSubscribers(read, topic) {
		row := protocol.BoardSubscriberRow{Task: r.Task}
		row.SetHostname([]byte(r.Hostname))
		row.SetAgentProfile([]byte(r.AgentProfile))
		patterns := make([]protocol.SubscriptionPattern, 0, len(r.Patterns))
		for _, p := range r.Patterns {
			var sp protocol.SubscriptionPattern
			sp.SetName([]byte(p.Name))
			// The delivery position, per topic. It used to live in a file on
			// the runner host that no operator surface showed, which is why the
			// shipped skill told agents to guess at a desync and re-read
			// everything.
			sp.Shown = p.Shown
			sp.Pending = p.Pending
			sp.SetJoined(p.Joined)
			patterns = append(patterns, sp)
		}
		row.SetPatterns(patterns)
		row.SetContacts(boardContacts(r.Contacts))
		rows = append(rows, row)
	}
	body := &protocol.BoardSubscribersBody{}
	body.SetRows(rows)
	respondWithBody(conn, "board_subscribers", body, func(streamID uint64) {
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_BoardSubscribers, RequestId: requestID}
		resp.SetBoardSubscribers(protocol.BoardSubscribersResponse{RequestId: requestID, StreamId: streamID})
		respondAgent(conn, resp)
	})
}

// handleBoardRead returns every retained message in a topic, bodies included,
// as a BoardReadBody on a stream — or, with limit > 0, one page of them newest
// first. Cap (board_observe) is enforced centrally via authority.CentralCap before
// dispatch. An unknown topic answers not_found with no stream.
func (h *TaskHandler) handleBoardRead(conn ConnHandle, requestID uint32, read gate.TopicRead, topic string, beforeSeq uint64, limit uint16) {
	respond := func(status protocol.BoardStatus) func(streamID uint64) {
		return func(streamID uint64) {
			resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_BoardRead, RequestId: requestID}
			resp.SetBoardRead(protocol.BoardReadResponse{RequestId: requestID, Status: status, StreamId: streamID})
			respondAgent(conn, resp)
		}
	}

	msgs, found := h.boardListRetained(read, topic)
	if !found {
		respond(protocol.BoardStatus_NotFound)(0)
		return
	}
	if limit > 0 {
		// A page, newest first. On a retained topic it reaches past the ring
		// into the log, withdrawn messages included as in the merged view below.
		page, err := h.boardPage(read, topic, beforeSeq, int(limit))
		if err != nil {
			// Not ok with zero rows: that is what an empty history reads as.
			slog.Error("board_read: page", "topic", topic, "err", err)
			respond(protocol.BoardStatus_StoreError)(0)
			return
		}
		msgs = page
	} else if withdrawn, ok := h.boardListRetracted(read, topic); ok && len(withdrawn) > 0 {
		// The operator sees live AND withdrawn messages, in one seq-ordered list.
		// This is the only surface that reads the withdrawn list: an author can
		// retract in seconds, and if that also emptied the operator's view there
		// would be no window left in which to audit what was said. Merging here
		// rather than in the board keeps the storage layer neutral about who may
		// see what (see agentboard.Board.Retained).
		msgs = append(msgs, withdrawn...)
		sort.Slice(msgs, func(i, j int) bool { return msgs[i].Seq < msgs[j].Seq })
	}
	body := &protocol.BoardReadBody{}
	body.SetMsgs(boardMessageRows(msgs))
	respondWithBody(conn, "board_read", body, respond(protocol.BoardStatus_Ok))
}

// boardMessageRows is the operator-face row of each message, withdrawn ones
// carrying their withdrawal.
func boardMessageRows(msgs []agentboard.RetainedMessage) []protocol.BoardMessageRow {
	rows := make([]protocol.BoardMessageRow, 0, len(msgs))
	for _, m := range msgs {
		row := protocol.BoardMessageRow{
			Seq:              m.Seq,
			InReplyTo:        m.InReplyTo,
			ReceivedAtUnixMs: uint64(m.ReceivedAt.UnixMilli()),
			FromTask:         m.FromTask,
			SenderKind:       m.SenderKind,
		}
		row.SetBody(m.Payload)
		row.SetFromHostname([]byte(m.FromHostname))
		row.SetFromAgentProfile([]byte(m.FromAgentProfile))
		row.SetFromName([]byte(m.FromName))
		row.SetReplyToTopic([]byte(m.ReplyToTopic))
		if !m.RetractedAt.IsZero() {
			row.SetRetracted(true)
			row.RetractedAtUnixMs = uint64(m.RetractedAt.UnixMilli())
			// Which check let the withdrawal through, and who called. Set only
			// under the retracted bit: on a live row these are the zero value
			// because nothing withdrew it, not because its author did.
			row.RetractedBy = m.RetractedBy
			row.RetractedByTask = m.RetractedByTask
		}
		rows = append(rows, row)
	}
	return rows
}

// handleBoardRetract withdraws ONE retained message from a topic and leaves it
// readable on the operator surfaces. Cap (purge) enforced centrally — the same
// bit handleBoardPurge takes, because purge already reaches this message and
// destroys it outright; this is the gentler half of that authority, not a new
// one.
//
// by is the caller's principal task, recorded on the withdrawn entry. It is
// zero for an operator client, which holds its capabilities directly and has no
// principal task.
//
// Unknown topic, unknown seq, an already-withdrawn seq and seq 0 all answer
// not_found. Telling them apart would confirm what a topic holds to a caller
// that only guessed at a seq — the same collapse agentboard's RetractStatus
// makes on the authorship path.
func (h *TaskHandler) handleBoardRetract(conn ConnHandle, requestID uint32, topic string, seq uint64, by protocol.TaskID) {
	status := protocol.BoardStatus_NotFound
	if retracted, found := h.Board.ForceRetractSeq(topic, seq, by); found && retracted {
		status = protocol.BoardStatus_Ok
		slog.Info("board retract", "topic", topic, "seq", seq, "by_task", hex.EncodeToString(by.Id[:]))
	}
	out := protocol.BoardRetractResponse{RequestId: requestID, Status: status}
	resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_BoardRetract, RequestId: requestID}
	resp.SetBoardRetract(out)
	conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
}

// handleBoardContactsClear forgets one contact of a task, or all of them when
// topic is empty. Cap (purge) is enforced centrally; this is the target gate:
// a task outside the caller's purge scope answers not_found, the same answer as
// one the board holds no state for, so the reply is no existence oracle.
func (h *TaskHandler) handleBoardContactsClear(conn ConnHandle, requestID uint32, p gate.Principal, task protocol.TaskID, topic string) {
	out := protocol.BoardContactsClearResponse{RequestId: requestID, Status: protocol.BoardStatus_NotFound}
	taskHex := hex.EncodeToString(task.Id[:])
	if h.Board != nil && p.InScope(requiredCentral(protocol.TaskControlKind_BoardContactsClear), taskHex) {
		if n, found := h.Board.ClearContacts(task, topic); found {
			out.Status = protocol.BoardStatus_Ok
			out.Removed = uint8(min(n, 255))
			slog.Info("board clear-contacts", "task", taskHex, "topic", topic, "removed", n)
		}
	}
	resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_BoardContactsClear, RequestId: requestID}
	resp.SetBoardContactsClear(out)
	conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
}

// handleBoardPurge drops a topic's ring (seq==0) or a single seq. Cap (purge)
// enforced centrally.
func (h *TaskHandler) handleBoardPurge(conn ConnHandle, requestID uint32, topic string, seq uint64) {
	var status protocol.BoardStatus
	var purged uint16
	if seq == 0 {
		n, found := h.Board.PurgeTopic(topic)
		if !found {
			status = protocol.BoardStatus_NotFound
		} else {
			status = protocol.BoardStatus_Ok
			if n > 65535 {
				purged = 65535
			} else {
				purged = uint16(n)
			}
		}
	} else {
		removed, found := h.Board.PurgeSeq(topic, seq)
		if !found || !removed {
			status = protocol.BoardStatus_NotFound
		} else {
			status = protocol.BoardStatus_Ok
			purged = 1
		}
	}
	out := protocol.BoardPurgeResponse{RequestId: requestID, Status: status, Purged: purged}
	resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_BoardPurge, RequestId: requestID}
	resp.SetBoardPurge(out)
	conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
}

// boardPublish is board_send after the body has been read: the operator-face
// publish. It is split from handleBoardSend so the routing and stamping are
// testable without a payload stream.
//
// The message is stamped sender_kind=operator whoever the caller is; by is the
// caller's principal task (zero for a real operator connection), recorded as
// from_task so a task granted board_send stays attributable. There is no
// reply-retire: that rule fires only when the parent sits on the replier's own
// chat.<short-id>, and the operator has none.
func (h *TaskHandler) boardPublish(k gate.Permit[gate.KindAdmitted], by protocol.TaskID, topic string, payload []byte, inReplyTo uint64, replyTo string, noRetire, noWake, excludeSelf bool) (uint64, int, protocol.SendStatus) {
	dest, st := resolveReplyTarget(h.Board, topic, inReplyTo)
	if st != protocol.SendStatus_Ok {
		return 0, 0, st
	}
	opts := []agentboard.SendOption{agentboard.WithSenderKind(protocol.SenderKind_Operator)}
	if noRetire {
		opts = append(opts, agentboard.NoRetireOnReply())
	}
	if noWake {
		opts = append(opts, agentboard.WithNoWake())
	}
	if excludeSelf {
		opts = append(opts, agentboard.WithExcludeSelf())
	}
	// A zero RunnerID, as fireIdleBoard passes for a publish no runner made.
	// RunnerID is 16 opaque bytes, so zero encodes.
	seq, delivered, err := h.boardSendAdmitted(k, dest, boardMessage{payload: payload, from: by, inReplyTo: inReplyTo, replyTo: replyTo}, opts...)
	switch err {
	case nil:
		return seq, delivered, protocol.SendStatus_Ok
	case agentboard.ErrPayloadTooLarge:
		return 0, 0, protocol.SendStatus_PayloadTooLarge
	case agentboard.ErrTooManyTopics:
		return 0, 0, protocol.SendStatus_TooManyTopics
	default:
		return 0, 0, protocol.SendStatus_BadFrame
	}
}

// handleBoardSend reads the body off the client-initiated stream the request
// names, then publishes it through boardPublish. The read runs on its own
// goroutine for the reason handleAgentSend gives: this is driven from the
// connection's receive loop, and a stalled body must not stall the rest.
func (h *TaskHandler) handleBoardSend(conn ConnHandle, requestID uint32, k gate.Permit[gate.KindAdmitted], r *protocol.BoardSendRequest, by protocol.TaskID) {
	reply := func(status protocol.SendStatus, seq uint64, deliveredTo int) {
		if deliveredTo > 65535 {
			deliveredTo = 65535
		}
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_BoardSend, RequestId: requestID}
		resp.SetBoardSend(protocol.AgentSendResponse{
			RequestId: requestID, Status: status, Seq: seq, DeliveredTo: uint16(deliveredTo),
		})
		respondAgent(conn, resp)
	}
	if h.Board == nil {
		reply(protocol.SendStatus_BadFrame, 0, 0)
		go discardPayloadStream(conn, r.PayloadStreamId)
		return
	}
	// Captured before the goroutine: the request is the decoded frame.
	topic := string(r.Topic)
	inReplyTo := r.InReplyTo
	replyTo := string(r.ReplyToTopic)
	noRetire := r.NoRetireOnReply()
	noWake := r.NoWake()
	excludeSelf := r.ExcludeSelf()
	streamID := r.PayloadStreamId
	go func() {
		payload, err := readAgentPayloadStream(conn, streamID, h.Board.MaxPayload())
		if err != nil {
			slog.Warn("board_send: read payload stream failed", "request_id", requestID, "err", err)
			status := protocol.SendStatus_BadFrame
			if errors.Is(err, errPayloadTooLarge) {
				status = protocol.SendStatus_PayloadTooLarge
			}
			reply(status, 0, 0)
			return
		}
		seq, delivered, st := h.boardPublish(k, by, topic, payload, inReplyTo, replyTo, noRetire, noWake, excludeSelf)
		reply(st, seq, delivered)
	}()
}

// handleBoardWake wakes topic's subscribers and publishes nothing.
func (h *TaskHandler) handleBoardWake(conn ConnHandle, requestID uint32, topic string) {
	woken := 0
	if h.Board != nil {
		woken = h.Board.Wake(topic)
	}
	if woken > 65535 {
		woken = 65535
	}
	resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_BoardWake, RequestId: requestID}
	resp.SetBoardWake(protocol.BoardWakeResponse{RequestId: requestID, Woken: uint16(woken)})
	conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
}

// handleBoardRetain sets or clears a topic's retention. The board_persist bit
// is checked centrally (authority.CentralCap); a task caller (by non-zero) may also
// retain only a topic it may publish to, so the bit cannot reach into a
// conversation the task is not part of. An operator retains any topic.
func (h *TaskHandler) handleBoardRetain(conn ConnHandle, requestID uint32, r *protocol.BoardRetainRequest, p gate.Principal) {
	by := p.Actor()
	respond := func(status protocol.BoardRetainStatus) {
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_BoardRetain, RequestId: requestID}
		resp.SetBoardRetain(protocol.BoardRetainResponse{Status: status})
		respondAgent(conn, resp)
	}
	topic := string(r.Topic)
	if h.Board == nil {
		respond(protocol.BoardRetainStatus_StoreError)
		return
	}
	reach, ok := p.RequireBoardReachBy(topic)
	if !ok {
		respond(protocol.BoardRetainStatus_NotPublishable)
		return
	}
	var err error
	switch {
	case r.Clear():
		err = h.boardClearRetain(reach, topic)
	case !r.Forever() && r.TtlMs > uint64(math.MaxInt64/int64(time.Millisecond)):
		// Past what a time.Duration holds: converting would wrap negative.
		respond(protocol.BoardRetainStatus_BadRequest)
		return
	case r.Forever() || r.TtlMs > 0:
		err = h.boardRetain(reach, topic, agentboard.Retention{
			TTL: time.Duration(r.TtlMs) * time.Millisecond, Forever: r.Forever(),
			SetBy: by, SetAt: time.Now(),
		})
	default:
		respond(protocol.BoardRetainStatus_BadRequest)
		return
	}
	switch {
	case err == nil:
		respond(protocol.BoardRetainStatus_Ok)
	case errors.Is(err, agentboard.ErrNotRetainable):
		respond(protocol.BoardRetainStatus_NotRetainable)
	case errors.Is(err, agentboard.ErrTooManyTopics):
		respond(protocol.BoardRetainStatus_TooManyTopics)
	default:
		slog.Error("board_retain", "topic", topic, "err", err)
		respond(protocol.BoardRetainStatus_StoreError)
	}
}

// handleBoardMembership subscribes a task to a topic, makes it a member, or
// undoes either. Cap (board_member) is enforced centrally. A task caller is
// bounded so it hands out nothing it lacks: the target must be in the bit's
// scope and not the caller itself (not_found otherwise, indistinguishable
// from a missing task, as board_contacts_clear), and a join needs the caller
// to be able to publish to the topic on its own reach, contacts excluded
// (GrantableBy). A subscribe is bounded by the target's own reach in the board.
func (h *TaskHandler) handleBoardMembership(conn ConnHandle, requestID uint32, p gate.Principal, r *protocol.BoardMembershipRequest) {
	respond := func(status protocol.BoardMembershipStatus) {
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_BoardMembership, RequestId: requestID}
		resp.SetBoardMembership(protocol.BoardMembershipResponse{Status: status})
		respondAgent(conn, resp)
	}
	topic := string(r.Topic)
	taskHex := hex.EncodeToString(r.Task.Id[:])
	if h.Board == nil {
		respond(protocol.BoardMembershipStatus_NotFound)
		return
	}
	if !(gateFacts{h}).TaskExists(taskHex) {
		respond(protocol.BoardMembershipStatus_NotFound)
		return
	}
	// Not itself: a self-join would turn what the caller may publish now — a
	// board_peer that can be revoked — into a membership that outlives it.
	member, ok := p.RequireBoardMember(taskHex)
	if !ok {
		respond(protocol.BoardMembershipStatus_NotFound)
		return
	}
	var err error
	switch r.Op {
	case protocol.BoardMembershipOp_Subscribe:
		err = h.boardSubscribeTask(member, r.Task, topic)
	case protocol.BoardMembershipOp_Unsubscribe:
		err = h.boardUnsubscribeTask(member, r.Task, topic)
	case protocol.BoardMembershipOp_Join:
		grant, ok := p.RequireGrantReach(topic)
		if !ok {
			respond(protocol.BoardMembershipStatus_NotPublishable)
			return
		}
		err = h.boardJoin(grant, member, r.Task, topic)
	case protocol.BoardMembershipOp_Leave:
		err = h.boardLeave(member, r.Task, topic)
	default:
		respond(protocol.BoardMembershipStatus_BadRequest)
		return
	}
	switch {
	case err == nil:
		slog.Info("board membership", "op", r.Op.String(), "task", taskHex, "topic", topic)
		respond(protocol.BoardMembershipStatus_Ok)
	case errors.Is(err, agentboard.ErrNotJoinable):
		respond(protocol.BoardMembershipStatus_NotJoinable)
	case errors.Is(err, agentboard.ErrNotPermitted), errors.Is(err, agentboard.ErrReservedTopic):
		respond(protocol.BoardMembershipStatus_NotReadable)
	case errors.Is(err, agentboard.ErrNotRunning):
		respond(protocol.BoardMembershipStatus_NotFound)
	default:
		slog.Error("board_membership", "op", r.Op.String(), "topic", topic, "err", err)
		respond(protocol.BoardMembershipStatus_BadRequest)
	}
}
