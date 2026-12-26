//go:build !js

package connauth

import (
	"github.com/on-keyday/agent-harness/cli/cliopts"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// EffectiveCaller reports who a client dialed from THIS process acts for:
// Credential when one is loaded (--credential-file, HARNESS_CREDENTIAL_FILE,
// HARNESS_CREDENTIAL), else Agent when the in-task env (HARNESS_RUNNER_ID /
// HARNESS_TASK_ID / HARNESS_AUTH_TICKET) is fully populated, else Operator.
// The task id is returned too, zero for an operator.
//
// Exported so a surface can SAY which principal it is. Connecting as an agent
// with caps=none makes the runner list come back EMPTY, and nothing on screen
// explained that — the symptom reads as a broken pane or a lost connection.
// authRequest makes the same decision through this function, so the header
// cannot disagree with the handshake.
func EffectiveCaller() (protocol.CallerKind, protocol.TaskID) {
	// A loaded credential outranks everything else this process carries: an
	// operator PSK in the environment (an operator trying a script from their
	// own terminal) and a full in-task agent env (an agent's shell that sets
	// HARNESS_CREDENTIAL) both connect AS the credential. A credential that
	// cannot be loaded is not decided here: Dial reports it, before it
	// connects as anything.
	if cred, err := ActiveCredential(); err == nil && cred != nil {
		return protocol.CallerKind_Credential, cred.TaskID
	}
	if rid, err := cliopts.ResolveRunnerID(""); err == nil && !rid.IsZero() {
		if tid, err := cliopts.ResolveTaskID(""); err == nil {
			if _, err := cliopts.ResolveAuthTicket(); err == nil {
				return protocol.CallerKind_Agent, tid
			}
		}
	}
	return protocol.CallerKind_Operator, protocol.TaskID{}
}

// authRequest is the PskAuthRequest this process proves itself with, its binder
// not yet set, and the secret that keys the binder: the task's ticket for an
// agent (never sent), psk for the operator.
func authRequest(surface protocol.ClientSurface, psk []byte) (protocol.PskAuthRequest, []byte) {
	if kind, _ := EffectiveCaller(); kind == protocol.CallerKind_Agent {
		// Re-resolving rather than threading the values out of EffectiveCaller:
		// that function answers WHICH principal, this one needs the credential
		// itself, and an agent env that changed between the two calls would fail
		// the handshake rather than announce a half-built identity.
		rid, rerr := cliopts.ResolveRunnerID("")
		tid, terr := cliopts.ResolveTaskID("")
		ticket, kerr := cliopts.ResolveAuthTicket()
		if rerr == nil && terr == nil && kerr == nil {
			req := protocol.PskAuthRequest{Role: protocol.AuthRole_Agent}
			auth := protocol.AgentAuth{Surface: surface, Info: protocol.AgentInfo{RunnerId: rid, TaskId: tid}}
			auth.Info.SetHostname([]byte(cliopts.ResolveString("", "HARNESS_HOSTNAME")))
			req.SetAgentAuth(auth)
			return req, ticket[:]
		}
	}
	return operatorRequest(surface), psk
}
