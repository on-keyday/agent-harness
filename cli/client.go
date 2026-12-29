package cli

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/cli/cliopts"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/peer"
	"github.com/on-keyday/agent-harness/pubsub"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/trsf"
)

// Client is the CLI/TUI-facing endpoint. It owns a peer.Conn (which handles
// the WS+ECDH+trsf+AutoSend/Receive/Ping plumbing and the pubsub.Client
// correlator) and adds a TaskControl request/response correlator on top:
// every RoundTripTaskControl call assigns a fresh request_id, the response
// is routed back to the waiting goroutine via the pending map, and ctx
// cancellation reclaims the slot.
type Client struct {
	conn *peer.Conn

	// lsUser narrows the `ls` forms to one owner (OnlyUser); "" shows all.
	lsUser string

	// kind is what this process ANNOUNCED itself as — the effective kind, not
	// the one the caller asked for. Kept rather than discarded after the
	// handshake because the telemetry answer reports a row about THIS
	// connection, and that row's role has to be the one the server also gives
	// it; the server's comes from the hello, so this must too.
	//
	// The distinction is load-bearing and cost a live run to find: a TUI in a
	// task env asks for Tui and announces Agent, so storing the argument made
	// it report `Tui` for a connection the server lists as `agent`.
	caller protocol.Caller

	// self is the task an Agent or Credential connection acts as, zero for
	// the operator. A capability denial names it in the caps set it suggests.
	self protocol.TaskID

	// loginKey is the public key a Credential connection proved, nil for others.
	// What it was read from may hold another by now (logout).
	loginKey ed25519.PublicKey

	// expect is the running verb's declared kinds, from the context this
	// client was dialed with (WithExpectedKinds); nil checks nothing.
	expect *expectedKinds

	mu      sync.Mutex
	nextReq uint32
	pending map[uint32]chan taskControlResult
	// lost is set, under mu, once the connection has ended (connectionLost):
	// a request registered after that is refused at once instead of waiting
	// on an answer no connection can carry.
	lost error
	// openWarnings is, under mu, what TakeOpenWarning hands out, by task id.
	openWarnings map[string]string
}

// taskControlResult is what dispatchControl delivers to a waiting
// RoundTripTaskControl: the decoded response, or the reason there will never
// be one. The err arm exists for version skew — a response this build cannot
// decode (an older server answering a newer client) must FAIL the waiting
// call, not strand it: most CLI paths wait on context.Background(), so a
// dropped response was measured as a silent hang, with the decode error only
// on a log line nobody is reading mid-hang.
type taskControlResult struct {
	resp *protocol.TaskControlResponse
	err  error
}

// ErrResponseUndecodable marks a TaskControl response the local build could
// not decode — in practice a version-skewed server (its response is missing a
// field this build reads, or carries an arm it cannot parse). Retrying on the
// same connection cannot help; the fix is upgrading/restarting the SERVER.
var ErrResponseUndecodable = errors.New("task control response undecodable (version-skewed server? restart/upgrade the server)")

// ErrConnectionLost is what a waiting task-control call returns when its
// connection ends before the answer: a server restart, a dropped link, or this
// client's own Close (or the end of the ctx it was dialed with). Whether the
// request took effect on the server is unknown, so the call is not retried
// here; what that means for a given request is its caller's to say (see
// AwaitConnectionLost).
var ErrConnectionLost = errors.New("the connection to the server ended before the answer arrived (server restart or dropped link)")

// Dial establishes the underlying peer.Conn and starts the receive loop
// with this Client's TaskControl-aware handler. The peerCID identifies
// which server peer to ECDH with (e.g. parsed from --server-cid). Pubsub-
// kind responses are handled by peer.Conn directly (it routes them to its
// pubsub.Client); TaskControl-kind responses land in c.dispatchControl below.
//
// surface is the program this is, which the handshake tells the server.
// Operator surfaces pass protocol.OperatorOn(protocol.ClientSurface_Cli) / _Tui / _Webui; who
// it acts for is not the caller's to say: a loaded credential, else the in-task
// agent env, else the operator (connauth.EffectiveCaller). Identity is
// established structurally in this first message — no separate SayHello call
// is needed or expected after Dial returns.
//
// When HARNESS_PROXY_VIA_RUNNER is set in the env, Dial routes through the
// Phase B objproto negotiated-proxy path (DialViaProxy) instead of dialing
// the server directly. HARNESS_TASK_ID is read for the proxy ceremony's
// task-binding check; if proxy_via is set but task_id is missing/invalid,
// Dial returns an error (no silent fall-back). Admin invocations from a
// laptop without HARNESS_PROXY_VIA_RUNNER keep dialing directly.
// A process that dials more than once — anything under PersistLoop — must use
// DialWith and keep ONE endpoint across reconnects. See
// peer.StartEndpointMaintenance for why that is the rule and not an
// optimisation.
func Dial(ctx context.Context, peerCID objproto.ConnectionID, surface protocol.ClientSurface) (*Client, error) {
	serverKey, err := serverPubKeyForDial()
	if err != nil {
		return nil, err
	}
	if err := credentialForDial(); err != nil {
		return nil, err
	}
	pc, err := DialPeerConn(ctx, peerCID)
	if err != nil {
		return nil, err
	}
	return dialOn(ctx, pc, surface, serverKey)
}

// DialWith is Dial on an endpoint the caller owns and keeps. Every reconnect
// opens a new Connection on that ONE endpoint, which is what an endpoint is
// for; the caller builds it once with NewProcessEndpoint.
func DialWith(ctx context.Context, ep objproto.Endpoint, peerCID objproto.ConnectionID, surface protocol.ClientSurface) (*Client, error) {
	serverKey, err := serverPubKeyForDial()
	if err != nil {
		return nil, err
	}
	if err := credentialForDial(); err != nil {
		return nil, err
	}
	pc, err := DialPeerConnWith(ctx, ep, peerCID)
	if err != nil {
		return nil, err
	}
	return dialOn(ctx, pc, surface, serverKey)
}

// serverPubKeyForDial resolves the configured server key BEFORE any network
// work. A key that is set but unusable is a configuration error no retry can
// fix, so it is a *PSKAuthError (PersistLoop's fatal marker); resolving it
// after the dial instead meant a down server hid it behind connection errors
// forever.
func serverPubKeyForDial() (ed25519.PublicKey, error) {
	key, err := GetServerPubKey()
	if err != nil {
		return nil, &connauth.PSKAuthError{Err: fmt.Errorf("%s / %s: %w", connauth.ServerPubKeyEnv, connauth.ServerPubKeyFileEnv, err)}
	}
	return key, nil
}

// credentialForDial refuses, before any network work, a credential that is
// named but unusable (a group-readable file, a malformed value): a
// configuration error no retry fixes, so it is the PersistLoop-fatal
// *PSKAuthError, exactly as serverPubKeyForDial's is.
func credentialForDial() error {
	if _, err := connauth.ActiveCredential(); err != nil {
		return &connauth.PSKAuthError{Err: err}
	}
	return nil
}

// dialOn is everything Dial does AFTER the connection exists: the merged
// PSK+identity handshake and the control-handler wiring. Both entry points
// share it, so the two cannot drift in what they authenticate.
func dialOn(ctx context.Context, pc *peer.Conn, surface protocol.ClientSurface, serverKey ed25519.PublicKey) (*Client, error) {
	// The same decision the handshake makes, through the same
	// function, for the reason its own comment gives: the header cannot
	// disagree with the handshake, and neither can this.
	//
	// A credential is loaded here, before anything is sent, so one that cannot
	// be read (a group-readable file, a malformed value) is a configuration
	// error no retry fixes — and never a connection as something else.
	cred, cerr := connauth.ActiveCredential()
	if cerr != nil {
		pc.Close()
		return nil, &connauth.PSKAuthError{Err: cerr}
	}
	kind, self := connauth.EffectiveCaller()
	c := &Client{
		conn:    pc,
		caller:  protocol.Caller{Kind: kind, Surface: surface},
		self:    self,
		expect:  expectedKindsFrom(ctx),
		pending: map[uint32]chan taskControlResult{},
	}
	if cred != nil {
		c.self, c.loginKey = cred.TaskID, cred.Key.Public().(ed25519.PublicKey)
	}

	// Operator surfaces prove the operator psk (HARNESS_OPERATOR_PSK); an
	// in-task agent proves its ticket instead. See resolveBinderPSK.
	psk := resolveBinderPSK()
	// Receives exactly one PskAuthResponse (brgen-decoded) from the server.
	pskRespCh := make(chan connauth.PskAuthReply, 1)

	// Combined handler: PskAuth response during merged handshake, TaskControl after.
	pc.SetOnControl(func(kind appwire.AppKind, payload []byte) {
		if kind == appwire.AppKind_PskAuth && len(payload) > 0 {
			select {
			case pskRespCh <- connauth.DecodePskAuthReply(payload):
			default:
			}
			return
		}
		c.dispatchControl(kind, payload)
	})
	pc.Start(ctx)

	pskCtx, pskCancel := connauth.HandshakeContext(ctx, pc.Done())
	sendFn := func(b []byte) error {
		_, _, err := pc.Connection().SendMessage(b)
		return err
	}
	var pskErr error
	if cred != nil {
		// Never the operator binder and never an agent hello: the credential
		// names the principal, and nothing else this process holds is sent.
		pskErr = credentialRefusalError(*cred, connauth.SendCredentialHandshake(pskCtx, sendFn, pc.Connection().GetTranscript(), *cred, surface, serverKey, pskRespCh))
	} else {
		pskErr = connauth.SendMergedHandshake(pskCtx, sendFn, psk, pc.Connection().GetTranscript(), surface, serverKey, pskRespCh)
	}
	pskCancel()
	if pskErr != nil {
		pc.Close()
		// Only a NON-retryable explicit rejection (wrong PSK / bad ticket) is
		// fatal. A transport drop mid-handshake, or a RETRYABLE rejection
		// (NoIdentity = the server could not decode our hello, i.e. wire skew),
		// propagates as a plain error so PersistLoop reconnects instead of
		// exiting. See PskRejectedError.Retryable.
		var rej *connauth.PskRejectedError
		if errors.As(pskErr, &rej) && !rej.Retryable() {
			return nil, &connauth.PSKAuthError{Err: pskErr}
		}
		return nil, pskErr
	}

	// Merged handshake complete — switch to the pure app handler.
	pc.SetOnControl(c.dispatchControl)
	// A waiting call's only other exits are its answer and its context, and
	// most CLI paths pass context.Background(): without this, a server restart
	// under a long poll (`session await-idle`) left the command silent forever.
	go func() {
		<-pc.Done()
		c.connectionLost(ErrConnectionLost)
	}()
	// The datagram seam needs no handshake staging the way the control one
	// does: a forward's datagrams cannot arrive before the forward is
	// registered, and registration is a control RPC over this same connection.
	pc.SetOnDatagram(c.dispatchDatagram)
	return c, nil
}

// NewProcessEndpoint builds the endpoint a long-lived client keeps for its
// whole life and starts its sweepers. Call it ONCE, outside any reconnect
// loop, and pass the result to DialWith on every attempt.
func NewProcessEndpoint(peerCID objproto.ConnectionID) (objproto.Endpoint, error) {
	ep, err := connauth.BuildClientEndpoint(peerCID)
	if err != nil {
		return nil, err
	}
	peer.StartEndpointMaintenance(ep)
	return ep, nil
}

// dispatchControl is the peer ControlHandler. We only care about TaskControl
// kind — everything else (RunnerControl is server-side only here) is dropped.
//
// A response that does not DECODE is still routed, as an error: RequestId is
// the second field, parsed before whichever arm failed, so the partially
// decoded struct almost always knows which caller is waiting. Dropping the
// response instead was measured (2026-08-21, new client × pre-kind-field
// server) as a silent hang — RoundTripTaskControl's only other exit is its
// context, and most CLI paths pass context.Background().
func (c *Client) dispatchControl(kind appwire.AppKind, payload []byte) {
	// The one kind that flows server -> client as a REQUEST. Handled before the
	// response path below, which would otherwise try to decode it as one.
	if kind == appwire.AppKind_Telemetry {
		c.answerTelemetry(payload)
		return
	}
	if kind != appwire.AppKind_TaskControl {
		return
	}
	resp := &protocol.TaskControlResponse{}
	if _, derr := resp.Decode(payload); derr != nil {
		slog.Error("cli.Client: decode TaskControlResponse", "err", derr)
		// Route the failure only when RequestId (kind u8 + request_id u32 =
		// the first 5 bytes) was actually parsed. On a shorter payload the
		// zero-valued field would name request 0 — a real id (nextReq starts
		// at 0), so delivering would fail an unrelated caller.
		if len(payload) >= 5 {
			c.deliver(resp.RequestId, taskControlResult{err: fmt.Errorf("%w: %w", ErrResponseUndecodable, derr)})
		}
		return
	}
	c.deliver(resp.RequestId, taskControlResult{resp: resp})
}

// deliver hands a result to the caller waiting on requestID, if any.
func (c *Client) deliver(requestID uint32, r taskControlResult) {
	c.mu.Lock()
	ch, ok := c.pending[requestID]
	if ok {
		delete(c.pending, requestID)
	}
	c.mu.Unlock()
	if ok {
		ch <- r
	}
}

// connectionLost fails every waiting call with err and refuses later ones.
// Each pending entry is removed under mu before its channel (buffered, 1) is
// sent to, so deliver cannot also send to it.
func (c *Client) connectionLost(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lost == nil {
		c.lost = err
	}
	for id, ch := range c.pending {
		delete(c.pending, id)
		ch <- taskControlResult{err: err}
	}
}

// register reserves a request id and its answer channel, or refuses when the
// connection has already ended.
func (c *Client) register() (uint32, chan taskControlResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lost != nil {
		return 0, nil, c.lost
	}
	id := c.nextReq
	c.nextReq++
	ch := make(chan taskControlResult, 1)
	c.pending[id] = ch
	return id, ch, nil
}

// Conn exposes the underlying objproto.Connection for callers that need to
// SendMessage directly (e.g. raw JOIN bytes from pubsub.Client.JoinTopic).
func (c *Client) Conn() objproto.Connection { return c.conn.Connection() }

// Transport returns the trsf transport — used by callers that need to wait
// on server-initiated streams.
func (c *Client) Transport() trsf.Transport { return c.conn.Transport() }

// Pubsub returns the embedded pubsub.Client used for JOIN/LEAVE round-trips.
func (c *Client) Pubsub() *pubsub.Client { return c.conn.Pubsub() }

// Peer returns the underlying peer.Conn for callers that want to use its
// JoinAndGetStream / Publish helpers directly without re-implementing the
// JOIN+lookup+header dance.
func (c *Client) Peer() *peer.Conn { return c.conn }

// RoundTripTaskControl assigns a fresh request_id, sends the request, and
// blocks until the matching response arrives or ctx is cancelled. Concurrent
// callers are correlated independently — no implicit serialization beyond the
// objproto.Connection's send mutex.
func (c *Client) RoundTripTaskControl(ctx context.Context, req *protocol.TaskControlRequest) (*protocol.TaskControlResponse, error) {
	if err := c.expect.check(req.Header.Kind); err != nil {
		return nil, err
	}
	id, ch, err := c.register()
	if err != nil {
		return nil, err
	}

	req.Header.RequestId = id
	data := req.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})
	if err := c.sendTaskControlFrame(data); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, fmt.Errorf("send: %w", err)
	}

	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, ctx.Err()
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		resp := r.resp
		// Single-point PermissionDenied recognition: if the server rejects an
		// operation due to missing capability, surface a typed error rather than
		// returning the raw response. All native and wasm callers funnel through
		// RoundTripTaskControl, so this one check covers every gated operation.
		if resp.Kind == protocol.TaskControlKind_PermissionDenied &&
			req.Header.Kind != protocol.TaskControlKind_PermissionDenied {
			pd := resp.PermissionDenied()
			if pd != nil {
				return nil, newCapabilityDeniedError(pd, c.caller.Kind, c.self)
			}
		}
		return resp, nil
	}
}

// TaskControlResult is BeginTaskControl's answer: exactly one of Resp or Err.
type TaskControlResult struct {
	Resp *protocol.TaskControlResponse
	Err  error
}

// sendTaskControlFrame sends one encoded task-control request, refusing it
// first if it would not fit one datagram on a udp connection — where it would
// otherwise be dropped with no error at either end.
func (c *Client) sendTaskControlFrame(data []byte) error {
	conn := c.conn.Connection()
	return sendChecked(conn.ConnectionID().Transport, c.conn.MaxDatagramSize(), data, func(b []byte) error {
		_, _, err := conn.SendMessage(b)
		return err
	})
}

// sendChecked is the check and the send, without a connection, so the rule
// "refused means not sent" can be tested.
func sendChecked(transport string, budget int, data []byte, send func([]byte) error) error {
	if err := protocol.CheckControlMessage(transport, budget, len(data)); err != nil {
		return err
	}
	return send(data)
}

// BeginTaskControl is RoundTripTaskControl split in two: it assigns the id,
// sends the request, and hands back the channel the answer will arrive on.
//
// It exists for the one request shape a single round trip cannot express — a
// request whose BODY follows it on a client-initiated stream. `agent send`
// names its payload stream in the request, so the request must reach the wire
// BEFORE the body is written: until the server has read it nobody is draining
// that stream, and a body past the peer's receive window then blocks forever
// with the request still unsent. Awaiting the response first would deadlock;
// writing the body first re-creates exactly that hang.
//
// The returned channel is buffered and always receives exactly once, so a
// caller that stops waiting leaks nothing. On a send failure the pending entry
// is reclaimed here and no channel is returned at all.
func (c *Client) BeginTaskControl(req *protocol.TaskControlRequest) (<-chan TaskControlResult, error) {
	if err := c.expect.check(req.Header.Kind); err != nil {
		return nil, err
	}
	id, ch, err := c.register()
	if err != nil {
		return nil, err
	}

	req.Header.RequestId = id
	data := req.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})
	if err := c.sendTaskControlFrame(data); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, fmt.Errorf("send: %w", err)
	}

	out := make(chan TaskControlResult, 1)
	go func() {
		r := <-ch
		// The same PermissionDenied translation RoundTripTaskControl applies,
		// and for its reason: a caller of either entry point sees ONE error
		// type for a refusal, so no caller has to recognise the response kind
		// itself — which is what kept two hand-written capability names in the
		// agent CLI.
		if r.err == nil && r.resp != nil &&
			r.resp.Kind == protocol.TaskControlKind_PermissionDenied &&
			req.Header.Kind != protocol.TaskControlKind_PermissionDenied {
			if pd := r.resp.PermissionDenied(); pd != nil {
				out <- TaskControlResult{Err: newCapabilityDeniedError(pd, c.caller.Kind, c.self)}
				return
			}
		}
		out <- TaskControlResult{Resp: r.resp, Err: r.err}
	}()
	return out, nil
}

// Close tears down the underlying peer.Conn (best-effort wire-level Close
// + objproto connection shutdown). It does NOT touch the objproto.Endpoint,
// and that is the ownership rule rather than a gap: the Endpoint is
// process-scoped and bundles every connection made on it, so what a Close
// ends is the Connection. peer.StartEndpointMaintenance carries the full
// statement.
//
// A *Client does not survive a reconnect — Dial binds the PSK handshake, the
// pending map and the control handler to one conn — so a reconnecting process
// builds a new Client each time and keeps the SAME endpoint: NewProcessEndpoint
// once, DialWith per attempt. (An earlier version of this comment said
// long-running embedders "reuse the same *Client for the lifetime of the
// program", which stopped being true the day PersistLoop landed.)
func (c *Client) Close() {
	c.conn.Close()
}

// DialPeerConn establishes a peer.Conn to the server, transparently routing
// through a runner proxy when HARNESS_PROXY_VIA_RUNNER is set in the env.
//
// All harness-cli subcommands — admin tools (ls, session new, cancel, ...) AND
// agent-side helpers (agent send, file push from inside claude, ...) — go
// through here. Detection is purely env-based:
//
//   - HARNESS_PROXY_VIA_RUNNER unset/empty → direct dial peer.Dial(peerCID)
//   - HARNESS_PROXY_VIA_RUNNER set         → DialViaProxy(parsed, taskID)
//
// On the proxy path HARNESS_TASK_ID is required (Phase B ceremony binds the
// proxy_request to a task running on the proxy_runner). The env always sets
// it inside runner-spawned processes; missing it surfaces as a loud error
// rather than a silent direct-dial fall-back.
// It builds an endpoint of its own, which is right for a one-shot process and
// wrong for one that dials again: DialPeerConnWith is that caller's entry.
func DialPeerConn(ctx context.Context, peerCID objproto.ConnectionID) (*peer.Conn, error) {
	if strings.TrimSpace(os.Getenv("HARNESS_PROXY_VIA_RUNNER")) == "" {
		ep, err := NewProcessEndpoint(peerCID)
		if err != nil {
			return nil, err
		}
		return DialPeerConnWith(ctx, ep, peerCID)
	}
	return dialViaProxyFromEnv(ctx, peerCID)
}

// DialPeerConnWith dials on an endpoint the caller owns.
//
// The proxy branch is deliberately NOT given the endpoint: it dials a runner's
// listen address, which may be another transport entirely, and DialViaProxy
// builds what that leg needs. In practice no reconnecting process takes it —
// HARNESS_PROXY_VIA_RUNNER marks a process on a listening runner's host — an
// agent it spawned, or a credential client — and those are one-shot.
func DialPeerConnWith(ctx context.Context, ep objproto.Endpoint, peerCID objproto.ConnectionID) (*peer.Conn, error) {
	if strings.TrimSpace(os.Getenv("HARNESS_PROXY_VIA_RUNNER")) != "" {
		return dialViaProxyFromEnv(ctx, peerCID)
	}
	return peer.Dial(ctx, ep, peerCID, peer.DialConfig{
		Logger: slog.Default(),
	})
}

// proxyTaskID is the task id a proxy request names: HARNESS_TASK_ID for an
// agent the runner spawned, otherwise the task of the credential this process
// carries (a daemon on the runner's host). The runner only logs it; the server
// authenticates whoever comes through.
func proxyTaskID() (protocol.TaskID, error) {
	if os.Getenv("HARNESS_TASK_ID") != "" {
		return cliopts.ResolveTaskID("")
	}
	cred, err := connauth.ActiveCredential()
	if err != nil {
		return protocol.TaskID{}, fmt.Errorf("HARNESS_PROXY_VIA_RUNNER: %w", err)
	}
	if cred == nil {
		return protocol.TaskID{}, fmt.Errorf("HARNESS_PROXY_VIA_RUNNER set but no task identity: set HARNESS_TASK_ID, or carry a credential (--credential-file, %s, %s)",
			connauth.CredentialFileEnv, connauth.CredentialEnv)
	}
	return cred.TaskID, nil
}

func dialViaProxyFromEnv(ctx context.Context, peerCID objproto.ConnectionID) (*peer.Conn, error) {
	proxyVia := strings.TrimSpace(os.Getenv("HARNESS_PROXY_VIA_RUNNER"))

	proxyCID, err := cliopts.ResolveServerCID(proxyVia)
	if err != nil {
		return nil, fmt.Errorf("HARNESS_PROXY_VIA_RUNNER parse: %w", err)
	}
	taskID, err := proxyTaskID()
	if err != nil {
		return nil, err
	}
	slog.Info("cli: dialing server via runner proxy (Phase B)",
		"proxy_cid", proxyCID.String(),
		"server_cid", peerCID.String())
	return DialViaProxy(ctx, proxyCID, taskID)
}
