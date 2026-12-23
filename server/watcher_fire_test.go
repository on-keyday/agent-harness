package server

import (
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/agentboard"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// D20 (authz gate P4 Task 4): a notify or board watcher is checked again when
// it fires, against the requester's identity resolved then. These pin what
// must still fire (Review Focus 1-2) and P-7.

// fireFixture is a progress fixture with a board, and an actor that sees the
// target, holds notify, and has a board state.
type fireFixture struct {
	*progressFixture
	actor string
	cid   objproto.ConnectionID
	conn  *fakeConn
	topic string
	got   *[]protocol.NotifyEvent
	from  *[]string // each notification's source task
}

func newFireFixture(t *testing.T) *fireFixture {
	t.Helper()
	f := newProgressFixture(t)
	f.h.Board = newTestBoard(t)
	f.h.Board.SetReach(storeReach{f.h.Tasks})
	actor := findingTask(t, f.h, protocol.TaskID{}, authority.Grant{Caps: protocol.Capability_Notify,
		Scope: authority.Scope{IDs: []string{f.tHex}}})
	cid := bindPrincipal(t, f.h, actor)
	tid := hexToTaskID(t, actor)
	state := f.h.Board.AttachTicketless(protocol.RunnerID{}, tid)
	f.h.BoardConnState = func(c objproto.ConnectionID) *agentboard.ConnState {
		if c == cid {
			return state
		}
		return nil
	}
	got, from := &[]protocol.NotifyEvent{}, &[]string{}
	f.h.OnNotify = func(source string, ev protocol.NotifyEvent) protocol.NotifyEvent {
		*got, *from = append(*got, ev), append(*from, source)
		return ev
	}
	return &fireFixture{progressFixture: f, actor: actor, cid: cid, conn: &fakeConn{id: cid},
		topic: agentboard.SelfTopic(tid), got: got, from: from}
}

func (f *fireFixture) arm(t *testing.T, conn *fakeConn, sink protocol.AwaitSink, topic string) {
	t.Helper()
	baseline, _ := f.h.Tasks.Get(f.tHex)
	if r := awaitProgressReply(t, conn, armProgress(t, f.h, conn, f.tHex, uint64(baseline.ProgressAt), sink, topic)); r.Status != protocol.AwaitProgressStatus_Armed {
		t.Fatalf("arm %v = %+v", sink, r)
	}
}

func (f *fireFixture) boardRows(topic string) int {
	msgs, _ := f.h.Board.ListRetained(topic)
	return len(msgs)
}

// Review Focus 1: the operator's watchers pass the check at fire.
func TestWatcherFireOperatorRequesterFires(t *testing.T) {
	f := newFireFixture(t)
	op := operatorConn(f.h, "9751")
	f.arm(t, op, protocol.AwaitSink_Notify, "")
	f.arm(t, op, protocol.AwaitSink_Board, "ops")
	f.set(t, "line", false)
	if len(*f.got) != 1 || f.boardRows("ops") != 1 {
		t.Fatalf("operator watchers: %d notifications, %d board rows, want 1 and 1", len(*f.got), f.boardRows("ops"))
	}
}

// The notification of a fire is from the watched task, not from the task that
// armed the watch: notify_view's scope is asked about what the text is about.
func TestWatcherFireNotificationIsFromTheWatchedTask(t *testing.T) {
	f := newFireFixture(t)
	f.arm(t, f.conn, protocol.AwaitSink_Notify, "")
	f.set(t, "line", false)
	if len(*f.from) != 1 || (*f.from)[0] != f.tHex {
		t.Fatalf("sources = %v, want the watched task %s (armed by %s)", *f.from, f.tHex, f.actor)
	}
}

// Review Focus 2: a closed connection is not a revocation (D20).
func TestWatcherFireAfterDisconnectBothSinks(t *testing.T) {
	f := newFireFixture(t)
	f.arm(t, f.conn, protocol.AwaitSink_Notify, "")
	f.arm(t, f.conn, protocol.AwaitSink_Board, f.topic)
	f.h.ConnectionEnded(f.cid, f.h.connGenOf(f.cid))
	f.h.BoardConnState = func(objproto.ConnectionID) *agentboard.ConnState { return nil }
	time.Sleep(time.Millisecond)
	f.set(t, "after disconnect", false)
	if len(*f.got) != 1 || f.boardRows(f.topic) != 1 {
		t.Fatalf("disconnected requester: %d notifications, %d board rows, want 1 and 1", len(*f.got), f.boardRows(f.topic))
	}
}

// The two sinks are checked apart: revoking notify alone stops the notify
// sink and leaves the board sink, which needs no bit on its own chat.
func TestWatcherFireRevokingNotifyLeavesBoard(t *testing.T) {
	f := newFireFixture(t)
	f.arm(t, f.conn, protocol.AwaitSink_Notify, "")
	f.arm(t, f.conn, protocol.AwaitSink_Board, f.topic)
	f.h.Tasks.SetCaps(gate.TestPermit[gate.Regrant]("", 0), f.actor,
		GrantUpdate{Caps: true, To: authority.Grant{Caps: protocol.Capability_None}}, AuthorityWrite{})
	f.set(t, "after notify revoked", false)
	if len(*f.got) != 0 {
		t.Errorf("notify fired after the bit was revoked")
	}
	if n := f.boardRows(f.topic); n != 1 {
		t.Errorf("board sink: %d rows, want 1", n)
	}
}

// P-7: a fire for a target that no longer exists skips the visibility half
// and keeps the requester half: "task ended" still reaches a requester that
// holds notify.
func TestWatcherFirePrunedTargetStillEnds(t *testing.T) {
	f := newFireFixture(t)
	f.arm(t, f.conn, protocol.AwaitSink_Notify, "")
	f.h.Tasks.mu.Lock()
	delete(f.h.Tasks.tasks, f.tHex)
	f.h.Tasks.mu.Unlock()
	f.h.fireProgressWatchers(f.tHex, protocol.AwaitProgressStatus_TaskEnded, "", 0)
	if len(*f.got) != 1 || !strings.Contains(string((*f.got)[0].Text), "ended") {
		t.Fatalf("pruned target: notifications %+v, want one 'ended'", *f.got)
	}
}

// A credential requester whose key was replaced holds nothing at fire.
func TestWatcherFireReKeyedCredentialDoesNotFire(t *testing.T) {
	f := newFireFixture(t)
	_, pub := newCredentialKey(t)
	id, tid := issueCredential(t, f.h.Tasks, authority.Grant{Caps: protocol.Capability_Notify,
		Scope: authority.Scope{IDs: []string{f.tHex}}}, pub, time.Now().Add(time.Hour))
	cid := tcid("credential-watcher")
	f.h.recordIdentity(cid, f.h.connGenOf(cid), gate.TaskIdentity(tid, pub))
	f.arm(t, &fakeConn{id: cid}, protocol.AwaitSink_Notify, "")
	_, next := newCredentialKey(t)
	if _, err := f.h.Tasks.RekeyCredential(gate.TestPermit[gate.Rekey]("", 0), id, next, time.Now().Add(time.Hour), nil, AuthorityWrite{}); err != nil {
		t.Fatal(err)
	}
	f.set(t, "after rekey", false)
	if len(*f.got) != 0 {
		t.Fatalf("a re-keyed credential's watcher fired %d times", len(*f.got))
	}
}
