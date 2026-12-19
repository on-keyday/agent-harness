package cli

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A connection that ends must fail every call still waiting on it. Before,
// a waiting call's only exits were its answer and its context, and most CLI
// paths pass context.Background(): `session await-idle` across a server
// restart printed nothing, forever.
func TestConnectionLossFailsEveryWaiter(t *testing.T) {
	c := &Client{pending: map[uint32]chan taskControlResult{}}
	a := make(chan taskControlResult, 1)
	b := make(chan taskControlResult, 1)
	c.pending[3], c.pending[4] = a, b

	c.connectionLost(ErrConnectionLost)

	for name, ch := range map[string]chan taskControlResult{"a": a, "b": b} {
		select {
		case r := <-ch:
			if !errors.Is(r.err, ErrConnectionLost) {
				t.Errorf("waiter %s got err=%v resp=%v, want ErrConnectionLost", name, r.err, r.resp)
			}
		default:
			t.Errorf("waiter %s got nothing: it would hang", name)
		}
	}
	if len(c.pending) != 0 {
		t.Errorf("%d pending entries left", len(c.pending))
	}
	// An answer for one of them arriving late finds no entry: no second send
	// to a channel whose one buffered slot is already used.
	c.deliver(3, taskControlResult{resp: &protocol.TaskControlResponse{}})
}

// A call made after the connection ended is refused before anything is sent
// (this Client has no connection: reaching the send would panic) and before
// any id is reserved.
func TestCallAfterConnectionLossIsRefusedUnsent(t *testing.T) {
	c := &Client{pending: map[uint32]chan taskControlResult{}}
	c.connectionLost(ErrConnectionLost)

	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_List}}
	if _, err := c.RoundTripTaskControl(context.Background(), req); !errors.Is(err, ErrConnectionLost) {
		t.Errorf("RoundTripTaskControl: %v, want ErrConnectionLost", err)
	}
	if _, err := c.BeginTaskControl(req); !errors.Is(err, ErrConnectionLost) {
		t.Errorf("BeginTaskControl: %v, want ErrConnectionLost", err)
	}
	if len(c.pending) != 0 || c.nextReq != 0 {
		t.Errorf("a refused call left pending=%d nextReq=%d", len(c.pending), c.nextReq)
	}
}

// A reply-sink watcher went with the connection, so the await verbs say to arm
// it again. A notify or board watcher may still be armed on a server that
// stayed up, so they say to look first rather than risk a second one.
func TestAwaitConnectionLostNamesWhatHappenedToTheWatcher(t *testing.T) {
	reply := AwaitConnectionLost(ErrConnectionLost, protocol.AwaitSink_Reply, "x ls").Error()
	if !strings.Contains(reply, "arm it again") {
		t.Errorf("reply sink: %q does not say to arm again", reply)
	}
	for _, sink := range []protocol.AwaitSink{protocol.AwaitSink_Notify, protocol.AwaitSink_Board} {
		msg := AwaitConnectionLost(ErrConnectionLost, sink, "x ls").Error()
		if strings.Contains(msg, "arm it again once") || !strings.Contains(msg, "`x ls`") {
			t.Errorf("%v sink: %q should point at `x ls`, not tell the caller to re-arm", sink, msg)
		}
	}
	other := errors.New("boom")
	if got := AwaitConnectionLost(other, protocol.AwaitSink_Reply, "x ls"); got != other {
		t.Errorf("another error was rewritten: %v", got)
	}
}
