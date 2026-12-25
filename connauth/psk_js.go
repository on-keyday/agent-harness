//go:build js

package connauth

import (
	"context"
	"crypto/ed25519"
	"fmt"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// EffectiveClientKind is the WASM variant: Credential when the page's link
// carries one (#cred=), else the kind asked for. There is no in-task env in a
// browser, so never Agent.
//
// Declared here rather than left to the !js build so buildMergedClientHello
// and the telemetry row a client reports about ITSELF go through one function
// on both builds — the header cannot disagree with the handshake, and neither
// can the row.
func EffectiveClientKind(operatorKind protocol.ClientKind) (protocol.ClientKind, protocol.TaskID) {
	// An unusable one is not decided here: Dial reports it, before it connects
	// as anything.
	if cred, err := ActiveCredential(); err == nil && cred != nil {
		return protocol.ClientKind_Credential, cred.TaskID
	}
	return operatorKind, protocol.TaskID{}
}

// buildMergedClientHello constructs the ClientHello for the WASM context.
// It is the operator's: a page with a credential sends SendCredentialHandshake
// instead, which has no hello.
func buildMergedClientHello(operatorKind protocol.ClientKind) protocol.ClientHello {
	return protocol.ClientHello{Kind: operatorKind}
}

// SendMergedHandshake is the WASM variant of the merged PSK+identity handshake.
// Builds a PskAuthRequest{binder (or empty when psk==nil), role=client,
// client_hello=<operatorKind>}, sends [0x45]+PskAuthRequest, and awaits a
// PskAuthResponse on respCh. Identical semantics to the native build.
func SendMergedHandshake(ctx context.Context, sendFn func([]byte) error, psk, transcript []byte, operatorKind protocol.ClientKind, serverKey ed25519.PublicKey, respCh <-chan PskAuthReply) error {
	req := protocol.PskAuthRequest{Role: protocol.AuthRole_Client}

	if len(psk) > 0 {
		binder, err := ComputePSKBinder(psk, transcript)
		if err != nil {
			return fmt.Errorf("psk: binder: %w", err)
		}
		if !req.SetBinder(binder) {
			return fmt.Errorf("psk: SetBinder failed (len=%d)", len(binder))
		}
	} else {
		req.SetBinder(nil) // binder_len = 0
	}

	hello := buildMergedClientHello(operatorKind)
	if !req.SetClientHello(hello) {
		return fmt.Errorf("psk: SetClientHello failed")
	}

	data, err := req.Append([]byte{byte(appwire.AppKind_PskAuth)})
	if err != nil {
		return fmt.Errorf("psk: encode: %w", err)
	}
	if err := sendFn(data); err != nil {
		return fmt.Errorf("psk: send: %w", err)
	}

	select {
	case reply := <-respCh:
		// Signature first, then status: see CheckPskAuthReply.
		return CheckPskAuthReply(reply, serverKey, transcript)
	case <-ctx.Done():
		// Transport drop / cancellation mid-handshake — RETRYABLE; the cause
		// says which (HandshakeContext).
		return context.Cause(ctx)
	}
}
