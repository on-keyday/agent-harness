package gate

import (
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// The board permits (authz gate P4, Task 3): each is minted only from
// agentboard's own decision, read through Facts, and covers one topic and
// the task that may act on it.

var boardCID = objproto.MustParseConnectionID("ws:127.0.0.1:9100-1")

func TestRequireBoardReach(t *testing.T) {
	f, _, c, _, _ := family()
	f.board.publishable[cidKey(boardCID, "chat.x")] = true
	task := Resolve(f, TaskIdentity(c, noKey))

	p, ok := task.RequireBoardReach(boardCID, "chat.x")
	if !ok || !p.CoversTopic("chat.x") || p.Target() != hexOf(c) {
		t.Fatalf("publishable topic: ok=%v covers=%v target=%q", ok, p.CoversTopic("chat.x"), p.Target())
	}
	if p.CoversTopic("chat.y") || p.CoversTopic("") {
		t.Error("the permit covers another topic")
	}
	if _, ok := task.RequireBoardReach(boardCID, "chat.y"); ok {
		t.Error("a topic agentboard refuses was admitted")
	}
	if _, ok := task.RequireBoardReach(objproto.MustParseConnectionID("ws:127.0.0.1:9100-2"), "chat.x"); ok {
		t.Error("another connection's reach admitted the topic")
	}
	// The operator is not reach-checked (the operator face), and acts as no task.
	op, ok := Resolve(f, OperatorIdentity()).RequireBoardReach(boardCID, "anything")
	if !ok || !op.CoversTopic("anything") || op.Target() != "" {
		t.Errorf("operator: ok=%v target=%q", ok, op.Target())
	}
	if _, ok := Resolve(f, Identity{}).RequireBoardReach(boardCID, "chat.x"); ok {
		t.Error("no identity was admitted")
	}
	// The connection's state answers for its own task only (review fix I2).
	f.board.strangers[hexOf(c)] = true
	if _, ok := task.RequireBoardReach(boardCID, "chat.x"); ok {
		t.Error("a connection state that belongs to another task admitted the caller")
	}
}

func TestRequireBoardReachByAndGrantReach(t *testing.T) {
	f, _, c, _, _ := family()
	f.board.publishableBy[hexOf(c)+"|t1"] = true
	f.board.grantableBy[hexOf(c)+"|t2"] = true
	task := Resolve(f, TaskIdentity(c, noKey))
	if p, ok := task.RequireBoardReachBy("t1"); !ok || !p.CoversTopic("t1") || p.Target() != hexOf(c) {
		t.Errorf("RequireBoardReachBy(t1) = %v %v", ok, p.Target())
	}
	if _, ok := task.RequireBoardReachBy("t2"); ok {
		t.Error("RequireBoardReachBy admitted a topic PublishableBy refuses")
	}
	if p, ok := task.RequireGrantReach("t2"); !ok || !p.CoversTopic("t2") {
		t.Error("RequireGrantReach refused a grantable topic")
	}
	if _, ok := task.RequireGrantReach("t1"); ok {
		t.Error("RequireGrantReach admitted a topic GrantableBy refuses (publishable is not grantable)")
	}
	op := Resolve(f, OperatorIdentity())
	if _, ok := op.RequireBoardReachBy("x"); !ok {
		t.Error("operator refused")
	}
	if _, ok := op.RequireGrantReach("x"); !ok {
		t.Error("operator refused a grant")
	}
}

func TestRequireBoardReads(t *testing.T) {
	f, _, c, _, _ := family()
	f.board.readable[cidKey(boardCID, "r")] = true
	f.board.subscribes[cidKey(boardCID, "s")] = true
	f.board.seqTopic[7] = "s"
	f.board.seqTopic[8] = "r"
	f.board.archiveTopic["a1"] = "r"
	f.board.archiveTopic["a2"] = "s"
	task := Resolve(f, TaskIdentity(c, noKey))

	if p, ok := task.RequireBoardRead(boardCID, "r"); !ok || !p.CoversTopic("r") {
		t.Error("readable topic refused")
	}
	if _, ok := task.RequireBoardRead(boardCID, "s"); ok {
		t.Error("RequireBoardRead admitted a topic Readable refuses")
	}
	if p, ok := task.RequireBoardSubscribed(boardCID, "s"); !ok || !p.CoversTopic("s") {
		t.Error("subscribed topic refused")
	}
	if _, ok := task.RequireBoardSubscribed(boardCID, "r"); ok {
		t.Error("RequireBoardSubscribed admitted a topic Subscribes refuses")
	}
	if p, ok := task.RequireBoardSeq(boardCID, 7); !ok || !p.CoversTopic("s") || p.Object() != 7 {
		t.Errorf("seq 7 on a subscribed topic: ok=%v object=%d", ok, p.Object())
	}
	for _, seq := range []uint64{8, 9} { // on an unsubscribed topic; unknown
		if _, ok := task.RequireBoardSeq(boardCID, seq); ok {
			t.Errorf("seq %d admitted", seq)
		}
	}
	if p, ok := task.RequireBoardArchive(boardCID, "a1"); !ok || !p.CoversTopic("r") {
		t.Error("an archive of a readable topic refused")
	}
	for _, id := range []string{"a2", "missing"} {
		if _, ok := task.RequireBoardArchive(boardCID, id); ok {
			t.Errorf("archive %s admitted", id)
		}
	}
	// Agent-face reads have no operator short-circuit: an operator connection
	// holds no board state, so agentboard answers for it.
	if _, ok := Resolve(f, OperatorIdentity()).RequireBoardRead(boardCID, "x"); ok {
		t.Error("operator admitted to an agent read agentboard refuses")
	}
}

// RequireBoardMember is handleBoardMembership's target check: not the caller
// itself, and in board_member's scope.
func TestRequireBoardMember(t *testing.T) {
	f, _, c, g, u := family()
	task := Resolve(f, TaskIdentity(c, noKey))
	if p, ok := task.RequireBoardMember(hexOf(g)); !ok || !p.Covers(hexOf(g), 0) {
		t.Error("a descendant in scope refused")
	}
	if _, ok := task.RequireBoardMember(hexOf(c)); ok {
		t.Error("the caller itself admitted")
	}
	if _, ok := task.RequireBoardMember(hexOf(u)); ok {
		t.Error("a task outside board_member's scope admitted")
	}
	if _, ok := Resolve(f, OperatorIdentity()).RequireBoardMember(hexOf(u)); !ok {
		t.Error("operator refused")
	}
}

// KindPermit is the Router's admission of the request's kind, for a handler
// whose effect is guarded by the kind's central bit alone (BoardSend, the
// operator's board reads).
func TestKindPermitNamesTheAdmittedKind(t *testing.T) {
	f, _, _, _, _ := family()
	var got Permit[KindAdmitted]
	r := NewRouter(f, testRoutes{
		protocol.TaskControlKind_BoardTopics: {Target: Topic(), OutOfReach: func(*protocol.TaskControlRequest) protocol.TaskControlResponse {
			return protocol.TaskControlResponse{}
		}, Handle: func(c *Call[*recConn]) { got = c.KindPermit() }},
	}, discardInto)
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_BoardTopics}}
	r.Serve(&recConn{}, OperatorIdentity(), req)
	if !got.Covers("", uint64(protocol.TaskControlKind_BoardTopics)) {
		t.Fatal("the admission does not name BoardTopics")
	}
	if got.Covers("", uint64(protocol.TaskControlKind_BoardSend)) {
		t.Fatal("the admission covers another kind")
	}
	var zero Permit[KindAdmitted]
	if zero.Covers("", uint64(protocol.TaskControlKind_BoardTopics)) {
		t.Fatal("the zero admission covers a kind")
	}
}

func TestTestTopicPermitCoversAnyWhenEmpty(t *testing.T) {
	if p := TestTopicPermit[BoardReach]("", ""); !p.CoversTopic("x") || !p.Covers("abc", 0) {
		t.Error("an empty test permit does not cover everything")
	}
	if p := TestTopicPermit[BoardReach]("", "t"); p.CoversTopic("u") {
		t.Error("a test permit for t covers u")
	}
}

// TopicRead is what a board read wrapper takes: an agent's read or
// subscription permit covers its one topic; the operator face's board_observe
// admission covers every topic; any other kind's admission covers none.
func TestTopicRead(t *testing.T) {
	f, _, c, _, _ := family()
	f.board.readable[cidKey(boardCID, "r")] = true
	f.board.subscribes[cidKey(boardCID, "s")] = true
	task := Resolve(f, TaskIdentity(c, noKey))
	rp, _ := task.RequireBoardRead(boardCID, "r")
	sp, _ := task.RequireBoardSubscribed(boardCID, "s")
	for name, c := range map[string]struct {
		r    TopicRead
		want map[string]bool
		all  bool
	}{
		"read":       {ReadOf(rp), map[string]bool{"r": true}, false},
		"subscribed": {SubscribedOf(sp), map[string]bool{"s": true}, false},
		"zero read":  {ReadOf(Permit[BoardRead]{}), map[string]bool{}, false},
		"observe":    {Observing(permitFor[KindAdmitted]("", uint64(protocol.TaskControlKind_BoardRead))), map[string]bool{"r": true, "s": true, "x": true}, true},
		"send kind":  {Observing(permitFor[KindAdmitted]("", uint64(protocol.TaskControlKind_BoardSend))), map[string]bool{}, false},
		"zero admit": {Observing(Permit[KindAdmitted]{}), map[string]bool{}, false},
	} {
		for _, topic := range []string{"r", "s", "x"} {
			if got := c.r.CoversRead(topic); got != c.want[topic] {
				t.Errorf("%s: CoversRead(%s) = %v", name, topic, got)
			}
		}
		if got := c.r.CoversRead(""); got != c.all {
			t.Errorf("%s: CoversRead(\"\") = %v, want %v (only an every-topic read covers a topic it was not checked for)", name, got, c.all)
		}
		if got := c.r.All(); got != c.all {
			t.Errorf("%s: All() = %v", name, got)
		}
	}
}
