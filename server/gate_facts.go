package server

import (
	"encoding/hex"
	"time"

	"github.com/on-keyday/agent-harness/agentboard"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// gateFacts is the server state package gate reads, and the only
// gate.Facts implementation.
type gateFacts struct{ h *TaskHandler }

// LiveRecord is the task's record while a connection that proved credKey
// acts through it. A credential's liveness is read here, per request, not
// left to its status: an ended credential keeps its grant, and one whose
// expiry passed is still Active until the deadline watcher ends it
// (credential-tasks D8). The key comparison makes a re-key final for the old
// key (D18): the task stays live, so liveness alone would let a connection
// authenticated with the replaced key keep its authority. A connection that
// proved no key (zero) never matches a credential.
func (f gateFacts) LiveRecord(task protocol.TaskID, credKey [32]byte) (gate.Record, bool) {
	idHex := hex.EncodeToString(task.Id[:])
	t, ok := f.h.Tasks.Get(idHex)
	if !ok {
		return gate.Record{}, false
	}
	if t.Kind == protocol.TaskKind_Credential {
		cur, state, ok := f.h.Tasks.CredentialLive(idHex, time.Now())
		if !ok || state != CredentialLive || cur != credKey {
			return gate.Record{}, false
		}
	}
	return gate.Record{Grant: t.Grant(), Creator: t.CreatorTaskID}, true
}

func (f gateFacts) Children() map[string][]string { return childIndexOf(f.h.Tasks) }

func (f gateFacts) TaskExists(taskHex string) bool {
	_, ok := f.h.Tasks.Get(taskHex)
	return ok
}

func (f gateFacts) ForwardOf(id uint64) (gate.ForwardFacts, bool) {
	pf, ok := f.h.pforwards().get(id)
	if !ok {
		return gate.ForwardFacts{}, false
	}
	return forwardFacts(pf), true
}

// forwardFacts is what a ForwardEnd is asked about one forward.
func forwardFacts(pf *portForward) gate.ForwardFacts {
	return gate.ForwardFacts{ID: pf.forwardID, TaskHex: pf.taskIDHex, Direction: pf.direction, Host: pf.host,
		TargetHost: pf.targetHost, TargetPort: pf.targetPort, BindAddr: pf.bindAddr, BindPort: pf.bindPort, ClientCID: pf.clientCID, ClientGen: pf.clientGen,
		Run: pf.run, RunnerCID: pf.holder()}
}

func (f gateFacts) ExecOf(id uint64) (gate.ExecFacts, bool) {
	e, ok := f.h.execs().get(id)
	if !ok {
		return gate.ExecFacts{}, false
	}
	return execFacts(e), true
}

// execFacts is what an ExecEnd is asked about one exec.
func execFacts(e *execRun) gate.ExecFacts {
	ef := gate.ExecFacts{ID: e.execID, TaskHex: e.taskIDHex, RunnerID: e.runnerID, ClientCID: e.clientCID, ClientGen: e.clientGen, RunnerCID: e.runnerCID, Host: e.host}
	if e.action != nil {
		ef.HasAction, ef.Action = true, e.action.id
	}
	return ef
}

func (f gateFacts) RecordRetention(taskHex string, run uint32) (bool, time.Duration, uint32, bool) {
	if f.h.Records == nil {
		return false, 0, 0, false
	}
	return f.h.Records.RetentionOf(taskHex, run)
}

// RunEnded is the rule the reaps go by: a forward lives only while the run
// it was registered on is the task's run and is Running or Detached.
func (f gateFacts) RunEnded(taskHex string, run uint32) bool {
	t, ok := f.h.Tasks.Get(taskHex)
	if !ok || (t.Status != protocol.TaskStatus_Running && t.Status != protocol.TaskStatus_Detached) {
		return true
	}
	return run != 0 && t.Run != run
}

func (f gateFacts) ConnGeneration(cid objproto.ConnectionID) (uint64, bool) {
	f.h.clientKindsMu.Lock()
	defer f.h.clientKindsMu.Unlock()
	e, ok := f.h.identities[cid]
	return e.gen, ok
}

func (f gateFacts) RunnerConnCurrent(cid objproto.ConnectionID) bool {
	if f.h.Registry == nil {
		return false
	}
	if _, ok := f.h.Registry.Get(cid); !ok {
		return false
	}
	return !f.h.Registry.displaced(cid)
}

func (f gateFacts) RunnerCurrentFor(cid objproto.ConnectionID, r protocol.RunnerID) bool {
	return f.h.Registry != nil && f.h.Registry.isCurrentRunner(cid, r)
}

func (f gateFacts) RecordDefault() bool { return f.h.RecordDefault }

func (f gateFacts) Schedule(id string) (gate.StoredSchedule, bool) {
	if f.h.Sched == nil || f.h.Sched.Store == nil {
		return gate.StoredSchedule{}, false
	}
	sc, ok := f.h.Sched.Store.Get(id)
	if !ok {
		return gate.StoredSchedule{}, false
	}
	bound := ""
	if sc.State == protocol.ScheduleTaskState_Bound {
		bound = sc.TaskID
	}
	return gate.StoredSchedule{Grant: sc.Grant, Record: sc.Run.Record, BoundTask: bound, Creator: sc.Creator}, true
}

// IssueOfTask is the issue a decision started or resumed the task for, as
// the task listing's issue column names it.
func (f gateFacts) IssueOfTask(taskHex string) (string, bool) {
	if f.h.Issues == nil || f.h.Issues.Store == nil {
		return "", false
	}
	return f.h.Issues.Store.IssueOfTask(taskHex)
}

// identityEntry is a recorded identity and the generation of the connection
// that recorded it.
type identityEntry struct {
	id  gate.Identity
	gen uint64
}

// identityOf is who cid authenticated as; a connection whose handshake
// recorded nothing is gate.Identity{}, which holds nothing.
func (h *TaskHandler) identityOf(cid objproto.ConnectionID) gate.Identity {
	h.clientKindsMu.Lock()
	defer h.clientKindsMu.Unlock()
	return h.identities[cid].id
}

// ConnectionStarted gives a new connection on cid its generation, which its
// identity, forwards and execs carry and its teardown passes back
// (ConnectionEnded): a client reconnecting on the same id is a new
// generation, so the old connection's end touches only its own.
//
// Generations come from one counter, so each connection's is unique; the
// connection carries its own (streamingConn.ConnGen), and connGens keeps the
// latest per id only for a handle that does not.
func (h *TaskHandler) ConnectionStarted(cid objproto.ConnectionID) uint64 {
	h.clientKindsMu.Lock()
	defer h.clientKindsMu.Unlock()
	if h.connGens == nil {
		h.connGens = make(map[objproto.ConnectionID]uint64)
	}
	h.nextConnGen++
	h.connGens[cid] = h.nextConnGen
	return h.nextConnGen
}

// connGenOf is cid's latest generation: the fallback for a handle that does
// not carry its own (test fakes), and for test helpers.
func (h *TaskHandler) connGenOf(cid objproto.ConnectionID) uint64 {
	h.clientKindsMu.Lock()
	defer h.clientKindsMu.Unlock()
	return h.connGens[cid]
}

// connGenFor is the generation of the connection conn is: its own when the
// handle carries one (every production connection, streamingConn), so a
// late handshake or registration on an old connection is never recorded
// under a newer connection's generation.
func (h *TaskHandler) connGenFor(conn ConnHandle) uint64 {
	if g, ok := conn.(interface{ ConnGen() uint64 }); ok && g.ConnGen() != 0 {
		return g.ConnGen()
	}
	return h.connGenOf(conn.ConnectionID())
}

// ForgetIdentity drops cid's identity whatever its generation. Tests only;
// a connection's teardown forgets its own generation (ConnectionEnded).
func (h *TaskHandler) ForgetIdentity(cid objproto.ConnectionID) {
	h.clientKindsMu.Lock()
	defer h.clientKindsMu.Unlock()
	delete(h.identities, cid)
}

// forgetIdentityGen drops cid's identity only if generation gen recorded it,
// so an ended connection's teardown never wipes the identity of a new
// connection that came back on the same id.
func (h *TaskHandler) forgetIdentityGen(cid objproto.ConnectionID, gen uint64) {
	h.clientKindsMu.Lock()
	defer h.clientKindsMu.Unlock()
	if e, ok := h.identities[cid]; ok && e.gen == gen {
		delete(h.identities, cid)
	}
	if h.connGens[cid] == gen {
		delete(h.connGens, cid)
	}
}

// ConnectionEnded releases what a connection held, in the order its permits
// need: the identity first, because the drops end its forwards and execs with
// a permit minted from the fact that it has none any more (gate.OnConnGone).
// Called from the connection's teardown, after conn_closed (which still names
// the principal) and after a runner's registration is removed (which
// DropRunnerStateForwards' gate.OnRunnerGone reads).
//
// Port-forward registrations are keyed to the connection. Their control
// stream only signals teardown when the CLIENT closes it, which an
// abruptly-dead client never does, so they are dropped here or outlive the
// connection forever (DropPortForwardsForConn). Execs are keyed the same way:
// their stream DOES end, but the runner reads that as end-of-input while the
// child runs on, so a Ctrl-C'd `exec` left its row in `exec ls` and its
// process on the runner. The other side of the same fact: a RUNNER
// connection ending takes its session's forward state with it
// (RunHandle.Close), and ends the execs it was running
// (DropExecRunsForRunner).
//
// gen is the generation ConnectionStarted gave this connection: only its own
// identity, forwards and execs go.
func (h *TaskHandler) ConnectionEnded(cid objproto.ConnectionID, gen uint64) {
	h.forgetIdentityGen(cid, gen)
	h.DropPortForwardsForConn(cid, gen)
	h.DropRunnerStateForwards(cid)
	h.DropExecRunsForConn(cid, gen)
	h.DropExecRunsForRunner(cid)
	h.DropIdleWatchersForConn(cid)
}

// RecordRunnerIdentity records a runner connection the registry accepted as
// the runner r (authz gate P4, P-1). Before it a runner connection holds no
// identity, as every connection does before its handshake records one.
func (h *TaskHandler) RecordRunnerIdentity(conn ConnHandle, r protocol.RunnerID) {
	h.recordIdentity(conn.ConnectionID(), h.connGenFor(conn), gate.RunnerIdentity(r))
}

// recordIdentity is the one write of a connection's identity. Only the
// handshake functions call it (RecordClientIdentity, RecordCredentialIdentity,
// RecordRunnerIdentity).
//
// gen is the recording connection's own generation (connGenFor).
func (h *TaskHandler) recordIdentity(cid objproto.ConnectionID, gen uint64, id gate.Identity) {
	h.clientKindsMu.Lock()
	defer h.clientKindsMu.Unlock()
	if h.identities == nil {
		h.identities = make(map[objproto.ConnectionID]identityEntry)
	}
	h.identities[cid] = identityEntry{id: id, gen: gen}
}

// actorHex is the hex id of the task p acts as, "" for the operator and for
// no identity. Attribution and self-comparison only.
func actorHex(p gate.Principal) string {
	a := p.Actor()
	if a.Id == ([16]byte{}) {
		return ""
	}
	return hex.EncodeToString(a.Id[:])
}

// caller is a request's principal with the connection it arrived on, for a
// handler that also attributes by connection (its client kind, its log
// lines). Only its Principal decides anything.
type caller struct {
	gate.Principal
	cid objproto.ConnectionID
}

func callerOf(c *call) caller { return caller{c.Principal, c.Conn().ConnectionID()} }

// RecordClientIdentity records the client kind and (for agent connections) the
// principal TaskID for the given connection, calling OnAgentHello when wired.
// It does NOT send any wire response — the caller is responsible for that.
// Returns the resulting ClientHelloStatus (Ok on success, or a failure code if
// OnAgentHello rejected the agent ticket).
//
// This method is the recording-only half of the ClientHello case in Handle.
// The standalone ClientHello path calls it then sends a TaskControlResponse.
// The merged-PSK gate path calls it directly (no response — the gate's own
// PskAuthResponse is the sole client handshake ack).
func (h *TaskHandler) RecordClientIdentity(cid objproto.ConnectionID, conn ConnHandle, hello *protocol.ClientHello) protocol.ClientHelloStatus {
	status := protocol.ClientHelloStatus_Ok
	// S-D18: ClientKind.schedule is the server's own mark on what a schedule
	// started (resumed_by_kind / origin_kind); no connection may claim it.
	// ClientKind.credential is given only by the credential handshake
	// (RecordCredentialIdentity): a hello claiming it proved no key, and would
	// be attributed as a credential while holding no principal.
	// ClientKind.issue is likewise the server's mark on what an issue's decision
	// started (issue tracker D17).
	if hello.Kind == protocol.ClientKind_Schedule || hello.Kind == protocol.ClientKind_Credential || hello.Kind == protocol.ClientKind_Issue {
		return protocol.ClientHelloStatus_NotPermitted
	}
	if hello.Kind == protocol.ClientKind_Agent {
		if info := hello.AgentInfo(); info != nil && h.OnAgentHello != nil {
			status = h.OnAgentHello(conn, info)
		}
	}

	// Record kind for task-origin attribution only on success, so a rejected
	// agent is not attributed as kind=agent.
	if status == protocol.ClientHelloStatus_Ok {
		h.clientKindsMu.Lock()
		if h.clientKinds == nil {
			h.clientKinds = make(map[objproto.ConnectionID]protocol.ClientKind)
		}
		h.clientKinds[cid] = hello.Kind
		h.clientKindsMu.Unlock()
		// The handshake records who it proved, over anything the connection
		// id held before: a peer picks part of its id, so a new connection can
		// carry an ended one's (ForgetIdentity clears it at teardown; this is
		// the second line). An agent acts as its task; an agent hello naming
		// no task records nothing (only test wiring without OnAgentHello gets
		// here) and holds nothing. Every other kind proved the operator PSK at
		// the handshake. A hello AFTER the handshake is serveClientHello's
		// refusal, not a re-recording.
		switch {
		case hello.Kind == protocol.ClientKind_Agent:
			id := gate.Identity{}
			if info := hello.AgentInfo(); info != nil && info.TaskId.Id != ([16]byte{}) {
				id = gate.TaskIdentity(info.TaskId, [32]byte{})
			}
			h.recordIdentity(cid, h.connGenFor(conn), id)
		default:
			h.recordIdentity(cid, h.connGenFor(conn), gate.OperatorIdentity())
		}
		// Notify the server that identity is now established so it can
		// emit a conn_identified event on conns.status.
		if h.OnConnIdentified != nil {
			h.OnConnIdentified(conn.ConnectionID())
		}
	}
	return status
}

// RecordCredentialIdentity records a connection the gate accepted under
// AuthRole.credential: its kind is ClientKind_Credential and its principal is
// the credential task tid, exactly as an agent's is its task (D6). pub is the
// public key the gate verified the signature against; the connection's
// authority is bound to it (principalRecord), so it ends when the credential
// is re-keyed even while the connection is still open (D18: a replaced key is
// never valid again). It sends no wire response; the gate's PskAuthResponse
// is the handshake's answer.
//
// A zero tid is refused before anything is recorded: it names no task, so the
// credential handshake would have proved nothing. A zero pub is refused too:
// no live credential has it (CredentialLive), so it can only mean the key
// never reached here.
//
// Liveness is read again AFTER the principal is recorded, against pub. A
// revoke or re-key landing between the gate's check and this call either
// finds this connection when it closes the task's connections (it is already
// recorded), or is seen here: the task ended, or its key is no longer pub.
// Only an accepted connection gets a board identity (OnCredentialHello), and
// the re-check and that attach hold credentialMu, so no re-key or end lands
// between them.
func (h *TaskHandler) RecordCredentialIdentity(cid objproto.ConnectionID, conn ConnHandle, tid protocol.TaskID, pub [32]byte) protocol.ClientHelloStatus {
	if tid.Id == ([16]byte{}) || pub == ([32]byte{}) {
		return protocol.ClientHelloStatus_NotPermitted
	}
	h.clientKindsMu.Lock()
	if h.clientKinds == nil {
		h.clientKinds = make(map[objproto.ConnectionID]protocol.ClientKind)
	}
	h.clientKinds[cid] = protocol.ClientKind_Credential
	h.clientKindsMu.Unlock()
	h.recordIdentity(cid, h.connGenFor(conn), gate.TaskIdentity(tid, pub))

	idHex := hex.EncodeToString(tid.Id[:])
	now := time.Now()
	// The check and the board attach are one step against a re-key or an end
	// (credentialMu).
	h.credentialMu.Lock()
	if cur, state, ok := h.Tasks.CredentialLive(idHex, now); !ok || state != CredentialLive || cur != pub {
		h.credentialMu.Unlock()
		return protocol.ClientHelloStatus_NotPermitted
	}
	h.Tasks.TouchCredential(idHex, now)
	if h.OnCredentialHello != nil {
		h.OnCredentialHello(conn, tid)
	}
	h.credentialMu.Unlock()
	if h.OnConnIdentified != nil {
		h.OnConnIdentified(conn.ConnectionID())
	}
	return protocol.ClientHelloStatus_Ok
}

// The board's reach decisions (gate.Facts), agentboard's own, for the board
// state the connection holds (boardStateOf) or for a task named by id. A
// server with no board answers no.

func (f gateFacts) BoardPublishable(cid objproto.ConnectionID, task protocol.TaskID, topic string) bool {
	st := f.boardStateFor(cid, task)
	return st != nil && f.h.Board.Publishable(st, topic)
}

func (f gateFacts) BoardReadable(cid objproto.ConnectionID, task protocol.TaskID, topic string) bool {
	st := f.boardStateFor(cid, task)
	return st != nil && f.h.Board.Readable(st, topic)
}

func (f gateFacts) BoardSubscribes(cid objproto.ConnectionID, task protocol.TaskID, topic string) bool {
	st := f.boardStateFor(cid, task)
	return st != nil && f.h.Board.Subscribes(st, topic)
}

// boardStateFor is cid's board state when it belongs to task: the gate asks
// about the caller's own task, and a state that is another task's answers
// for nothing.
func (f gateFacts) boardStateFor(cid objproto.ConnectionID, task protocol.TaskID) *agentboard.ConnState {
	if f.h.Board == nil {
		return nil
	}
	st := f.h.boardStateOf(cid)
	if st == nil {
		return nil
	}
	if _, tid, _, _ := st.Identity(); tid != task {
		return nil
	}
	return st
}

func (f gateFacts) BoardPublishableBy(task protocol.TaskID, topic string) bool {
	return f.h.Board != nil && f.h.Board.PublishableBy(task, topic)
}

func (f gateFacts) BoardGrantableBy(task protocol.TaskID, topic string) bool {
	return f.h.Board != nil && f.h.Board.GrantableBy(task, topic)
}

func (f gateFacts) BoardSeqTopic(seq uint64) (string, bool) {
	if f.h.Board == nil {
		return "", false
	}
	m, ok := f.h.Board.Retained(seq)
	return m.Topic, ok
}

func (f gateFacts) BoardArchiveTopic(id string) (string, bool) {
	if f.h.Board == nil {
		return "", false
	}
	info, ok, err := f.h.Board.ArchiveOf(id)
	if err != nil || !ok {
		return "", false
	}
	return info.Topic, true
}

// Runner messages (gate.Facts, the RunnerRouter's questions).

func (f gateFacts) RunnerOwnsTask(cid objproto.ConnectionID, taskHex string) bool {
	return f.h.Registry != nil && f.h.Registry.ownsTask(cid, taskHex)
}

func (f gateFacts) LastRunner(taskHex string) (protocol.RunnerID, bool) {
	t, ok := f.h.Tasks.Get(taskHex)
	if !ok || t.AssignedTo.IsZero() {
		return protocol.RunnerID{}, false
	}
	return t.AssignedTo, true
}

func (f gateFacts) DataPlaneGrantRunner(grant [16]byte) (objproto.ConnectionID, bool) {
	if f.h.DataPlaneGrantRunner == nil {
		return objproto.ConnectionID{}, false
	}
	return f.h.DataPlaneGrantRunner(grant)
}

func (f gateFacts) AwaitsAnswer(cid objproto.ConnectionID, kind gate.AnswerKind, requestID uint32) bool {
	return f.h.AwaitsAnswer != nil && f.h.AwaitsAnswer(cid, kind, requestID)
}
