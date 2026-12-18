package connauth

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// handshakeReplyTimeout bounds the wait for the server's answer to a merged
// handshake (a client's or a runner's). A var only so a test can shorten it.
var handshakeReplyTimeout = 30 * time.Second

// ErrHandshakeNoAnswer is the cause a handshake ends with when the server's
// answer never arrived although the connection stayed up. Retryable like any
// transport drop: it is not a PskRejectedError.
var ErrHandshakeNoAnswer = errors.New("server handshake: no answer")

// HandshakeContext is the context a merged handshake waits under: it ends when
// the connection does (done), and after handshakeReplyTimeout with
// ErrHandshakeNoAnswer as its cause. Without the bound, an answer lost on the
// way left the wait running for ever while pings kept the connection alive
// (seen live 2026-12-18 on a runner-proxied agent dial).
func HandshakeContext(ctx context.Context, done <-chan struct{}) (context.Context, context.CancelFunc) {
	hctx, cancel := context.WithTimeoutCause(ctx, handshakeReplyTimeout,
		fmt.Errorf("%w within %v", ErrHandshakeNoAnswer, handshakeReplyTimeout))
	go func() {
		defer cancel()
		select {
		case <-done:
		case <-hctx.Done():
		}
	}()
	return hctx, cancel
}
