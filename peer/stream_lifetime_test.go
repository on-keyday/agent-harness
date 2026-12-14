package peer

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/trsf/wire"
)

// closingConn delivers one wire Close and then stays open: the shape of a
// server that kicks a connection (credential expiry, revoke, caps narrowed).
// Its Done never closes, as the real connection's does not until its idle GC.
type closingConn struct {
	objproto.Connection
	sent bool
}

func (c *closingConn) ReceiveMessageContext(ctx context.Context) (*objproto.Message, error) {
	if !c.sent {
		c.sent = true
		return &objproto.Message{Data: []byte{byte(wire.ApplicationPayloadKind_Close)}}, nil
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

// A peer's wire Close ends the streams' ctx even though the connection itself
// is still open. Before, the stream ctx followed only the connection's Done, so
// every stream read on a kicked connection — `exec`'s outcome, `watch`'s
// topics, a forward's control stream — stayed parked until the idle GC.
func TestWireCloseEndsTheStreams(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	streamsEnded := make(chan struct{})
	tr := &dgTransport{in: make(chan []byte), sent: make(chan []byte, 1), maxSize: 1169}
	c := &Conn{conn: &closingConn{}, trans: tr, log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		done: make(chan struct{}), dgDone: make(chan struct{}),
		streamCancel: func() { close(streamsEnded) }}
	c.Start(ctx)

	select {
	case <-c.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("the receive loop did not end on the wire Close")
	}
	select {
	case <-streamsEnded:
	case <-time.After(3 * time.Second):
		t.Fatal("the streams' ctx outlived the receive loop while the connection was still open")
	}
}
