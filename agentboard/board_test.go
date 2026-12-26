package agentboard

import (
	"context"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

var testRid protocol.RunnerID
var testTid protocol.TaskID

func TestBoard_SendThenInboxReturnsMessage(t *testing.T) {
	b := newOpenBoard(Config{RingN: 64, TopicTTL: time.Hour, MaxTopics: 16, MaxPayload: 1024})
	defer b.Close()
	conn := b.Attach(protocol.RunnerID{}, protocol.TaskID{}, "test-host", "")
	defer b.Detach(conn)
	if err := b.Subscribe(conn, "topic/foo"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.Send("topic/foo", []byte("hello"), testRid, testTid, "test-host", "", 0); err != nil {
		t.Fatal(err)
	}
	msgs, _ := b.Inbox(conn, 0)
	if len(msgs) != 1 || string(msgs[0].Payload) != "hello" {
		t.Fatalf("inbox = %+v, want one message 'hello'", msgs)
	}
}

func TestBoard_WaitBlocksUntilMessageArrives(t *testing.T) {
	b := newOpenBoard(Config{RingN: 64, TopicTTL: time.Hour, MaxTopics: 16, MaxPayload: 1024})
	defer b.Close()
	conn := b.Attach(protocol.RunnerID{}, protocol.TaskID{}, "test-host", "")
	defer b.Detach(conn)
	_ = b.Subscribe(conn, "topic/bar")

	go func() {
		time.Sleep(20 * time.Millisecond)
		_, _, _ = b.Send("topic/bar", []byte("ping"), testRid, testTid, "test-host", "", 0)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	msgs, timedOut, _ := b.Wait(ctx, conn, "topic/bar", 0, 0)
	if timedOut {
		t.Fatal("Wait timed out unexpectedly")
	}
	if len(msgs) != 1 || string(msgs[0].Payload) != "ping" {
		t.Fatalf("wait = %+v, want one message 'ping'", msgs)
	}
}

func TestBoard_WaitTimesOut(t *testing.T) {
	b := newOpenBoard(Config{RingN: 64, TopicTTL: time.Hour, MaxTopics: 16, MaxPayload: 1024})
	defer b.Close()
	conn := b.Attach(protocol.RunnerID{}, protocol.TaskID{}, "test-host", "")
	defer b.Detach(conn)
	_ = b.Subscribe(conn, "topic/quiet")

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, timedOut, _ := b.Wait(ctx, conn, "topic/quiet", 0, 0)
	if !timedOut {
		t.Fatal("Wait should have timed out")
	}
}

func TestBoard_PayloadTooLargeRejected(t *testing.T) {
	b := newOpenBoard(Config{RingN: 64, TopicTTL: time.Hour, MaxTopics: 16, MaxPayload: 4})
	defer b.Close()
	if _, _, err := b.Send("topic/big", []byte("toolong"), testRid, testTid, "test-host", "", 0); err == nil {
		t.Fatal("expected payload_too_large error")
	}
}

// TestBoard_SubscriptionSurvivesDetach verifies the design fix: the per-task
// subscription set persists across ConnState lifecycles, so a subsequent
// agent reconnect for the same (rid, tid) sees previously-subscribed topics.
// This is what the dogfood UserPromptSubmit hook relies on.
func TestBoard_SubscriptionSurvivesDetach(t *testing.T) {
	b := newOpenBoard(Config{RingN: 64, TopicTTL: time.Hour, MaxTopics: 16, MaxPayload: 1024})
	defer b.Close()

	rid, tid := protocol.RunnerID{}, protocol.TaskID{}

	// Connection 1: subscribe.
	c1 := b.Attach(rid, tid, "test-host", "")
	if err := b.Subscribe(c1, "topic/persistent"); err != nil {
		t.Fatal(err)
	}
	b.Detach(c1)

	// Send while no connection is attached. Message should land in the topic
	// ring and become visible to a future Inbox call.
	if _, _, err := b.Send("topic/persistent", []byte("delivered"), testRid, testTid, "test-host", "", 0); err != nil {
		t.Fatal(err)
	}

	// Connection 2: same (rid, tid). Should inherit the subscription.
	c2 := b.Attach(rid, tid, "test-host", "")
	defer b.Detach(c2)
	msgs, _ := b.Inbox(c2, 0)
	if len(msgs) != 1 || string(msgs[0].Payload) != "delivered" {
		t.Fatalf("inbox after reattach = %+v, want one message 'delivered'", msgs)
	}
}

func TestBoard_RegisterTaskSeedsSelfTopic(t *testing.T) {
	b := newOpenBoard(Config{RingN: 64, TopicTTL: time.Hour, MaxTopics: 16, MaxPayload: 1024})
	defer b.Close()

	var rid protocol.RunnerID
	rid.Id = [16]byte{1}
	var tid protocol.TaskID
	tid.Id[0] = 0xab
	tid.Id[1] = 0xcd
	tid.Id[2] = 0xef
	tid.Id[3] = 0x01
	var ticket [16]byte
	ticket[0] = 1

	b.RegisterTask(rid, tid, ticket, "")

	if _, _, err := b.Send(SelfTopic(tid), []byte("hello"), testRid, testTid, "sender", "", 0); err != nil {
		t.Fatal(err)
	}

	c := b.Attach(rid, tid, "agent-host", "")
	defer b.Detach(c)
	msgs, _ := b.Inbox(c, 0)
	if len(msgs) != 1 || string(msgs[0].Payload) != "hello" {
		t.Fatalf("inbox after RegisterTask = %+v, want one message 'hello'", msgs)
	}
}

func TestBoard_RegisterTaskReseedsSelfTopicOnRunnerChange(t *testing.T) {
	b := newOpenBoard(Config{RingN: 64, TopicTTL: time.Hour, MaxTopics: 16, MaxPayload: 1024})
	defer b.Close()

	var rid1 protocol.RunnerID
	rid1.Id = [16]byte{1}

	// A DIFFERENT runner: two identities differ in their bytes, where they used
	// to differ in port and connection number.
	var rid2 protocol.RunnerID
	rid2.Id = [16]byte{2}

	var tid protocol.TaskID
	tid.Id[0] = 0xca
	tid.Id[1] = 0xfe
	tid.Id[2] = 0xba
	tid.Id[3] = 0xbe
	var ticket1, ticket2 [16]byte
	ticket1[0] = 1
	ticket2[0] = 2

	b.RegisterTask(rid1, tid, ticket1, "")
	b.RegisterTask(rid2, tid, ticket2, "")

	c2 := b.Attach(rid2, tid, "host2", "")
	defer b.Detach(c2)
	if _, _, err := b.Send(SelfTopic(tid), []byte("after-resume"), testRid, testTid, "sender", "", 0); err != nil {
		t.Fatal(err)
	}

	msgs, _ := b.Inbox(c2, 0)
	if len(msgs) != 1 || string(msgs[0].Payload) != "after-resume" {
		t.Fatalf("inbox after runner change = %+v, want one message 'after-resume'", msgs)
	}
}

// TestBoard_AttachHostOverridesRegisterTaskSeed pins the sender-attribution
// property: RegisterTask seeds the task's identity with an EMPTY hostname
// (it runs at assignment, before the agent has said hello), but the agent's
// Attach then overwrites it with the real hostname from the handshake. The send
// path (server agent_handler reads ac.state.Identity() and passes the host to
// Board.Send) must therefore stamp the real hostname on published messages —
// the RegisterTask "" seed must never leak into from_hostname. If a future
// change reordered these writes or dropped the Attach overwrite, this test
// fails instead of silently shipping empty attribution.
func TestBoard_AttachHostOverridesRegisterTaskSeed(t *testing.T) {
	b := newOpenBoard(Config{RingN: 64, TopicTTL: time.Hour, MaxTopics: 16, MaxPayload: 1024})
	defer b.Close()

	var rid protocol.RunnerID
	rid.Id = [16]byte{7}
	var tid protocol.TaskID
	tid.Id[0] = 0x5e
	tid.Id[1] = 0xed
	var ticket [16]byte
	ticket[0] = 9

	// Assignment: seeds identity with hostname "" (and the self topic). The
	// profile seeded here is whatever the task record said at dispatch time.
	b.RegisterTask(rid, tid, ticket, "stale-profile")

	// Agent hello: Attach carries the real hostname and the profile resolved
	// at hello time, overwriting both seeds.
	sender := b.Attach(rid, tid, "real-host", "claude")
	defer b.Detach(sender)

	// This is exactly what server agent_handler.go does on a Send RPC: it
	// derives the from_* attribution from the sending conn's Identity().
	gotRid, gotTid, gotHost, gotProfile := sender.Identity()
	if gotHost != "real-host" {
		t.Fatalf("Identity host = %q, want %q (Attach must overwrite RegisterTask's empty seed)", gotHost, "real-host")
	}
	if gotProfile != "claude" {
		t.Fatalf("Identity profile = %q, want %q (Attach must overwrite RegisterTask's seed)", gotProfile, "claude")
	}

	// End-to-end: a receiver on the sender's self topic must see the real
	// hostname in from_hostname, never the "" seed.
	var rrid protocol.RunnerID
	rrid.Id = [16]byte{8}
	var rtid protocol.TaskID
	rtid.Id[0] = 0xcc
	recv := b.Attach(rrid, rtid, "recv-host", "")
	defer b.Detach(recv)
	if err := b.Subscribe(recv, "chat.attr-test"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.Send("chat.attr-test", []byte("x"), gotRid, gotTid, gotHost, gotProfile, 0); err != nil {
		t.Fatal(err)
	}
	msgs, _ := b.Inbox(recv, 0)
	if len(msgs) != 1 {
		t.Fatalf("receiver inbox = %d messages, want 1", len(msgs))
	}
	if msgs[0].FromHostname != "real-host" {
		t.Fatalf("delivered from_hostname = %q, want %q (RegisterTask's empty seed leaked into attribution)", msgs[0].FromHostname, "real-host")
	}
	if msgs[0].FromAgentProfile != "claude" {
		t.Fatalf("delivered from_agent_profile = %q, want %q (RegisterTask's stale seed leaked into attribution)", msgs[0].FromAgentProfile, "claude")
	}
}

// TestBoard_RevokeDestroysTaskState verifies that Revoke clears the persistent
// subscription set, so a subsequent reconnect with the same (rid, tid) does
// NOT see the old subscriptions.
func TestBoard_RevokeDestroysTaskState(t *testing.T) {
	b := newOpenBoard(Config{RingN: 64, TopicTTL: time.Hour, MaxTopics: 16, MaxPayload: 1024})
	defer b.Close()

	rid, tid := protocol.RunnerID{}, protocol.TaskID{}

	c1 := b.Attach(rid, tid, "test-host", "")
	_ = b.Subscribe(c1, "topic/scoped")
	b.Detach(c1)

	// Revoke the (rid, tid) — destroys the taskState.
	b.Revoke(protoRunnerIDFromBoard(rid), protoTaskIDFromBoard(tid))

	if _, _, err := b.Send("topic/scoped", []byte("after-revoke"), testRid, testTid, "test-host", "", 0); err != nil {
		t.Fatal(err)
	}

	// New attach — fresh taskState, no inherited subscription.
	c2 := b.Attach(rid, tid, "test-host", "")
	defer b.Detach(c2)
	msgs, _ := b.Inbox(c2, 0)
	if len(msgs) != 0 {
		t.Fatalf("inbox after revoke = %+v, want empty (subscription should be gone)", msgs)
	}
}

// TestBoard_RevokeEvictsOrphanedTopics verifies that Revoke removes a topic
// that is no longer subscribed by any remaining task AND holds nothing, while
// preserving both a topic another task still subscribes to and one that still
// holds messages an operator could read (Amendment 2026-09-18d).
func TestBoard_RevokeEvictsOrphanedTopics(t *testing.T) {
	b := newOpenBoard(Config{RingN: 4, TopicTTL: time.Hour, MaxTopics: 16, MaxPayload: 1024})
	defer b.Close()

	var rid1, rid2 protocol.RunnerID
	rid1.Id = [16]byte{1}
	rid2.Id = [16]byte{1}
	tid1, tid2 := protocol.TaskID{Id: [16]byte{1}}, protocol.TaskID{Id: [16]byte{2}}

	c1 := b.Attach(rid1, tid1, "host1", "")
	c2 := b.Attach(rid2, tid2, "host2", "")

	_ = b.Subscribe(c1, "chat.task1")   // exclusive to task1, keeps its message
	_ = b.Subscribe(c1, "spent.topic")  // exclusive to task1, emptied before Revoke
	_ = b.Subscribe(c1, "shared.topic") // shared
	_ = b.Subscribe(c2, "shared.topic") // shared

	// Publish to each topic so they exist in b.topics.
	if _, _, err := b.Send("chat.task1", []byte("hi"), protoRunnerIDFromBoard(rid1), protoTaskIDFromBoard(tid1), "host1", "", 0); err != nil {
		t.Fatal(err)
	}
	spentSeq, _, err := b.Send("spent.topic", []byte("hi"), protoRunnerIDFromBoard(rid1), protoTaskIDFromBoard(tid1), "host1", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.Send("shared.topic", []byte("hi"), protoRunnerIDFromBoard(rid1), protoTaskIDFromBoard(tid1), "host1", "", 0); err != nil {
		t.Fatal(err)
	}
	if removed, found := b.PurgeSeq("spent.topic", spentSeq); !removed || !found {
		t.Fatalf("PurgeSeq = (removed %v, found %v), want (true, true)", removed, found)
	}

	b.Detach(c1)
	b.Revoke(protoRunnerIDFromBoard(rid1), protoTaskIDFromBoard(tid1))

	topics := b.ListTopics()
	names := make(map[string]bool, len(topics))
	for _, ts := range topics {
		names[ts.Name] = true
	}

	if !names["chat.task1"] {
		t.Error("chat.task1 still holds a message an operator can read; it must outlive its last subscriber")
	}
	if names["spent.topic"] {
		t.Error("spent.topic holds nothing and must still be evicted after Revoke")
	}
	if !names["shared.topic"] {
		t.Error("shared.topic should still be present (task2 is still subscribed)")
	}
}

// TestBoard_SendReportsDeliveredTo pins the count Send returns. Zero is the
// case that matters: it is what a publish to a topic nobody holds looks like,
// and before this count existed it was indistinguishable from a delivered one
// (the retained ring accepts the message either way and the status is still
// ok). The publisher-counts-itself case is pinned too, because the schema
// promises it and a self-ping to one's own chat.<short-id> must read as 1, not
// 0.
func TestBoard_SendReportsDeliveredTo(t *testing.T) {
	b := newOpenBoard(Config{RingN: 4, TopicTTL: time.Hour, MaxTopics: 16, MaxPayload: 1024})
	defer b.Close()

	var rid1, rid2 protocol.RunnerID
	rid1.Id = [16]byte{1}
	rid2.Id = [16]byte{1}
	tid1, tid2 := protocol.TaskID{Id: [16]byte{1}}, protocol.TaskID{Id: [16]byte{2}}
	c1 := b.Attach(rid1, tid1, "host1", "")
	c2 := b.Attach(rid2, tid2, "host2", "")
	pRid, pTid := protoRunnerIDFromBoard(rid1), protoTaskIDFromBoard(tid1)

	send := func(topic string) int {
		t.Helper()
		_, n, err := b.Send(topic, []byte("x"), pRid, pTid, "host1", "", 0)
		if err != nil {
			t.Fatalf("Send(%s): %v", topic, err)
		}
		return n
	}

	if n := send("nobody.holds.this"); n != 0 {
		t.Errorf("publish to an unsubscribed topic: delivered_to = %d, want 0", n)
	}
	_ = b.Subscribe(c2, "one.subscriber")
	if n := send("one.subscriber"); n != 1 {
		t.Errorf("one subscriber: delivered_to = %d, want 1", n)
	}
	_ = b.Subscribe(c1, "two.subscribers")
	_ = b.Subscribe(c2, "two.subscribers")
	if n := send("two.subscribers"); n != 2 {
		t.Errorf("two subscribers: delivered_to = %d, want 2", n)
	}
	// Publisher subscribes to its own target: it is a real recipient (it gets
	// the wake), so it counts.
	_ = b.Subscribe(c1, "self.ping")
	if n := send("self.ping"); n != 1 {
		t.Errorf("self-ping: delivered_to = %d, want 1 (publisher counts itself)", n)
	}
	// Unsubscribing takes the count back down — the value tracks live
	// subscriptions, not whether the topic was ever populated.
	b.Unsubscribe(c2, "one.subscriber")
	if n := send("one.subscriber"); n != 0 {
		t.Errorf("after unsubscribe: delivered_to = %d, want 0", n)
	}
}

// TestBoard_SendFiresOnDeliverForPublisherToo verifies that a (rid, tid)
// publishing on a topic it is itself subscribed to gets onDeliver like any
// other subscriber — so the server's task_wake hook reaches the publisher
// and a self-send on one's own chat.<short-id> works as a self-ping.
func TestBoard_SendFiresOnDeliverForPublisherToo(t *testing.T) {
	b := newOpenBoard(Config{RingN: 64, TopicTTL: time.Hour, MaxTopics: 16, MaxPayload: 1024})
	defer b.Close()

	var pubRid, subRid protocol.RunnerID
	pubRid.Id = [16]byte{1}
	subRid.Id = [16]byte{2}
	var pubTid, subTid protocol.TaskID
	pubTid.Id[0] = 0xaa
	subTid.Id[0] = 0xbb

	pubConn := b.Attach(pubRid, pubTid, "pub-host", "")
	defer b.Detach(pubConn)
	subConn := b.Attach(subRid, subTid, "sub-host", "")
	defer b.Detach(subConn)

	if err := b.Subscribe(pubConn, "topic/x"); err != nil {
		t.Fatal(err)
	}
	if err := b.Subscribe(subConn, "topic/x"); err != nil {
		t.Fatal(err)
	}

	pubProtoTid := protoTaskIDFromBoard(pubTid)
	subProtoTid := protoTaskIDFromBoard(subTid)

	var pubDeliveries, subDeliveries int
	b.SetOnDeliver(func(_ protocol.RunnerID, tid protocol.TaskID) {
		switch tid.Id {
		case pubProtoTid.Id:
			pubDeliveries++
		case subProtoTid.Id:
			subDeliveries++
		}
	})

	fromRid := protoRunnerIDFromBoard(pubRid)
	fromTid := protoTaskIDFromBoard(pubTid)
	if _, _, err := b.Send("topic/x", []byte("hello"), fromRid, fromTid, "pub-host", "", 0); err != nil {
		t.Fatal(err)
	}

	if pubDeliveries != 1 {
		t.Errorf("publisher onDeliver fired %d times; want 1 (self-wake is delivered)", pubDeliveries)
	}
	if subDeliveries != 1 {
		t.Errorf("subscriber onDeliver fired %d times; want 1", subDeliveries)
	}

	// The publisher's own inbox sees the message via the topic ring, as it
	// always has — the wake is what changed, not the retention.
	msgs, _ := b.Inbox(pubConn, 0)
	if len(msgs) != 1 || string(msgs[0].Payload) != "hello" {
		t.Errorf("publisher inbox = %+v, want one message 'hello'", msgs)
	}
}

func TestBoard_PurgeTopicDropsRetainedAndKeepsCursorValid(t *testing.T) {
	b := newOpenBoard(Config{RingN: 64, TopicTTL: time.Hour, MaxTopics: 16, MaxPayload: 1024})
	defer b.Close()
	conn := b.Attach(protocol.RunnerID{}, protocol.TaskID{}, "test-host", "")
	defer b.Detach(conn)
	if err := b.Subscribe(conn, "chat.poison"); err != nil {
		t.Fatal(err)
	}

	// Retain three messages, advance the consumer cursor past them.
	for _, p := range []string{"m1", "m2", "m3"} {
		if _, _, err := b.Send("chat.poison", []byte(p), testRid, testTid, "test-host", "", 0); err != nil {
			t.Fatal(err)
		}
	}
	_, cursor := b.Inbox(conn, 0)
	if cursor == 0 {
		t.Fatalf("cursor = 0 after three sends, want > 0")
	}

	// Purge drops the whole ring and reports the count.
	purged, found := b.PurgeTopic("chat.poison")
	if !found || purged != 3 {
		t.Fatalf("PurgeTopic = (purged=%d, found=%v), want (3, true)", purged, found)
	}

	// A since=0 re-read no longer resurfaces the purged payloads — this is the
	// whole point (a desync fallback that reads from 0 must come back empty).
	if msgs, _ := b.Inbox(conn, 0); len(msgs) != 0 {
		t.Fatalf("post-purge since=0 inbox = %+v, want empty", msgs)
	}

	// Purging again (or any unknown topic) is a no-op not_found.
	if purged, found := b.PurgeTopic("chat.poison"); found || purged != 0 {
		t.Fatalf("re-purge = (purged=%d, found=%v), want (0, false)", purged, found)
	}

	// seq is board-global, so a post-purge message gets a strictly higher seq
	// than the old cursor: the consumer's persisted cursor stays valid and the
	// fresh message is delivered exactly once.
	if _, _, err := b.Send("chat.poison", []byte("after"), testRid, testTid, "test-host", "", 0); err != nil {
		t.Fatal(err)
	}
	msgs, newCursor := b.Inbox(conn, cursor)
	if len(msgs) != 1 || string(msgs[0].Payload) != "after" {
		t.Fatalf("post-purge inbox(since=cursor) = %+v, want one message 'after'", msgs)
	}
	if newCursor <= cursor {
		t.Fatalf("post-purge seq = %d, want > old cursor %d", newCursor, cursor)
	}
}

func TestBoard_PurgeSeqAndListRetained(t *testing.T) {
	b := newOpenBoard(Config{RingN: 64, TopicTTL: time.Hour, MaxTopics: 16, MaxPayload: 1024})
	defer b.Close()
	conn := b.Attach(protocol.RunnerID{}, protocol.TaskID{}, "test-host", "")
	defer b.Detach(conn)
	if err := b.Subscribe(conn, "chat.mix"); err != nil {
		t.Fatal(err)
	}

	var seqs []uint64
	for _, p := range []string{"a", "b", "c"} {
		s, _, err := b.Send("chat.mix", []byte(p), testRid, testTid, "test-host", "", 0)
		if err != nil {
			t.Fatal(err)
		}
		seqs = append(seqs, s)
	}

	// ListRetained exposes metadata for all three (incl. a populated ReceivedAt).
	msgs, found := b.ListRetained("chat.mix")
	if !found || len(msgs) != 3 {
		t.Fatalf("ListRetained = (%d msgs, found=%v), want (3, true)", len(msgs), found)
	}
	if msgs[0].ReceivedAt.IsZero() {
		t.Fatalf("ReceivedAt not populated on retained message")
	}

	// Drop only the middle seq; the other two and the topic itself survive.
	removed, found := b.PurgeSeq("chat.mix", seqs[1])
	if !found || !removed {
		t.Fatalf("PurgeSeq middle = (removed=%v, found=%v), want (true, true)", removed, found)
	}
	after, _ := b.ListRetained("chat.mix")
	if len(after) != 2 {
		t.Fatalf("after seq-purge ListRetained len=%d, want 2", len(after))
	}
	for _, m := range after {
		if m.Seq == seqs[1] {
			t.Fatalf("purged seq %d still present", seqs[1])
		}
	}
	in, _ := b.Inbox(conn, 0)
	if len(in) != 2 || string(in[0].Payload) != "a" || string(in[1].Payload) != "c" {
		t.Fatalf("inbox after seq-purge = %+v, want payloads [a c]", in)
	}

	// A seq not in the ring: topic found, nothing removed.
	if removed, found := b.PurgeSeq("chat.mix", 999999); !found || removed {
		t.Fatalf("PurgeSeq absent = (removed=%v, found=%v), want (false, true)", removed, found)
	}
	// Unknown topic: not found for both list and seq-purge.
	if _, found := b.ListRetained("nope"); found {
		t.Fatalf("ListRetained unknown topic returned found=true")
	}
	if _, found := b.PurgeSeq("nope", 1); found {
		t.Fatalf("PurgeSeq unknown topic returned found=true")
	}
}

// protoRunnerIDFromBoard / protoTaskIDFromBoard are test-only helpers to
// bridge the protocol.RunnerID/protocol.TaskID (Hello-side) and protocol.RunnerID/
// protocol.TaskID (server-dispatch side). The two have the same field shape; both
// stringify identically via the runnerIDString*/hexTaskID* helpers.
func protoRunnerIDFromBoard(r protocol.RunnerID) protocol.RunnerID {
	return protocol.RunnerID{Id: r.Id}
}

func protoTaskIDFromBoard(t protocol.TaskID) protocol.TaskID {
	var p protocol.TaskID
	copy(p.Id[:], t.Id[:])
	return p
}

// TestBoard_SeqSeedDefaultsToLegacy pins the backward-compatible default:
// with no SeqSeed (the value tests and pre-fix callers pass), the first
// published message still gets seq 1.
func TestBoard_SeqSeedDefaultsToLegacy(t *testing.T) {
	b := newOpenBoard(Config{RingN: 64, TopicTTL: time.Hour, MaxTopics: 16, MaxPayload: 1024})
	defer b.Close()
	seq, _, err := b.Send("topic/first", []byte("x"), testRid, testTid, "test-host", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if seq != 1 {
		t.Fatalf("first seq = %d, want 1 (legacy default when SeqSeed=0)", seq)
	}
}

// TestBoard_SeqSeedKeepsCursorValidAcrossRestart reproduces the auto-inbox
// wedge: the board-global seq lives only in memory, so a bare restart resets
// it to 0 and re-issues low seqs, but a consumer's persisted --since-last
// cursor survives the restart. If the post-restart seq lands at or below that
// cursor, Inbox(conn, cursor) filters out every new message and the hook goes
// silent. Seeding the new board with a strictly-higher boot epoch keeps the
// stale cursor valid.
func TestBoard_SeqSeedKeepsCursorValidAcrossRestart(t *testing.T) {
	// Boot 1: publish enough to advance a consumer cursor to a high value.
	b1 := newOpenBoard(Config{RingN: 64, TopicTTL: time.Hour, MaxTopics: 16, MaxPayload: 1024})
	c1 := b1.Attach(protocol.RunnerID{}, protocol.TaskID{}, "test-host", "")
	_ = b1.Subscribe(c1, "chat.task")
	var cursor uint64
	for i := 0; i < 56; i++ {
		if _, _, err := b1.Send("chat.task", []byte("old"), testRid, testTid, "test-host", "", 0); err != nil {
			t.Fatal(err)
		}
	}
	_, cursor = b1.Inbox(c1, 0) // cursor now == 56 (max seq seen)
	b1.Close()
	if cursor == 0 {
		t.Fatalf("precondition: cursor should have advanced, got %d", cursor)
	}

	// Boot 2 (simulated restart) with a strictly-higher boot epoch seed.
	// Without the seed this new board would restart at seq 0 and the message
	// below would get seq 1 <= cursor, so Inbox(c2, cursor) would return it
	// as empty — the bug.
	b2 := newOpenBoard(Config{RingN: 64, TopicTTL: time.Hour, MaxTopics: 16, MaxPayload: 1024, SeqSeed: cursor + 1000})
	defer b2.Close()
	c2 := b2.Attach(protocol.RunnerID{}, protocol.TaskID{}, "test-host", "")
	_ = b2.Subscribe(c2, "chat.task")
	newSeq, _, err := b2.Send("chat.task", []byte("new"), testRid, testTid, "test-host", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if newSeq <= cursor {
		t.Fatalf("post-restart seq %d must exceed stale cursor %d", newSeq, cursor)
	}
	msgs, _ := b2.Inbox(c2, cursor) // the hook's `--since-last` read
	if len(msgs) != 1 || string(msgs[0].Payload) != "new" {
		t.Fatalf("since-last inbox = %+v, want the post-restart 'new' message (stale cursor %d)", msgs, cursor)
	}
}

// TestBoard_RetainedProfileFrozenAcrossReattach is the regression the
// FromAgentProfile field exists for. `session new --resume <task-id>` reuses a
// task id — and so its chat.<short-id> topic — while TaskStore.Resume
// overwrites the task's agent profile. The topic ring outlives the publishing
// taskState, so a message published under the old profile must keep reporting
// the old profile after the same (rid, tid) re-attaches under a new one.
func TestBoard_RetainedProfileFrozenAcrossReattach(t *testing.T) {
	b := newOpenBoard(Config{RingN: 64, TopicTTL: time.Hour, MaxTopics: 16, MaxPayload: 1024})
	defer b.Close()

	first := b.Attach(protocol.RunnerID{}, protocol.TaskID{}, "test-host", "codex")
	if err := b.Subscribe(first, "topic/resumed"); err != nil {
		t.Fatal(err)
	}
	rid, tid, host, profile := first.Identity()
	if profile != "codex" {
		t.Fatalf("Identity() profile = %q, want %q", profile, "codex")
	}
	if _, _, err := b.Send("topic/resumed", []byte("from codex"), rid, tid, host, profile, 0); err != nil {
		t.Fatal(err)
	}
	b.Detach(first)

	// Same (rid, tid) returns under a different profile, as --resume does.
	// Detach preserves the taskState, so this re-attach overwrites identity
	// in place — precisely the case a read-time lookup would get wrong.
	second := b.Attach(protocol.RunnerID{}, protocol.TaskID{}, "test-host", "claude")
	defer b.Detach(second)
	rid, tid, host, profile = second.Identity()
	if profile != "claude" {
		t.Fatalf("Identity() after re-attach = %q, want %q", profile, "claude")
	}
	if _, _, err := b.Send("topic/resumed", []byte("from claude"), rid, tid, host, profile, 0); err != nil {
		t.Fatal(err)
	}

	msgs, found := b.ListRetained("topic/resumed")
	if !found || len(msgs) != 2 {
		t.Fatalf("ListRetained = %d msgs (found=%v), want 2", len(msgs), found)
	}
	if msgs[0].FromAgentProfile != "codex" {
		t.Errorf("retained[0].FromAgentProfile = %q, want %q (frozen at publish)", msgs[0].FromAgentProfile, "codex")
	}
	if msgs[1].FromAgentProfile != "claude" {
		t.Errorf("retained[1].FromAgentProfile = %q, want %q", msgs[1].FromAgentProfile, "claude")
	}
}

func TestBoard_Send_RetainsInReplyTo(t *testing.T) {
	b := newOpenBoard(Config{RingN: 8, TopicTTL: time.Hour, MaxTopics: 8, MaxPayload: 1024})
	defer b.Close()
	var rid protocol.RunnerID
	rid.Id = [16]byte{1}
	var tid protocol.TaskID
	tid.Id[0] = 1

	parent, _, err := b.Send("t", []byte("q"), rid, tid, "h", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.Send("t", []byte("a"), rid, tid, "h", "", parent); err != nil {
		t.Fatal(err)
	}
	msgs, found := b.ListRetained("t")
	if !found || len(msgs) != 2 {
		t.Fatalf("ListRetained = %v %d, want true 2", found, len(msgs))
	}
	if msgs[1].InReplyTo != parent {
		t.Errorf("InReplyTo = %d, want %d", msgs[1].InReplyTo, parent)
	}
}

func TestBoard_LookupSeq_AcrossTopics(t *testing.T) {
	b := newOpenBoard(Config{RingN: 8, TopicTTL: time.Hour, MaxTopics: 8, MaxPayload: 1024})
	defer b.Close()
	var rid protocol.RunnerID
	rid.Id = [16]byte{1}
	var tid protocol.TaskID
	tid.Id[0] = 7

	if _, _, err := b.Send("a", []byte("1"), rid, tid, "h", "", 0); err != nil {
		t.Fatal(err)
	}
	seqB, _, err := b.Send("b", []byte("2"), rid, tid, "h", "", 0)
	if err != nil {
		t.Fatal(err)
	}

	topic, gotTid, ok := b.LookupSeq(seqB)
	if !ok {
		t.Fatal("LookupSeq ok = false, want true")
	}
	if topic != "b" {
		t.Errorf("topic = %q, want %q", topic, "b")
	}
	if gotTid.Id != tid.Id {
		t.Errorf("task = %x, want %x", gotTid.Id, tid.Id)
	}
}

func TestBoard_LookupSeq_Unknown(t *testing.T) {
	b := newOpenBoard(Config{RingN: 8, TopicTTL: time.Hour, MaxTopics: 8, MaxPayload: 1024})
	defer b.Close()
	if _, _, ok := b.LookupSeq(0); ok {
		t.Error("LookupSeq(0) ok = true, want false")
	}
	if _, _, ok := b.LookupSeq(999999); ok {
		t.Error("LookupSeq(999999) ok = true, want false")
	}
}

func TestBoard_LookupSeq_GoneAfterEviction(t *testing.T) {
	// RingN 2: the third send pushes the first out of the ring.
	b := newOpenBoard(Config{RingN: 2, TopicTTL: time.Hour, MaxTopics: 8, MaxPayload: 1024})
	defer b.Close()
	var rid protocol.RunnerID
	rid.Id = [16]byte{1}
	var tid protocol.TaskID
	tid.Id[0] = 7

	first, _, err := b.Send("a", []byte("1"), rid, tid, "h", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, _, err := b.Send("a", []byte("x"), rid, tid, "h", "", 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, ok := b.LookupSeq(first); ok {
		t.Error("ring-evicted seq still resolves")
	}
}

func TestBoard_LookupSeq_GoneAfterPurge(t *testing.T) {
	b := newOpenBoard(Config{RingN: 8, TopicTTL: time.Hour, MaxTopics: 8, MaxPayload: 1024})
	defer b.Close()
	var rid protocol.RunnerID
	rid.Id = [16]byte{1}
	var tid protocol.TaskID
	tid.Id[0] = 7

	seq, _, err := b.Send("a", []byte("1"), rid, tid, "h", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if removed, found := b.PurgeSeq("a", seq); !removed || !found {
		t.Fatalf("PurgeSeq = %v %v, want true true", removed, found)
	}
	if _, _, ok := b.LookupSeq(seq); ok {
		t.Error("purged seq still resolves")
	}

	seq2, _, err := b.Send("a", []byte("2"), rid, tid, "h", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if purged, found := b.PurgeTopic("a"); !found || purged != 1 {
		t.Fatalf("PurgeTopic = %d %v, want 1 true", purged, found)
	}
	if _, _, ok := b.LookupSeq(seq2); ok {
		t.Error("seq in a purged topic still resolves")
	}
}
