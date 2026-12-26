//go:build js

package connauth

import "github.com/on-keyday/agent-harness/runner/protocol"

// EffectiveCaller is the WASM variant: Credential when the page's link carries
// one (#cred=), else Operator. There is no in-task env in a browser, so never
// Agent.
//
// Declared here rather than left to the !js build so the handshake and the
// telemetry row a client reports about ITSELF go through one function on both
// builds.
func EffectiveCaller() (protocol.CallerKind, protocol.TaskID) {
	// An unusable one is not decided here: Dial reports it, before it connects
	// as anything.
	if cred, err := ActiveCredential(); err == nil && cred != nil {
		return protocol.CallerKind_Credential, cred.TaskID
	}
	return protocol.CallerKind_Operator, protocol.TaskID{}
}

// authRequest is the operator's: a page with a credential sends
// SendCredentialHandshake instead.
func authRequest(surface protocol.ClientSurface, psk []byte) (protocol.PskAuthRequest, []byte) {
	return operatorRequest(surface), psk
}
