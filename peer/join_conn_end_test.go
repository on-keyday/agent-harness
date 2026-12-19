package peer

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/pubsub"
	"github.com/on-keyday/objtrsf/objproto"
)

// sendOnlyConn accepts every send and never answers: a JOIN sent on it waits
// for a broker that is not there.
type sendOnlyConn struct{ objproto.Connection }

func (sendOnlyConn) SendMessage(b []byte) (int, objproto.PacketNumber, error) { return len(b), 0, nil }

// The connection ending while a JOIN waits for its answer ends the wait. The
// caller here passes a background ctx, as `watch` and board subscribe do;
// before, a server restart in that window parked the command forever.
func TestJoinEndsWhenTheConnectionEnds(t *testing.T) {
	c := &Conn{conn: sendOnlyConn{}, pub: pubsub.NewClient(), done: make(chan struct{})}
	got := make(chan error, 1)
	go func() {
		_, err := c.JoinAndGetStream(context.Background(), "watch", "chat.x")
		got <- err
	}()

	select {
	case err := <-got:
		t.Fatalf("the JOIN returned before the connection ended: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(c.done)

	select {
	case err := <-got:
		if !errors.Is(err, ErrConnectionEnded) {
			t.Fatalf("err = %v, want ErrConnectionEnded", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the JOIN still waited after the connection ended")
	}
}

// A ctx the caller cancels is still reported as that ctx's error, not as the
// connection ending.
func TestJoinStillEndsOnItsContext(t *testing.T) {
	c := &Conn{conn: sendOnlyConn{}, pub: pubsub.NewClient(), done: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan error, 1)
	go func() {
		_, err := c.JoinAndGetStream(ctx, "watch", "chat.x")
		got <- err
	}()
	cancel()
	select {
	case err := <-got:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the JOIN did not end on its ctx")
	}
}
