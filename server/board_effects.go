package server

import (
	"encoding/hex"
	"errors"

	"github.com/on-keyday/agent-harness/agentboard"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// The board effects a reach check guards (spec §5.7, authz gate P4 Task 3).
// Each wrapper takes the permit its check minted and refuses unless the permit
// covers the topic it acts on -- and, for a write that stamps who did it, the
// task it stamps. G2 (gate.RawStoreAccess) lets only these functions call the
// raw Board methods they wrap.

// errBoardNotPermitted is a wrapper's refusal: the permit was checked against
// another topic or another actor. A handler that checked before calling never
// sees it.
var errBoardNotPermitted = errors.New("board: the permit does not cover this effect")

// boardMessage is one publish: what it carries, who it is from and how it is
// routed. The wrappers turn it into the board's send options themselves, so
// nothing about a publish reaches the board past their checks.
type boardMessage struct {
	payload     []byte
	fromRunner  protocol.RunnerID
	from        protocol.TaskID
	fromHost    string
	fromProfile string
	inReplyTo   uint64
	// replyTo is a declared reply route: a topic the sender's own reach covers
	// (it becomes the recipient's contact), so it needs a permit of its own.
	replyTo string
	// senderKind is stamped on the row; zero is an agent. boardSend refuses
	// the operator, whose publish is boardSendAdmitted's.
	senderKind  protocol.SenderKind
	noRetire    bool
	noContact   bool
	excludeSelf bool
	noWake      bool
}

// options is m's routing as the board's send options, the reply route and
// the sender kind included.
func (m boardMessage) options() []agentboard.SendOption {
	var opts []agentboard.SendOption
	if m.senderKind != protocol.SenderKind_Agent {
		opts = append(opts, agentboard.WithSenderKind(m.senderKind))
	}
	if m.replyTo != "" {
		opts = append(opts, agentboard.WithReplyTo(m.replyTo))
	}
	if m.noRetire {
		opts = append(opts, agentboard.NoRetireOnReply())
	}
	if m.noContact {
		opts = append(opts, agentboard.NoContact())
	}
	if m.excludeSelf {
		opts = append(opts, agentboard.WithExcludeSelf())
	}
	if m.noWake {
		opts = append(opts, agentboard.WithNoWake())
	}
	return opts
}

// taskHexOrEmpty is the hex a permit names for task: "" for the zero task,
// which is how the operator acts.
func taskHexOrEmpty(task protocol.TaskID) string {
	if task.Id == ([16]byte{}) {
		return ""
	}
	return hex.EncodeToString(task.Id[:])
}

// boardSend publishes m on topic under p (agent send, a watcher's board fire).
// replyTo is the permit for m.replyTo, zero when m declares none.
func (h *TaskHandler) boardSend(p, replyTo gate.Permit[gate.BoardReach], topic string, m boardMessage) (uint64, int, error) {
	from := taskHexOrEmpty(m.from)
	if !p.CoversTopic(topic) || !p.Covers(from, 0) || m.senderKind == protocol.SenderKind_Operator {
		return 0, 0, errBoardNotPermitted
	}
	if m.replyTo != "" && (!replyTo.CoversTopic(m.replyTo) || !replyTo.Covers(from, 0)) {
		return 0, 0, errBoardNotPermitted
	}
	return h.Board.Send(topic, m.payload, m.fromRunner, m.from, m.fromHost, m.fromProfile, m.inReplyTo, m.options()...)
}

// boardSendAdmitted is the operator-face publish (board_send): its kind's
// central bit is the whole of its check, so it takes the Router's admission
// of that kind, for any topic and any declared reply route (P-5). It is
// stamped sender_kind=operator and attributed to the admitted caller.
func (h *TaskHandler) boardSendAdmitted(k gate.Permit[gate.KindAdmitted], topic string, m boardMessage) (uint64, int, error) {
	if !k.Covers(taskHexOrEmpty(m.from), uint64(protocol.TaskControlKind_BoardSend)) {
		return 0, 0, errBoardNotPermitted
	}
	m.senderKind = protocol.SenderKind_Operator
	return h.Board.Send(topic, m.payload, m.fromRunner, m.from, m.fromHost, m.fromProfile, m.inReplyTo, m.options()...)
}

// boardRetain sets topic's retention; r.SetBy is the permit's actor.
func (h *TaskHandler) boardRetain(p gate.Permit[gate.BoardReach], topic string, r agentboard.Retention) error {
	if !p.CoversTopic(topic) || !p.Covers(taskHexOrEmpty(r.SetBy), 0) {
		return errBoardNotPermitted
	}
	return h.Board.Retain(topic, r)
}

func (h *TaskHandler) boardClearRetain(p gate.Permit[gate.BoardReach], topic string) error {
	if !p.CoversTopic(topic) {
		return errBoardNotPermitted
	}
	return h.Board.ClearRetain(topic)
}

func (h *TaskHandler) boardFlush(p gate.Permit[gate.BoardReach], topic string) (uint64, int, error) {
	if !p.CoversTopic(topic) {
		return 0, 0, errBoardNotPermitted
	}
	return h.Board.Flush(topic)
}

// boardArchive freezes topic's history; by is the permit's actor.
func (h *TaskHandler) boardArchive(p gate.Permit[gate.BoardReach], topic string, by protocol.TaskID) (agentboard.ArchiveInfo, error) {
	if !p.CoversTopic(topic) || !p.Covers(taskHexOrEmpty(by), 0) {
		return agentboard.ArchiveInfo{}, errBoardNotPermitted
	}
	return h.Board.Archive(topic, by)
}

// coversMember reports whether m was checked against task.
func coversMember(m gate.Permit[gate.BoardMember], task protocol.TaskID) bool {
	return task.Id != ([16]byte{}) && m.Covers(hex.EncodeToString(task.Id[:]), 0)
}

// boardJoin makes task a member of topic: m admitted the task, g the topic
// (the caller may hand out publishing on it).
func (h *TaskHandler) boardJoin(g gate.Permit[gate.GrantReach], m gate.Permit[gate.BoardMember], task protocol.TaskID, topic string) error {
	if !g.CoversTopic(topic) || !coversMember(m, task) {
		return errBoardNotPermitted
	}
	return h.Board.Join(task, topic)
}

// boardSubscribeTask subscribes task to topic. Reach for the subscription is
// the task's own, decided inside the board (SubscribeTask).
func (h *TaskHandler) boardSubscribeTask(m gate.Permit[gate.BoardMember], task protocol.TaskID, topic string) error {
	if !coversMember(m, task) {
		return errBoardNotPermitted
	}
	return h.Board.SubscribeTask(task, topic)
}

func (h *TaskHandler) boardUnsubscribeTask(m gate.Permit[gate.BoardMember], task protocol.TaskID, topic string) error {
	if !coversMember(m, task) {
		return errBoardNotPermitted
	}
	h.Board.UnsubscribeTask(task, topic)
	return nil
}

func (h *TaskHandler) boardLeave(m gate.Permit[gate.BoardMember], task protocol.TaskID, topic string) error {
	if !coversMember(m, task) {
		return errBoardNotPermitted
	}
	h.Board.Leave(task, topic)
	return nil
}
