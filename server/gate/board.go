package gate

import (
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// The board's checks (spec §5.7, authz gate P4 Task 3). Only a task's
// connection holds a board state: an agent-face check refuses every other
// identity before it asks agentboard. Reach stays
// agentboard's (D13): each check asks Facts for agentboard's own decision and,
// when it holds, mints the permit the server's board wrapper takes. A board
// permit covers one topic, and its target is the task that acts ("" for the
// operator), so a wrapper that stamps a sender refuses a permit minted for
// another.

// Markers for the board permits that are not a LaterID.
type (
	// BoardRead: the agent connection may read the topic (Readable).
	BoardRead struct{}
	// BoardSubscribed: the agent connection reads the topic through its
	// subscriptions (Subscribes).
	BoardSubscribed struct{}
	// BoardMember: the task a board membership names is in the caller's
	// board_member scope and is not the caller.
	BoardMember struct{}
	// KindAdmitted: the Router admitted the request's kind (Call.KindPermit).
	KindAdmitted struct{}
)

func topicPermit[L any](actor, topic string, object uint64) Permit[L] {
	return Permit[L]{target: actor, topic: topic, object: object, ok: true}
}

// RequireBoardReach is a publish from the agent connection cid (agent send,
// an await's board sink at arm). The operator is not reach-checked: the
// operator face publishes anywhere.
func (p Principal) RequireBoardReach(cid objproto.ConnectionID, topic string) (Permit[BoardReach], bool) {
	if topic == "" {
		return Permit[BoardReach]{}, false
	}
	if !p.IsOperator() && (p.id.kind != identityTask || !p.f.BoardPublishable(cid, topic)) {
		return Permit[BoardReach]{}, false
	}
	return topicPermit[BoardReach](p.actorHex(), topic, 0), true
}

// RequireBoardReachBy is a publish a task makes through an operator-face
// request, or a watcher's fire, where no agent board state is at hand: its
// contacts are those of any board state the task holds (PublishableBy).
func (p Principal) RequireBoardReachBy(topic string) (Permit[BoardReach], bool) {
	if topic == "" {
		return Permit[BoardReach]{}, false
	}
	if !p.IsOperator() && (p.id.kind != identityTask || !p.f.BoardPublishableBy(p.id.task, topic)) {
		return Permit[BoardReach]{}, false
	}
	return topicPermit[BoardReach](p.actorHex(), topic, 0), true
}

// RequireGrantReach is a board join's bound: the caller hands out only a
// topic it may publish on itself, contacts excluded (GrantableBy).
func (p Principal) RequireGrantReach(topic string) (Permit[GrantReach], bool) {
	if topic == "" {
		return Permit[GrantReach]{}, false
	}
	if !p.IsOperator() && (p.id.kind != identityTask || !p.f.BoardGrantableBy(p.id.task, topic)) {
		return Permit[GrantReach]{}, false
	}
	return topicPermit[GrantReach](p.actorHex(), topic, 0), true
}

// RequireBoardRead is an agent read of a topic.
func (p Principal) RequireBoardRead(cid objproto.ConnectionID, topic string) (Permit[BoardRead], bool) {
	if topic == "" || p.id.kind != identityTask || !p.f.BoardReadable(cid, topic) {
		return Permit[BoardRead]{}, false
	}
	return topicPermit[BoardRead](p.actorHex(), topic, 0), true
}

// RequireBoardArchive is an agent read of an archive by id: the archive's
// topic must be readable.
func (p Principal) RequireBoardArchive(cid objproto.ConnectionID, id string) (Permit[BoardRead], bool) {
	topic, ok := p.f.BoardArchiveTopic(id)
	if !ok {
		return Permit[BoardRead]{}, false
	}
	return p.RequireBoardRead(cid, topic)
}

// RequireBoardSubscribed is an agent read through its subscriptions.
func (p Principal) RequireBoardSubscribed(cid objproto.ConnectionID, topic string) (Permit[BoardSubscribed], bool) {
	if topic == "" || p.id.kind != identityTask || !p.f.BoardSubscribes(cid, topic) {
		return Permit[BoardSubscribed]{}, false
	}
	return topicPermit[BoardSubscribed](p.actorHex(), topic, 0), true
}

// RequireBoardSeq is an agent read of one retained message by seq: the topic
// it is on must be subscribed. The permit names the seq as its object.
func (p Principal) RequireBoardSeq(cid objproto.ConnectionID, seq uint64) (Permit[BoardSubscribed], bool) {
	topic, ok := p.f.BoardSeqTopic(seq)
	if !ok {
		return Permit[BoardSubscribed]{}, false
	}
	sub, ok := p.RequireBoardSubscribed(cid, topic)
	if !ok {
		return Permit[BoardSubscribed]{}, false
	}
	sub.object = seq
	return sub, true
}

// RequireBoardMember is a membership request's target: in board_member's
// scope and not the caller itself — a self-join would turn what the caller may
// publish now (a revocable board_peer) into a membership that outlives it.
func (p Principal) RequireBoardMember(targetHex string) (Permit[BoardMember], bool) {
	if targetHex == "" || targetHex == p.actorHex() {
		return Permit[BoardMember]{}, false
	}
	bit, _ := authority.CentralCap(protocol.TaskControlKind_BoardMembership)
	if !p.InScope(bit, targetHex) {
		return Permit[BoardMember]{}, false
	}
	return permitFor[BoardMember](targetHex, 0), true
}

// TopicRead admits reading a topic: an agent's read or subscription permit
// for its one topic, or the operator face's board_observe admission for every
// topic. The server's board read wrappers take one.
type TopicRead interface {
	CoversRead(topic string) bool
	// All reports an admission for every topic: what a listing across
	// topics (board topics, every topic's subscribers) needs.
	All() bool
	sealed()
}

type topicRead struct {
	topic string
	all   bool
}

func (r topicRead) CoversRead(topic string) bool { return topic != "" && (r.all || r.topic == topic) }
func (r topicRead) All() bool                    { return r.all }
func (topicRead) sealed()                        {}

// ReadOf is an agent's read permit as a TopicRead.
func ReadOf(p Permit[BoardRead]) TopicRead {
	if !p.ok {
		return topicRead{}
	}
	return topicRead{topic: p.topic, all: p.anyTopic}
}

// SubscribedOf is an agent's subscription permit as a TopicRead.
func SubscribedOf(p Permit[BoardSubscribed]) TopicRead {
	if !p.ok {
		return topicRead{}
	}
	return topicRead{topic: p.topic, all: p.anyTopic}
}

// Observing is the Router's admission of a kind whose central bit is
// board_observe, as a TopicRead over every topic; any other admission reads
// nothing.
func Observing(k Permit[KindAdmitted]) TopicRead {
	if !k.ok {
		return topicRead{}
	}
	if bit, ok := authority.CentralCap(protocol.TaskControlKind(k.object)); !ok || bit != protocol.Capability_BoardObserve {
		return topicRead{}
	}
	return topicRead{all: true}
}

// TestObserving is a TopicRead over every topic, for a test that calls a
// board read as the operator. The server's guard test (G4) refuses a call to
// it from any non-test server file.
func TestObserving() TopicRead { return topicRead{all: true} }
