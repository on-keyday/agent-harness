package connauth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// An answer lost on the way (seen live 2026-12-18: a server reply dropped by
// the client's endpoint on a runner-proxied connection) left the handshake
// waiting for ever, because the connection itself stayed alive on pings. The
// wait is bounded, and the error names why.
func TestHandshakeWithNoAnswerEndsWithItsCause(t *testing.T) {
	old := handshakeReplyTimeout
	handshakeReplyTimeout = 50 * time.Millisecond
	t.Cleanup(func() { handshakeReplyTimeout = old })

	ctx, cancel := HandshakeContext(context.Background(), make(chan struct{}))
	defer cancel()
	start := time.Now()
	err := SendMergedHandshake(ctx, func([]byte) error { return nil }, nil, []byte("transcript"),
		protocol.ClientSurface_Cli, nil, make(chan PskAuthReply))
	if !errors.Is(err, ErrHandshakeNoAnswer) {
		t.Fatalf("err = %v, want ErrHandshakeNoAnswer", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
	var rej *PskRejectedError
	if errors.As(err, &rej) {
		t.Fatal("a lost answer must not read as a rejection (that is fatal to the reconnect loop)")
	}
}

// The connection ending still ends the wait at once, as before, and is not
// reported as a missing answer.
func TestHandshakeContextEndsWithTheConnection(t *testing.T) {
	done := make(chan struct{})
	ctx, cancel := HandshakeContext(context.Background(), done)
	defer cancel()
	close(done)
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the connection ended and the handshake context did not")
	}
	if errors.Is(context.Cause(ctx), ErrHandshakeNoAnswer) {
		t.Fatal("a closed connection reported as a missing answer")
	}
}

// The bound is long enough for a slow path: a relayed dial over a lossy link
// answers in seconds, not tens of them.
func TestHandshakeReplyTimeoutIsNotShort(t *testing.T) {
	if handshakeReplyTimeout < 30*time.Second {
		t.Fatalf("handshakeReplyTimeout = %v", handshakeReplyTimeout)
	}
}
