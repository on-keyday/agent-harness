package server

import (
	"encoding/hex"
	"testing"

	"github.com/on-keyday/agent-harness/agentboard"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// The gate's board facts are agentboard's own decisions for the board state
// the connection holds (authz gate P4, P-4): the gate keeps no copy of them.
func TestGateBoardFactsAreAgentboards(t *testing.T) {
	h, conn, st, tid := reachHandler(t, protocol.Capability_BoardPeer)
	recordTask(t, h, conn.ConnectionID(), hex.EncodeToString(tid.Id[:]))
	other := agentboard.SelfTopic(protocol.TaskID{Id: [16]byte{0xee}})
	own := agentboard.SelfTopic(tid)
	if err := h.Board.Subscribe(st, own); err != nil {
		t.Fatal(err)
	}
	seq, _, err := h.Board.Send(own, []byte("x"), protocol.RunnerID{}, tid, "", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	f := gateFacts{h}
	cid := conn.ConnectionID()
	for _, topic := range []string{own, other, "free", agentboard.OperatorTopic} {
		if got, want := f.BoardPublishable(cid, tid, topic), h.Board.Publishable(st, topic); got != want {
			t.Errorf("BoardPublishable(%s) = %v, agentboard says %v", topic, got, want)
		}
		if got, want := f.BoardReadable(cid, tid, topic), h.Board.Readable(st, topic); got != want {
			t.Errorf("BoardReadable(%s) = %v, agentboard says %v", topic, got, want)
		}
		if got, want := f.BoardSubscribes(cid, tid, topic), h.Board.Subscribes(st, topic); got != want {
			t.Errorf("BoardSubscribes(%s) = %v, agentboard says %v", topic, got, want)
		}
		if got, want := f.BoardPublishableBy(tid, topic), h.Board.PublishableBy(tid, topic); got != want {
			t.Errorf("BoardPublishableBy(%s) = %v, agentboard says %v", topic, got, want)
		}
		if got, want := f.BoardGrantableBy(tid, topic), h.Board.GrantableBy(tid, topic); got != want {
			t.Errorf("BoardGrantableBy(%s) = %v, agentboard says %v", topic, got, want)
		}
	}
	if topic, ok := f.BoardSeqTopic(seq); !ok || topic != own {
		t.Errorf("BoardSeqTopic(%d) = %q %v, want %q", seq, topic, ok, own)
	}
	if _, ok := f.BoardSeqTopic(seq + 1000); ok {
		t.Error("an unknown seq has a topic")
	}
	// A connection that holds no board state is answered no, whatever the topic.
	stranger := objproto.MustParseConnectionID("ws:127.0.0.1:9199-1")
	h.BoardConnState = func(c objproto.ConnectionID) *agentboard.ConnState {
		if c == cid {
			return st
		}
		return nil
	}
	if f.BoardPublishable(stranger, tid, own) || f.BoardReadable(stranger, tid, own) || f.BoardSubscribes(stranger, tid, own) {
		t.Error("a connection with no board state was answered yes")
	}
}

// Review fix I2: a connection's board state answers only for the task it
// belongs to; asked about another task, the gate's board facts say no.
func TestGateBoardFactsBindTheStateToItsTask(t *testing.T) {
	h, conn, _, tid := reachHandler(t, protocol.Capability_BoardPeer)
	other := protocol.TaskID{Id: [16]byte{0xee}}
	f := gateFacts{h}
	cid := conn.ConnectionID()
	own := agentboard.SelfTopic(tid)
	if !f.BoardPublishable(cid, tid, own) || !f.BoardReadable(cid, tid, own) {
		t.Fatal("the state's own task was refused its own chat")
	}
	if f.BoardPublishable(cid, other, own) || f.BoardReadable(cid, other, own) || f.BoardSubscribes(cid, other, own) {
		t.Error("a connection's board state answered for another task")
	}
}
