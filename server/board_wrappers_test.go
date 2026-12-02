package server

import (
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/agentboard"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// The board wrappers (authz gate P4 Task 3) act only on what their permit was
// checked against: its topic, and for a write that stamps a sender, its actor.

func TestBoardSendActsOnlyUnderItsPermit(t *testing.T) {
	h, _ := newBoardTestHandler(t)
	a := protocol.TaskID{Id: [16]byte{0xa1}}
	b := protocol.TaskID{Id: [16]byte{0xb2}}
	aHex := hex.EncodeToString(a.Id[:])
	onT := gate.TestTopicPermit[gate.BoardReach](aHex, "t")
	msg := boardMessage{payload: []byte("x"), from: a}

	if _, _, err := h.boardSend(onT, gate.Permit[gate.BoardReach]{}, "u", msg); !errors.Is(err, errBoardNotPermitted) {
		t.Errorf("a permit for t sent on u: %v", err)
	}
	if _, _, err := h.boardSend(onT, gate.Permit[gate.BoardReach]{}, "t", boardMessage{payload: []byte("x"), from: b}); !errors.Is(err, errBoardNotPermitted) {
		t.Errorf("a permit for a sent as b: %v", err)
	}
	withReply := msg
	withReply.replyTo = "r"
	if _, _, err := h.boardSend(onT, gate.Permit[gate.BoardReach]{}, "t", withReply); !errors.Is(err, errBoardNotPermitted) {
		t.Errorf("a reply route no permit covers was declared: %v", err)
	}
	if _, _, err := h.boardSend(onT, gate.TestTopicPermit[gate.BoardReach](aHex, "r"), "t", withReply); err != nil {
		t.Errorf("a covered send with a covered reply route: %v", err)
	}
	if msgs, _ := h.Board.ListRetained("t"); len(msgs) != 1 || msgs[0].ReplyToTopic != "r" || msgs[0].FromTask != a {
		t.Fatalf("t holds %+v, want the one send from a with reply route r", msgs)
	}
	if msgs, _ := h.Board.ListRetained("u"); len(msgs) != 0 {
		t.Fatal("a refused send reached u")
	}
}

func TestBoardWritesActOnlyOnTheirTopic(t *testing.T) {
	h, _ := newBoardTestHandler(t)
	onT := gate.TestTopicPermit[gate.BoardReach]("", "t")
	if err := h.boardRetain(onT, "u", agentboard.Retention{TTL: time.Hour, SetAt: time.Now()}); !errors.Is(err, errBoardNotPermitted) {
		t.Errorf("retain on u: %v", err)
	}
	if err := h.boardClearRetain(onT, "u"); !errors.Is(err, errBoardNotPermitted) {
		t.Errorf("clear retain on u: %v", err)
	}
	if _, _, err := h.boardFlush(onT, "u"); !errors.Is(err, errBoardNotPermitted) {
		t.Errorf("flush of u: %v", err)
	}
	if _, err := h.boardArchive(onT, "u", protocol.TaskID{}); !errors.Is(err, errBoardNotPermitted) {
		t.Errorf("archive of u: %v", err)
	}
	task := protocol.TaskID{Id: [16]byte{0xc3}}
	member := gate.TestPermit[gate.BoardMember](hex.EncodeToString(task.Id[:]), 0)
	other := protocol.TaskID{Id: [16]byte{0xd4}}
	if err := h.boardSubscribeTask(member, other, "t"); !errors.Is(err, errBoardNotPermitted) {
		t.Errorf("subscribe of another task: %v", err)
	}
	if err := h.boardJoin(gate.TestTopicPermit[gate.GrantReach]("", "t"), member, task, "u"); !errors.Is(err, errBoardNotPermitted) {
		t.Errorf("join of u under a grant for t: %v", err)
	}
	if err := h.boardJoin(gate.TestTopicPermit[gate.GrantReach]("", "t"), member, other, "t"); !errors.Is(err, errBoardNotPermitted) {
		t.Errorf("join of another task: %v", err)
	}
}

func TestBoardReadsActOnlyOnCoveredTopics(t *testing.T) {
	h, _ := newBoardTestHandler(t)
	seqT, _, err := h.Board.Send("t", []byte("x"), protocol.RunnerID{}, protocol.TaskID{}, "", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.Board.Send("u", []byte("y"), protocol.RunnerID{}, protocol.TaskID{}, "", "", 0); err != nil {
		t.Fatal(err)
	}
	var readU gate.TopicRead = gate.ReadOf(gate.Permit[gate.BoardRead]{}) // reads nothing
	if _, ok := h.boardRetained(readU, seqT); ok {
		t.Error("a message on an uncovered topic was read by seq")
	}
	if _, found := h.boardListRetained(readU, "t"); found {
		t.Error("an uncovered topic was listed")
	}
	if topics := h.boardListTopics(readU); topics != nil {
		t.Error("a TopicRead for no topic listed every topic")
	}
	all := gate.TestObserving()
	if m, ok := h.boardRetained(all, seqT); !ok || m.Topic != "t" {
		t.Errorf("board_observe read of seq %d: %+v %v", seqT, m, ok)
	}
	if topics := h.boardListTopics(all); len(topics) != 2 {
		t.Errorf("board_observe listed %d topics, want 2", len(topics))
	}
}

// Review fix I1: a send's routing and sender kind are fields the wrapper turns
// into options itself, so nothing reaches the board past its checks: the
// agent-face send cannot claim the operator, and the operator-face send is
// bound to the admitted caller.
func TestBoardSendBoundsSenderKindAndActor(t *testing.T) {
	h, _ := newBoardTestHandler(t)
	a := protocol.TaskID{Id: [16]byte{0xa1}}
	aHex := hex.EncodeToString(a.Id[:])
	onT := gate.TestTopicPermit[gate.BoardReach](aHex, "t")
	if _, _, err := h.boardSend(onT, gate.Permit[gate.BoardReach]{}, "t",
		boardMessage{payload: []byte("x"), from: a, senderKind: protocol.SenderKind_Operator}); !errors.Is(err, errBoardNotPermitted) {
		t.Errorf("an agent-face send claimed the operator: %v", err)
	}
	if _, _, err := h.boardSend(onT, gate.Permit[gate.BoardReach]{}, "t",
		boardMessage{payload: []byte("x"), from: a, senderKind: protocol.SenderKind_Credential, noContact: true}); err != nil {
		t.Errorf("a credential's send: %v", err)
	}
	if msgs, _ := h.Board.ListRetained("t"); len(msgs) != 1 || msgs[0].SenderKind != protocol.SenderKind_Credential || !msgs[0].NoContact {
		t.Fatalf("t holds %+v, want one credential send with no_contact", msgs)
	}
	asA := gate.TestPermit[gate.KindAdmitted](aHex, uint64(protocol.TaskControlKind_BoardSend))
	b := protocol.TaskID{Id: [16]byte{0xb2}}
	if _, _, err := h.boardSendAdmitted(asA, "u", boardMessage{payload: []byte("y"), from: b}); !errors.Is(err, errBoardNotPermitted) {
		t.Errorf("an operator-face send admitted for a stamped b: %v", err)
	}
}
