package connauth

import (
	"context"
	"crypto/ed25519"
	"fmt"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

func operatorRequest(surface protocol.ClientSurface) protocol.PskAuthRequest {
	req := protocol.PskAuthRequest{Role: protocol.AuthRole_Operator}
	req.SetOperatorAuth(protocol.OperatorAuth{Surface: surface})
	return req
}

// SendMergedHandshake proves who this process is with a binder: the operator
// with psk (binder_len 0 when psk is empty), or the in-task agent with its
// ticket (authRequest). surface is the program that is connecting; it is sent
// as it is and proves nothing. It sends [0x45]+PskAuthRequest via sendFn, then
// blocks until a PskAuthResponse arrives on respCh or ctx is cancelled.
//
// Error mapping:
//   - PskAuthStatus_BadPsk      → error (wrong PSK)
//   - PskAuthStatus_BadTicket   → error (invalid agent ticket)
//   - PskAuthStatus_NoIdentity  → RETRYABLE error: we always send an identity, so
//     this means the server could not DECODE it — in practice a wire/schema skew
//     (server older than us). Resolves when the server is upgraded; must not
//     be fatal (see PskRejectedError.Retryable).
//   - signature missing/wrong with serverKey set → *ServerAuthError (retryable)
//   - undecodable response → retryable error ("server response did not decode")
func SendMergedHandshake(ctx context.Context, sendFn func([]byte) error, psk, transcript []byte, surface protocol.ClientSurface, serverKey ed25519.PublicKey, respCh <-chan PskAuthReply) error {
	req, key := authRequest(surface, psk)
	if len(key) > 0 {
		// Over this connection's transcript, so nothing a peer could replay on
		// another connection is sent.
		binder, err := ComputePSKBinder(key, transcript)
		if err != nil {
			return fmt.Errorf("psk: binder: %w", err)
		}
		if !req.SetBinder(binder) {
			return fmt.Errorf("psk: SetBinder failed (len=%d)", len(binder))
		}
	}
	return exchangeAuth(ctx, sendFn, &req, transcript, serverKey, respCh)
}

// exchangeAuth sends req and waits for the server's answer to it.
func exchangeAuth(ctx context.Context, sendFn func([]byte) error, req *protocol.PskAuthRequest, transcript []byte, serverKey ed25519.PublicKey, respCh <-chan PskAuthReply) error {
	data, err := req.Append([]byte{byte(appwire.AppKind_PskAuth)})
	if err != nil {
		return fmt.Errorf("psk: encode: %w", err)
	}
	if err := sendFn(data); err != nil {
		return fmt.Errorf("psk: send: %w", err)
	}
	select {
	case reply := <-respCh:
		// Signature first, then status (CheckPskAuthReply): a forged
		// rejection must not turn a retry into a fatal one.
		return CheckPskAuthReply(reply, serverKey, transcript)
	case <-ctx.Done():
		// Transport drop / cancellation mid-handshake — RETRYABLE (e.g. a server
		// restart interrupting the in-flight handshake). NOT a PskRejectedError,
		// so callers must treat it as a normal disconnect and reconnect. The
		// cause says which: no answer in time (HandshakeContext) or a drop.
		return context.Cause(ctx)
	}
}
