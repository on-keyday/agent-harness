package server

import (
	"crypto/ed25519"
	"crypto/subtle"
	"encoding/hex"
	"log/slog"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// pskDispatchIdentity records identity from the embedded hello in an accepted
// PskAuthRequest without sending a redundant wire response.
//
// Client role: calls d.RecordClientIdentity directly (no TaskControlResponse —
// the gate's PskAuthResponse{ok} is the sole client handshake ack). If
// RecordClientIdentity is not wired (nil), falls back to re-dispatch via the
// TaskControl wire path (old behaviour; still correct for tests that do not wire
// the field, though it emits an extra TaskControlResponse which legacy clients tolerate).
//
// Credential role: records the credential task as the connection's principal
// (d.RecordCredentialIdentity), bound to credKey — the public key the gate
// verified the signature against (pskGate.CredentialKey). The request carries
// only the task id, so the key comes from the gate, not from req. There is no
// hello to re-dispatch, and no fallback: with nothing wired to record the
// identity the connection would stay authenticated as nothing — it would hold
// nothing, but it is not who the peer proved to be — so it is closed instead.
// credKey is
// ignored for the other roles.
//
// Runner role: re-dispatches via [0x43]+RunnerMessage{Hello} unchanged. The
// runner NEEDS the RunnerHelloResponse (it carries YourRunnerId consumed at
// runner/connect.go:340) so this path must NOT be suppressed.
//
// Wire encoding used for the runner path:
//
//	runner_hello → [0x43] + RunnerMessage{Kind:Hello, hello}
func pskDispatchIdentity(d *Dispatcher, conn ConnHandle, req *protocol.PskAuthRequest, credKey [32]byte) bool {
	switch req.Role {
	case protocol.AuthRole_Client:
		hello := req.ClientHello()
		if hello == nil {
			return false
		}
		if d.RecordClientIdentity != nil {
			return d.RecordClientIdentity(conn.ConnectionID(), conn, hello) == protocol.ClientHelloStatus_Ok
		}
		tcReq := protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_ClientHello}}
		tcReq.SetClientHello(*hello)
		data, err := tcReq.Append([]byte{byte(appwire.AppKind_TaskControl)})
		if err != nil {
			slog.Error("pskDispatchIdentity: encode TaskControlRequest failed", "err", err)
			return false
		}
		d.Dispatch(conn, data)
		return true

	case protocol.AuthRole_Runner:
		a := req.RunnerAuth()
		if a == nil {
			return false
		}
		rmsg := protocol.RunnerMessage{Kind: protocol.RunnerMessageType_Hello}
		rmsg.SetHello(a.Hello)
		data, err := rmsg.Append([]byte{byte(appwire.AppKind_RunnerControl)})
		if err != nil {
			slog.Error("pskDispatchIdentity: encode RunnerMessage failed", "err", err)
			return false
		}
		d.Dispatch(conn, data)
		return true

	case protocol.AuthRole_Credential:
		a := req.CredentialAuth()
		if a == nil || d.RecordCredentialIdentity == nil {
			return false
		}
		return d.RecordCredentialIdentity(conn.ConnectionID(), conn, a.TaskId, credKey) == protocol.ClientHelloStatus_Ok
	}
	return false
}

// pskGate enforces the merged authentication + identity handshake on each
// connection. The first message must be [0x45]+PskAuthRequest (brgen-encoded),
// and what it must prove depends on the role and kind:
//   - an operator kind (cli/tui/webui): a binder keyed by the operator PSK
//     (nothing when none is configured: --dangerously-permit-no-operator-psk);
//   - role=client, kind=agent: a binder keyed by the task's ticket (TicketFor);
//   - role=runner: an Ed25519 signature by an enrolled key (RunnerAuth);
//   - role=credential: an Ed25519 signature by the key stored on a live
//     credential task (CredentialAuth, credential-tasks D4).
//
// The two roles every binary spoke before runner enrollment (AuthRole 0 and 1)
// are gone: a request carrying one decodes to no arm and is refused
// no_identity, which a runner retries.
//
// An identity is required in every case.
//
// authed starts false until Check succeeds, and goes back to false for good
// when the accepted request's identity cannot be recorded (RefuseIdentity).
type pskGate struct {
	authed bool
	// identityRefused is set by RefuseIdentity: the handshake was accepted
	// but its identity was not recorded, so the connection is being closed
	// and nothing more it sent may be processed.
	identityRefused bool
	// rejected is the status of the last refusal sent, for a dial record to
	// report as its last error (spec 2026-11-04 §1.2 step 2).
	rejected    protocol.PskAuthStatus
	hasRejected bool
	// role is fixed by the accepted handshake, never by later messages.
	role protocol.AuthRole
	// runnerKey is the enrolled key a role=runner connection signed with;
	// nil for every other connection.
	runnerKey ed25519.PublicKey
	// credentialKey is the stored public key a role=credential connection's
	// signature verified against; zero for every other connection. The
	// connection's authority is bound to it (RecordCredentialIdentity), so a
	// re-key ends it even before the connection is closed.
	credentialKey [32]byte
	// runnerKeys is the set of keys allowed to register under role=runner.
	runnerKeys *RunnerKeyStore
	// cid names the connection in the gate's own log lines.
	cid string
	// operatorPSK is the secret operator-surface connections (kind=cli/tui/
	// webui, i.e. anything but agent) must prove via the binder. It is NEVER
	// injected into agent task environments, so an in-task agent cannot forge
	// an operator binder and thus cannot claim operator authority by sending
	// an operator kind. Empty only under --dangerously-permit-no-operator-psk.
	operatorPSK []byte
	// serverKey signs every PskAuthResponse so a client holding the public
	// half can tell this server from an impostor. server.New guarantees one.
	serverKey ed25519.PrivateKey
	// TicketFor is the ticket a role=client agent's binder must be keyed by.
	// nil (test wiring without a Board) refuses every role=client agent.
	TicketFor func(rid protocol.RunnerID, tid protocol.TaskID) ([16]byte, bool)
	// CredentialFor is a credential task's stored public key and what it is
	// good for at now (TaskStore.CredentialLive). nil refuses every
	// role=credential request.
	CredentialFor func(tid protocol.TaskID, now time.Time) ([32]byte, CredentialState, bool)
}

func newPSKGate() *pskGate {
	// authed is always false initially: every connection must complete the
	// identity handshake before any other message is processed.
	return &pskGate{}
}

func (g *pskGate) Authed() bool { return g.authed }

// RefuseIdentity takes back an accepted handshake whose identity could not be
// recorded (pskDispatchIdentity answered false: an agent's ticket revoked
// between Check and the record, a credential ended or re-keyed in that window,
// a hello the recorder refuses). Closing the connection is not enough on its
// own: messages the peer pipelined behind its PskAuthRequest may already be
// queued, and the receive loop can still hand them over after the close. With
// the gate still authed they would pass AllowsMessage and be dispatched on a
// connection with no identity recorded, which is not who the peer proved to
// be. After this, Check drops everything and AllowsMessage refuses it.
func (g *pskGate) RefuseIdentity() {
	g.authed = false
	g.identityRefused = true
}

// Role is the authenticated role: AuthRole_Client, AuthRole_Runner or
// AuthRole_Credential. Meaningful only once Authed.
func (g *pskGate) Role() protocol.AuthRole { return g.role }

// agentBinderOK checks a role=client agent's binder against the ticket the
// board holds for its (runner, task).
func (g *pskGate) agentBinderOK(hello *protocol.ClientHello, binder, transcript []byte) bool {
	info := hello.AgentInfo()
	if info == nil || g.TicketFor == nil {
		return false
	}
	ticket, ok := g.TicketFor(info.RunnerId, info.TaskId)
	if !ok {
		return false
	}
	want, err := connauth.ComputePSKBinder(ticket[:], transcript)
	return err == nil && subtle.ConstantTimeCompare(binder, want) == 1
}

func (g *pskGate) keyEnrolled(key ed25519.PublicKey) bool {
	if g.runnerKeys == nil {
		return false
	}
	_, ok := g.runnerKeys.Lookup(key)
	return ok
}

// RunnerKey is the enrolled key a role=runner connection proved; nil otherwise.
func (g *pskGate) RunnerKey() ed25519.PublicKey { return g.runnerKey }

// CredentialKey is the credential key a role=credential connection proved;
// zero otherwise.
func (g *pskGate) CredentialKey() [32]byte { return g.credentialKey }

// Rejected reports the status of the refusal this gate sent, if any.
func (g *pskGate) Rejected() (protocol.PskAuthStatus, bool) { return g.rejected, g.hasRejected }

// AllowsMessage binds application traffic to the role authenticated by Check.
// Every role may speak pubsub (authorizeJoin refuses every JOIN a runner
// makes) and answer telemetry, but
// only clients and credentials issue task control and only runners report
// task state. A credential speaks task control as a client with a principal
// does: what it may do is its task's caps and scope, checked per request.
// Hello messages belong exclusively to the initial handshake: accepting
// another one would let a peer replace its authenticated identity on the same
// connection.
func (g *pskGate) AllowsMessage(data []byte) bool {
	if !g.authed || len(data) == 0 {
		return false
	}
	switch appwire.AppKind(data[0]) {
	case appwire.AppKind_Pubsub, appwire.AppKind_Telemetry:
		return g.role == protocol.AuthRole_Client || g.role == protocol.AuthRole_Runner ||
			g.role == protocol.AuthRole_Credential
	case appwire.AppKind_TaskControl:
		// TaskControlRequest starts with a one-byte TaskControlKind.
		return (g.role == protocol.AuthRole_Client || g.role == protocol.AuthRole_Credential) && len(data) > 1 &&
			protocol.TaskControlKind(data[1]) != protocol.TaskControlKind_ClientHello
	case appwire.AppKind_RunnerControl:
		// RunnerMessage starts with a one-byte RunnerMessageType.
		return g.role == protocol.AuthRole_Runner && len(data) > 1 &&
			protocol.RunnerMessageType(data[1]) != protocol.RunnerMessageType_Hello
	default:
		return false
	}
}

// binderKey selects the secret a binder must prove: the operator PSK, for
// operator-surface clients (kind cli/tui/webui). Nothing else proves a shared
// secret: an agent's binder is keyed by its ticket (agentBinderOK) and a
// runner signs (RunnerAuth). nil = no binder to check; with no operator PSK
// configured (--dangerously-permit-no-operator-psk) operator surfaces prove
// nothing.
func (g *pskGate) binderKey(req *protocol.PskAuthRequest) []byte {
	if req.Role == protocol.AuthRole_Client {
		if h := req.ClientHello(); h != nil && h.Kind != protocol.ClientKind_Agent {
			return g.operatorPSK
		}
	}
	return nil
}

// respond encodes and sends [AppKind_PskAuth] + PskAuthResponse{status, sig}.
// Rejections are signed too: an unsigned bad_psk is exactly what an impostor
// would send to stop a runner for good.
func (g *pskGate) respond(sendFn func([]byte), transcript []byte, status protocol.PskAuthStatus) {
	if status != protocol.PskAuthStatus_Ok {
		g.rejected, g.hasRejected = status, true
	}
	resp := protocol.PskAuthResponse{Status: status}
	if g.serverKey != nil {
		resp.SetServerSig(connauth.SignServerAuth(g.serverKey, transcript, status))
	}
	out, err := resp.Append([]byte{byte(appwire.AppKind_PskAuth)})
	if err != nil {
		slog.Error("pskGate: failed to encode PskAuthResponse", "err", err)
		return
	}
	sendFn(out)
}

// Check examines one incoming message against the PSK + identity gate.
// sendFn writes response bytes back to the connection.
// Returns:
//
//	isPSKMsg  — true when the message carried the PskAuth kind byte (0x45)
//	shouldClose — true when the connection must be closed
//	accepted — non-nil *PskAuthRequest when auth succeeded; caller must
//	            dispatch the embedded hello to record identity.
//
// Processing order (load-bearing per spec):
//  1. Decode PskAuthRequest
//  2. Binder verification (before any identity action); for kind=agent this
//     is the ticket check, for role=runner the signature and enrollment (2b),
//     for role=credential the signature and the credential's state (2c)
//  3. Identity required (fail-closed)
//  4. Accept: mark authed, reply ok, return decoded request for caller dispatch
//
// transcript is this connection's objproto handshake transcript
// (Connection.GetTranscript()). ComputePSKBinder inputs are UNCHANGED.
func (g *pskGate) Check(
	data, transcript []byte,
	sendFn func([]byte),
) (isPSKMsg bool, shouldClose bool, accepted *protocol.PskAuthRequest) {
	if g.authed {
		// Gate already open; pass through silently.
		return false, false, nil
	}
	if g.identityRefused {
		// The connection is already being closed (RefuseIdentity); a queued
		// message is dropped, and a second PskAuthRequest is not a second try.
		return false, false, nil
	}
	if len(data) == 0 {
		return false, true, nil
	}
	kind := appwire.AppKind(data[0])
	if kind != appwire.AppKind_PskAuth {
		// Non-PSK message before auth — fail-closed.
		return false, true, nil
	}

	// Step 1: Decode PskAuthRequest from data[1:].
	// Decode is parse-only; safe before binder verification (spec: "decode is
	// parse-only and the brgen decoder is robust to malformed input").
	var req protocol.PskAuthRequest
	if err := req.DecodeExact(data[1:]); err != nil {
		slog.Warn("pskGate: failed to decode PskAuthRequest", "err", err)
		g.respond(sendFn, transcript, protocol.PskAuthStatus_NoIdentity)
		return true, true, nil
	}

	// Step 2: Binder verification (before any identity action). binderKey
	// names the secret an operator kind proves (the operator PSK, which no
	// agent holds); nil means there is no binder to check, and the identity
	// handshake still runs.
	// role=client, kind=agent: the binder is keyed by the task's ticket, so
	// proving it IS the ticket check. A wrong or missing ticket is bad_ticket.
	if hello := req.ClientHello(); req.Role == protocol.AuthRole_Client && hello != nil && hello.Kind == protocol.ClientKind_Agent {
		if !g.agentBinderOK(hello, req.Binder, transcript) {
			g.respond(sendFn, transcript, protocol.PskAuthStatus_BadTicket)
			return true, true, nil
		}
	} else if key := g.binderKey(&req); len(key) > 0 {
		expected, err := connauth.ComputePSKBinder(key, transcript)
		if err != nil || subtle.ConstantTimeCompare(req.Binder, expected) != 1 {
			g.respond(sendFn, transcript, protocol.PskAuthStatus_BadPsk)
			return true, true, nil
		}
	}

	// Step 2b: an enrolled runner key (role=runner). The signature is checked
	// before the key is looked up, so the not_enrolled answer is given only to
	// a peer that holds the private half of the key it names.
	if req.Role == protocol.AuthRole_Runner {
		auth := req.RunnerAuth()
		if auth == nil {
			g.respond(sendFn, transcript, protocol.PskAuthStatus_NoIdentity)
			return true, true, nil
		}
		key := ed25519.PublicKey(auth.Key[:])
		if !connauth.VerifyRunnerAuth(key, transcript, auth.Sig[:]) {
			g.respond(sendFn, transcript, protocol.PskAuthStatus_BadPsk)
			return true, true, nil
		}
		if !g.keyEnrolled(key) {
			slog.Warn("runner key not enrolled", "key", hex.EncodeToString(key),
				"hostname", string(auth.Hello.Hostname), "cid", g.cid,
				"hint", "harness-cli runner enroll "+hex.EncodeToString(key))
			g.respond(sendFn, transcript, protocol.PskAuthStatus_NotEnrolled)
			return true, true, nil
		}
		g.runnerKey = append(ed25519.PublicKey(nil), key...)
	}

	// Step 2c: a credential task's key (role=credential, D4/D5). The stored key
	// is looked up and the signature verified BEFORE the credential's state is
	// read, so expired / revoked are told only to a peer holding the private
	// half. An unknown task, a task that is not a credential (the zero id
	// included: no task has it) and a bad signature all answer bad_ticket, so
	// the answer is no existence oracle.
	if req.Role == protocol.AuthRole_Credential {
		auth := req.CredentialAuth()
		if auth == nil {
			g.respond(sendFn, transcript, protocol.PskAuthStatus_NoIdentity)
			return true, true, nil
		}
		var pub [32]byte
		var state CredentialState
		ok := false
		if g.CredentialFor != nil && auth.TaskId.Id != ([16]byte{}) {
			pub, state, ok = g.CredentialFor(auth.TaskId, time.Now())
		}
		if !ok || !connauth.VerifyCredentialAuth(ed25519.PublicKey(pub[:]), transcript, auth.Sig[:]) {
			g.respond(sendFn, transcript, protocol.PskAuthStatus_BadTicket)
			return true, true, nil
		}
		switch state {
		case CredentialLive:
		case CredentialExpired:
			g.respond(sendFn, transcript, protocol.PskAuthStatus_Expired)
			return true, true, nil
		default:
			g.respond(sendFn, transcript, protocol.PskAuthStatus_Revoked)
			return true, true, nil
		}
		g.credentialKey = pub
	}

	// Step 3: Identity required (fail-closed).
	// At least one role+hello must be present.
	switch req.Role {
	case protocol.AuthRole_Client:
		if req.ClientHello() == nil {
			slog.Warn("pskGate: client role but ClientHello is nil (identity required)")
			g.respond(sendFn, transcript, protocol.PskAuthStatus_NoIdentity)
			return true, true, nil
		}
	case protocol.AuthRole_Runner:
		// Step 2b has refused a request with no RunnerAuth.
		rh := &req.RunnerAuth().Hello
		// A zero runner_id is an ABSENT identity, not a valid one, and it has to
		// be refused here rather than absorbed downstream. The board keys every
		// task's ticket by (runner identity, task id) and RegisterTask
		// overwrites, so two runners both claiming the zero identity would share
		// one key namespace: dispatching to the second would invalidate the
		// credential the first one's agent is already holding.
		//
		// NoIdentity is the right status because it is RETRYABLE
		// (cli/persist.go, PskRejectedError.Retryable). The runner that sends a
		// zero id is one built before the field existed, so it reconnects and
		// self-heals once the pair is consistent instead of exiting — the
		// behaviour d4f7a5a put in place after a wire skew killed twelve slots.
		if rh.RunnerId.IsZero() {
			slog.Warn("pskGate: runner hello carries a zero runner_id (identity required)",
				"hostname", string(rh.Hostname))
			g.respond(sendFn, transcript, protocol.PskAuthStatus_NoIdentity)
			return true, true, nil
		}
	case protocol.AuthRole_Credential:
		// Step 2c proved the task id: the identity is that task.
	default:
		// Unknown role — fail-closed.
		slog.Warn("pskGate: unknown role", "role", req.Role)
		g.respond(sendFn, transcript, protocol.PskAuthStatus_NoIdentity)
		return true, true, nil
	}

	// Step 4: Accept — mark authed, reply ok, return decoded request for dispatch.
	g.role = req.Role
	g.authed = true
	g.respond(sendFn, transcript, protocol.PskAuthStatus_Ok)
	return true, false, &req
}
