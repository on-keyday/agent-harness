package server

import (
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/on-keyday/agent-harness/agentboard"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/trsf"
)

// agentConn is the per-peer state for an agent_message-bearing connection.
// Set after a successful Hello.
type agentConn struct {
	state   *agentboard.ConnState
	helloed bool
	// cid is the connection this entry belongs to, for the principal gate
	// (agentCallerCaps → principalRecord) that is per connection.
	cid objproto.ConnectionID
}

func (s *Server) getOrCreateAgentConn(conn ConnHandle) *agentConn {
	s.agentConnsMu.Lock()
	defer s.agentConnsMu.Unlock()
	if s.agentConns == nil {
		s.agentConns = make(map[objproto.ConnectionID]*agentConn)
	}
	cid := conn.ConnectionID()
	ac, ok := s.agentConns[cid]
	if !ok {
		ac = &agentConn{cid: cid}
		s.agentConns[cid] = ac
	}
	return ac
}

// agentBoardState is the board identity OnAgentHello established for cid,
// nil when it has none. It creates nothing: an entry with no Attach behind it
// is a connection that never proved it was an agent, so it is gated on
// helloed, not on the entry existing.
func (s *Server) agentBoardState(cid objproto.ConnectionID) *agentboard.ConnState {
	s.agentConnsMu.Lock()
	defer s.agentConnsMu.Unlock()
	ac := s.agentConns[cid]
	if ac == nil || !ac.helloed {
		return nil
	}
	return ac.state
}

// removeAgentConn is called when the peer connection closes.
// NOTE: the server's handleConnection does not have a dedicated per-conn close
// hook beyond s.registry.Remove(cid) + s.scheduler.Tick(). Since agentboard
// agents only connect from the agent side (not from the runner), there is no
// existing natural point to call this beyond the end of handleConnection. The
// leak is bounded to one map entry per disconnected agent and is acceptable for
// v1 dogfood. The call site in handleConnection is a deferred cleanup added in
// server.go.
func (s *Server) removeAgentConn(cid objproto.ConnectionID) {
	s.agentConnsMu.Lock()
	defer s.agentConnsMu.Unlock()
	if s.agentConns == nil {
		return
	}
	if ac, ok := s.agentConns[cid]; ok {
		if ac.state != nil && s.Board != nil {
			s.Board.Detach(ac.state)
		}
		delete(s.agentConns, cid)
	}
}

// establishAgentIdentity attaches the per-connID agentConn used by every
// agentboard handler (ac.helloed gate + ac.state.Identity()) — the single place
// agent identity is established, for both task-control ops and agentboard
// messaging on the same connection. The ticket itself was proved at the gate
// (a binder keyed by it, or the value a legacy hello carries); here the task
// only has to still hold one.
func (s *Server) establishAgentIdentity(conn ConnHandle, info *protocol.AgentInfo) protocol.ClientHelloStatus {
	if s.Board == nil {
		return agentboard.HelloStatusOk // attribution-only degrade (test wiring)
	}
	status := agentboard.HelloStatusOk
	if _, ok := s.Board.Registry().Ticket(info.RunnerId, info.TaskId); !ok {
		status = agentboard.HelloStatusUnknownTask
	}
	if status == agentboard.HelloStatusOk {
		// The agent profile is authority-side data: read it from the task
		// record, never from the agent's own hello. Empty when the store has
		// no entry for this id — a defined "not attributed", not "runner
		// default" (an open resolves a concrete name before Create).
		var profile string
		if s.tasks != nil {
			if e, ok := s.tasks.Get(hex.EncodeToString(info.TaskId.Id[:])); ok {
				profile = e.AgentProfile
			}
		}
		ac := s.getOrCreateAgentConn(conn)
		ac.helloed = true
		ac.state = s.Board.Attach(info.RunnerId, info.TaskId, string(info.Hostname), profile)
	}
	return status
}

// establishCredentialBoard is establishAgentIdentity for a credential
// connection (credential-tasks D10), called once RecordCredentialIdentity has
// accepted it. There is no ticket to check: the handshake proved the key. The
// board identity carries no hostname or agent profile, since a credential has
// no runner and runs no agent. Whether the connection may use it is decided
// per request (TaskHandler.boardState), not here.
func (s *Server) establishCredentialBoard(conn ConnHandle, tid protocol.TaskID) {
	if s.Board == nil {
		return
	}
	ac := s.getOrCreateAgentConn(conn)
	ac.helloed = true
	ac.state = boardAttachCredential(s.Board, tid)
}

// resolveReplyTarget maps a send request's (topic, in_reply_to) to the topic
// actually published to. inReplyTo == 0 passes the requested topic through. A
// non-zero inReplyTo must resolve to a message still on the board.
//
// Three arms, in this order:
//
//   - an explicit --topic on the REPLY wins. The replier is answering and may
//     know something the asker did not.
//   - the parent's reply_to_topic, which the ASKER declared when it published.
//     This is what lets a caller keep an answer out of its own inbox without
//     the replier knowing anything: a peer sends --in-reply-to alone and the
//     destination comes off the parent, server-side.
//   - the parent sender's own chat.<short-id>, which is what every reply did
//     before reply_to_topic existed and what one still does when the asker
//     declared nothing. Only when the parent's sender is a task publishing for
//     itself (agentboard.PublishedByTask: an agent or a credential): an operator
//     or server message may carry a zero from_task, whose chat topic nobody
//     owns, so with no declaration it answers no_reply_route instead.
//
// Every arm resolves against the RETAINED entry, so the destination is the
// server's own record and not something the requester supplied.
//
// The parent is read whole (Retained) rather than as (topic, sender)
// (LookupSeq), because the destination now lives on the message. Both are full
// ring scans, so this costs nothing extra.
func resolveReplyTarget(b *agentboard.Board, topic string, inReplyTo uint64) (string, protocol.SendStatus) {
	if inReplyTo == 0 {
		return topic, protocol.SendStatus_Ok
	}
	// ReplyParent, not Retained: a withdrawn parent can still be answered
	// (see its comment). Only purged / evicted is unknown.
	parent, ok := b.ReplyParent(inReplyTo)
	if !ok {
		return "", protocol.SendStatus_UnknownInReplyTo
	}
	if topic != "" {
		return topic, protocol.SendStatus_Ok
	}
	if parent.ReplyToTopic != "" {
		return parent.ReplyToTopic, protocol.SendStatus_Ok
	}
	if !agentboard.PublishedByTask(parent.SenderKind) {
		return "", protocol.SendStatus_NoReplyRoute
	}
	return agentboard.SelfTopic(parent.FromTask), protocol.SendStatus_Ok
}

// retireRepliedParent applies the reply-retire rule: answering a message that
// was addressed to you withdraws it, on its author's behalf.
//
// A reply is the one moment when "this instruction is spent" is known to
// somebody who still has the context to know it. The author knows too, but the
// author has to remember — and if the author's own context is reset, nobody
// withdraws anything and the recipient re-reads the instruction forever. So the
// reply carries the retraction.
//
// Four conditions, each load-bearing:
//
//   - the parent is still live (an already-withdrawn or purged seq is nothing
//     to do, not an error);
//   - its author did not opt out with no_retire_on_reply;
//   - the parent sits on the REPLIER's own chat.<short-id>, i.e. it was
//     addressed to them specifically. A publish to a shared topic is never
//     auto-retired: one subscriber answering says nothing about whether the
//     others have read it, and retiring it there would destroy their unread
//     copy. Those senders retract explicitly instead;
//   - the replier is not the author, so a task answering itself on its own
//     topic does not erase its own message.
//
// Retraction goes through the same authorship-gated primitive an explicit
// retract uses, with the PARENT'S author as the actor — the author authorised
// it by publishing without the opt-out.
// A free function rather than a method: both frame families answer the same
// send during the migration, and a second copy of this rule is the one thing
// that must not exist — it is the difference between a peer re-reading a spent
// instruction after a context reset and not.
func retireRepliedParent(b *agentboard.Board, parentSeq uint64, replier protocol.TaskID) {
	if parentSeq == 0 || replier.Id == ([16]byte{}) || b == nil {
		return
	}
	m, ok := b.Retained(parentSeq)
	if !ok || m.NoRetireOnReply {
		return
	}
	if m.Topic != agentboard.SelfTopic(replier) || m.FromTask.Id == replier.Id {
		return
	}
	// RetireSeq, not RetractSeq: the author is the parent's own record, and an
	// operator's message records the zero id, which RetractSeq refuses.
	if topic, retired := b.RetireSeq(parentSeq, m.FromTask); retired {
		slog.Info("agentboard: parent retired by reply",
			"seq", parentSeq, "topic", topic,
			"author", hex.EncodeToString(m.FromTask.Id[:]),
			"replier", hex.EncodeToString(replier.Id[:]))
	}
}

// payloadReadChunk is the per-ReadDirect ceiling, and so the slack above max
// that a body can occupy before the limit is noticed.
const payloadReadChunk = 64 * 1024

// errPayloadTooLarge reports a body that exceeded the board's per-message
// limit. It is distinct from a decode/transport failure because the caller
// maps it to SendStatus_PayloadTooLarge rather than the read path's usual
// SendStatus_BadFrame — the sender can act on "too big" and cannot act on
// "bad frame".
var errPayloadTooLarge = errors.New("agent payload exceeds max")

// readAgentPayloadStream resolves the receive stream by id and reads the body,
// giving up once it exceeds max. The client's reader for the other direction is
// cli.ReadResponseBody.
func readAgentPayloadStream(conn ConnHandle, id uint64, max int) ([]byte, error) {
	st, err := waitReceiveStream(conn, id)
	if err != nil {
		return nil, err
	}
	sid := trsf.StreamID(id)
	var raw []byte
	for {
		data, eof, err := st.ReadDirect(payloadReadChunk)
		if err != nil {
			return nil, fmt.Errorf("payload stream %d read: %w", sid, err)
		}
		if len(data) > 0 {
			raw = append(raw, data...)
			if len(raw) > max {
				// Cancel rather than drain: every ReadDirect returns receive
				// window to the peer, so draining an over-long body is an
				// invitation to send more. agent send is reachable with no
				// capability, which makes this the cheapest allocation
				// primitive on the server if it is left unbounded.
				st.Cancel()
				return nil, errPayloadTooLarge
			}
		}
		if eof {
			return raw, nil
		}
	}
}

// waitReceiveStream resolves a client-initiated receive stream by id, polling
// briefly: the request naming it can arrive before the stream's first frame.
func waitReceiveStream(conn ConnHandle, id uint64) (trsf.ReceiveStream, error) {
	if id == 0 {
		return nil, fmt.Errorf("payload stream id is 0")
	}
	sid := trsf.StreamID(id)
	st := conn.GetReceiveStream(sid)
	if st == nil {
		deadline := time.NewTimer(2 * time.Second)
		defer deadline.Stop()
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
	wait:
		for st == nil {
			select {
			case <-deadline.C:
				return nil, fmt.Errorf("payload stream %d not visible after 2s", sid)
			case <-tick.C:
				st = conn.GetReceiveStream(sid)
				if st != nil {
					break wait
				}
			}
		}
	}
	return st, nil
}

// discardPayloadStream cancels the body of a request that was refused before
// anything read it. Left alone, the body sits in the server's receive buffer
// until the connection ends — up to the per-stream window for every refused
// request. Cancel rather than drain, for readAgentPayloadStream's reason.
func discardPayloadStream(conn ConnHandle, id uint64) {
	if st, err := waitReceiveStream(conn, id); err == nil {
		st.Cancel()
	}
}

// payloadStreamsOf is every client-created body stream a task-control request
// names: an exec's or a message's body, an open's prompt, the grant
// conditions of the five grant-writing requests (an open's and a schedule
// spec's beside their prompt), a caps request's reason and an approval's
// scope. Empty when it names none.
func payloadStreamsOf(req *protocol.TaskControlRequest) []uint64 {
	var out []uint64
	add := func(id uint64) {
		if id != 0 {
			out = append(out, id)
		}
	}
	spec := func(s *protocol.ScheduleSpec) {
		if s.PromptPresent() {
			if id := s.PromptStreamId(); id != nil {
				add(*id)
			}
		}
		add(part(s.Grant.GrantConditionsStreamId()))
	}
	switch req.Header.Kind {
	case protocol.TaskControlKind_OpenExecRun:
		if r := req.OpenExecRun(); r != nil {
			add(r.PayloadStreamId)
		}
	case protocol.TaskControlKind_BoardSend:
		if r := req.BoardSend(); r != nil {
			add(r.PayloadStreamId)
		}
	case protocol.TaskControlKind_AgentSend:
		if r := req.AgentSend(); r != nil {
			add(r.PayloadStreamId)
		}
	case protocol.TaskControlKind_Notify:
		if r := req.Notify(); r != nil {
			add(r.PayloadStreamId)
		}
	case protocol.TaskControlKind_OpenInteractive:
		if r := req.OpenInteractive(); r != nil {
			if r.PromptPresent() {
				if id := r.PromptStreamId(); id != nil {
					add(*id)
				}
			}
			add(part(r.Grant.GrantConditionsStreamId()))
		}
	case protocol.TaskControlKind_CredentialIssue:
		if r := req.CredentialIssue(); r != nil {
			add(part(r.Grant.GrantConditionsStreamId()))
		}
	case protocol.TaskControlKind_CredentialRekey:
		if r := req.CredentialRekey(); r != nil {
			add(part(r.Grant.GrantConditionsStreamId()))
		}
	case protocol.TaskControlKind_SetCaps:
		if r := req.SetCaps(); r != nil {
			add(part(r.Grant.GrantConditionsStreamId()))
		}
	case protocol.TaskControlKind_ActionPut:
		if r := req.ActionPut(); r != nil {
			add(r.PayloadStreamId)
		}
	case protocol.TaskControlKind_ScheduleCreate:
		if r := req.ScheduleCreate(); r != nil {
			spec(&r.Spec)
		}
	case protocol.TaskControlKind_ScheduleEdit:
		if r := req.ScheduleEdit(); r != nil {
			spec(&r.Spec)
		}
	case protocol.TaskControlKind_IssueNew:
		if r := req.IssueNew(); r != nil {
			add(r.BodyStreamId)
		}
	case protocol.TaskControlKind_IssueEdit:
		if r := req.IssueEdit(); r != nil {
			add(r.BodyStreamId)
		}
	case protocol.TaskControlKind_IssuePropose:
		if r := req.IssuePropose(); r != nil {
			add(r.BodyStreamId)
		}
	case protocol.TaskControlKind_IssueDecide:
		if r := req.IssueDecide(); r != nil {
			add(r.BodyStreamId)
			add(part(r.Grant.GrantConditionsStreamId()))
		}
	case protocol.TaskControlKind_WorkspacePush:
		if r := req.WorkspacePush(); r != nil {
			add(r.BodyStreamId)
		}
	case protocol.TaskControlKind_CapsRequest:
		if r := req.CapsRequest(); r != nil {
			add(r.ReasonStreamId)
		}
	case protocol.TaskControlKind_CapsRequestDecide:
		if r := req.CapsRequestDecide(); r != nil {
			add(r.ScopeStreamId)
		}
	}
	return out
}

// discardPayloadStreams cancels every body stream a refused request named,
// off the receive loop that delivers their frames.
func discardPayloadStreams(conn ConnHandle, req *protocol.TaskControlRequest) {
	for _, id := range payloadStreamsOf(req) {
		go discardPayloadStream(conn, id)
	}
}

// agentHandleReadSeq answers a request for one retained message by seq.
//
// Board.Retained searches every ring, so the subscription check below is the
// whole of this op's scoping — without it, one request per integer reads the
// entire board, and seqs are global and consecutive. It also merges "gone"
// with "not yours" into one NotFound: a distinguishable refusal would still
// answer "does seq N exist?" for every seq.

// agentHandleInboxAdvance serves the read that moves the task's delivery mark.
// Only the runner-injected UserPromptSubmit hook sends it.
//
// The body is agentHandleInbox's, minus the client-supplied cursor and the
// next_cursor in the reply: the position is the server's (topic.shown, per
// task), so the client neither asserts one nor is told one. Board.InboxAdvance
// collects and marks under a single acquisition of each topic's lock, so nothing
// is returned here without also having been recorded as delivered.

// agentHandlePurge destroys a topic's retained-message ring. Gated by
// Capability_BoardPurge (distinct from Prune): purge drops live retained messages on
// a possibly-shared topic, so a confined task must be granted it explicitly.

// agentHandleRetract withdraws one message the CALLER published. The withdrawn
// message leaves every agent-facing path (deliver / inbox / wait / read_seq /
// list_retained) and stays only on the operator surfaces, so a task can drop a
// spent instruction at agent speed without shrinking the window a human has to
// audit what was said.
//
// There is NO capability gate here, and that is the design rather than an
// omission. Purge needs Capability_BoardPurge because it can destroy a topic full
// of other agents' unread messages; retract reaches exactly the bytes the
// caller wrote and nothing else, so the authority argument is authorship, not
// a grantable bit. The gate lives in Board.RetractSeq, which matches FromTask
// against the caller's authenticated task id.
//
// Both failure modes answer not_found — see RetractStatus in agentboard.bgn
// for why "not yours" must not be distinguishable.

// agentHandleListRetained returns a topic's retained ring as metadata only (no
// payload bytes). It is the content-blind targeting step for a seq-scoped
// purge: the caller picks a seq by sender / size / time without ingesting a
// payload that might itself trip a moderation gate.
//
// No capability gate (helloed only). It is a KEYED read of a topic the caller
// must already name — not a discovery sweep (that is list_topics, which
// board_observe gates). It never surfaces more than the caller could read: the
// whole ring on its own and group topics, only its own rows on a topic whose
// subscription is gated (reach spec D15). Destruction (purge) still needs
// Capability_BoardPurge; reading does not.
