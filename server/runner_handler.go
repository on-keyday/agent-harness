package server

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"log/slog"
	"path"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/agentboard"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// RunnerHandler decodes inbound RunnerMessage payloads from runners
// and applies them to Registry and TaskStore.
type RunnerHandler struct {
	// AuthOf reports the enrolled runner key the connection authenticated
	// with. nil (test wiring) registers the runner with no key.
	AuthOf func(cid objproto.ConnectionID) ed25519.PublicKey
	// BindingOf reports the tasks an enrolled key is bound to (bound
	// enrollment, C2); nil = unbound. ok is false when the key has no record
	// any more -- unenrolled after the gate admitted it -- and registration is
	// then refused: reading a missing record as "no binding" would register
	// the runner unbound, the widest answer. nil func (test wiring): unbound.
	BindingOf func(key ed25519.PublicKey) (ids []protocol.TaskID, ok bool)
	// KickConn ends a connection from the server side (Server.kickConn).
	KickConn func(cid objproto.ConnectionID)

	Registry *Registry
	Tasks    *TaskStore
	// Facts are the gate's server facts the runner routes check ownership
	// against (gateFacts over the server's TaskHandler, wired in Server.New).
	Facts         gate.Facts
	routerOnce    sync.Once
	runnerRouter  *gate.RunnerRouter[ConnHandle]
	Now           func() time.Time
	OnChange      func()              // called after any state mutation, used to trigger Scheduler.Tick
	OnTaskStarted func(taskID string) // optional; called when the runner reports TaskStarted
	OnTaskUsage   func(taskID string) // optional; called when what a task used changed

	// Board is the agentboard instance for ticket lifecycle management.
	// When nil, ticket revocation is skipped (safe for tests that do not wire a Board).
	Board *agentboard.Board

	// OnEstablishRelayResponse, when non-nil, is invoked with the runner's
	// stringified ConnectionID and the decoded EstablishRelayResponse. Server.New
	// wires this to Server.deliverEstablishRelayResponse, which routes the reply
	// to the goroutine that sent the corresponding EstablishRelayRequest.
	//
	// Nil-safe: tests that do not exercise the via-relay path leave it unwired.
	OnEstablishRelayResponse func(conn ConnHandle, resp protocol.EstablishRelayResponse)

	// OnAuthorizeDataPlaneResponse is the same wiring for the data-plane
	// grant push. Server.New points it at Server.deliverAuthorizeDataPlaneResponse.
	OnAuthorizeDataPlaneResponse func(conn ConnHandle, resp protocol.AuthorizeDataPlaneResponse)

	// OnAuthorizeDataPlaneUndecodable is called when an answer of that kind does
	// not decode, which is what a runner of another build sends. It names no
	// request that can be read. Server.New points it at
	// Server.failAuthorizeDataPlane.
	OnAuthorizeDataPlaneUndecodable func(conn ConnHandle, err error)

	// OnDataPlaneFinished is the runner reporting that one data-plane
	// connection has ended, so the forwarding entry and the record of the
	// grant go now rather than on a timer.
	OnDataPlaneFinished func(by gate.RunnerDataPlaneReport, grantID [16]byte)

	// OnHeldTasksReported reconciles a reconnecting runner's held-task report
	// against the log and returns what the server accepted. Called at the
	// identity gate, inside the hello handling, so registration and
	// re-adoption are one decision.
	OnHeldTasksReported func(identity protocol.RunnerID, report protocol.HeldTasksReport) ReadoptResult

	// OnHoldTasksAck routes a runner's hold ack to the shutdown sequence
	// waiting for it. The first argument is the runner's IDENTITY hex, which
	// is the correlation key: one hold goes to every registered runner and
	// each answers once.
	OnHoldTasksAck func(identityHex string, ack protocol.HoldTasksAck)
	// OnHoldTasksAckPending says a hold ack is on its way on a stream
	// (hold_tasks_ack_streamed), as soon as the message arrives, so the hold
	// sequence gives its body one more ack timeout (bodies-streamed spec B12).
	OnHoldTasksAckPending func(identityHex string)

	// OnExecRunFinished, when non-nil, hands an out-of-band exec's outcome to
	// the TaskHandler that registered it — a func field rather than a handler
	// reference, like the callbacks above, because the two handlers are wired
	// together by Server.New and not by owning each other.
	//
	// Nil-safe: a runner handler with no exec registry behind it drops the
	// report, which is what a test constructing one in isolation wants.
	OnExecRunFinished func(by gate.RunnerExecReport, fin *protocol.ExecRunFinished)

	// TakePendingDialOrigin, when non-nil, retrieves and removes the
	// DialOrigin stashed by the OnDialed callback for the given ConnectionID.
	// nil means the server did not dial this connection (link dialed_in).
	// Server.Run wires this to Server.takePendingDialOrigin.
	TakePendingDialOrigin func(cid objproto.ConnectionID) *DialOrigin

	// ChainedRelay, when non-nil, handles RunnerMessage{RequestChainedRelay}
	// from runners that were registered via Phase C. Wired to
	// Server.chainedRelay in Server.New.
	// Nil-safe: tests that do not exercise the chained-relay path leave it unwired.
	ChainedRelay *ChainedRelayHandler

	// OnRemoteForwardConn, when non-nil, handles RunnerMessage{RemoteForwardConn}
	// (a connection accepted on a remote-forward listener). Wired to
	// TaskHandler.handleRemoteForwardConn in Server.New.
	OnRemoteForwardConn func(conn ConnHandle, by gate.RunnerForwardReport, msg *protocol.RemoteForwardConn)

	// OnForwardSetupResult, when non-nil, handles
	// RunnerMessage{ForwardSetupResult} (the runner's setup result for a forward).
	// Wired to TaskHandler.handleForwardSetupResult in Server.New.
	OnForwardSetupResult func(by gate.RunnerForwardReport, msg *protocol.ForwardSetupResult)

	// OnForwardEnded, when non-nil, handles RunnerMessage{ForwardEnded}: the
	// runner's end of a forward failed after setup. Wired to
	// TaskHandler.handleForwardEnded in Server.New.
	OnForwardEnded func(by gate.RunnerForwardReport, msg *protocol.ForwardEnded)

	// OnRunnerDisplaced, when non-nil, is called with the connection a hello
	// took the runner's identity from (Registry.Add's displaced id). That
	// connection's session is gone on the runner's side, and its own teardown
	// arrives only at the ping timeout. Wired in Server.New.
	OnRunnerDisplaced func(displaced objproto.ConnectionID)

	// OnRunnerRegistered, when non-nil, is called once the registry accepted
	// a hello: the connection now holds the runner identity it registered as.
	// Wired in Server.New to TaskHandler.RecordRunnerIdentity.
	OnRunnerRegistered func(conn ConnHandle, r protocol.RunnerID)

	// OnRunnerUpdated, when non-nil, is called after a runner_config put a
	// reread roots-file configuration in place (roots-reload spec R9).
	OnRunnerUpdated func(RunnerEntry)
	// OnUpdateEnded, when set, receives a runner's report of an update it
	// started (runner update).
	OnUpdateEnded func(RunnerEntry, protocol.UpdateEnded)
	// OnMaintEnded, when set, receives a runner's report of a maintenance
	// operation it started.
	OnMaintEnded func(RunnerEntry, protocol.MaintenanceEnded)
	// OnRootsEdited, when set, receives an answer to an edit_roots, once the
	// runner that was asked is known to have sent it (gate.AnswerRootsEdit).
	OnRootsEdited func(protocol.RootsEdited)
	// OnCheckPaths is OnRootsEdited for the answer to a check_paths
	// (gate.AnswerCheckPaths).
	OnCheckPaths func(protocol.CheckPathsResponse)

	// OnConnIdentified, when non-nil, is called after a runner has been
	// registered via RunnerHello so the server can emit a conn_identified event
	// on conns.status. Called with the runner's connection ID string.
	// Nil-safe; tests that do not exercise the event path leave it unwired.
	OnConnIdentified func(cid objproto.ConnectionID)

	// How long a streamed body may take from the message that names it
	// (docs/superpowers/specs/2026-12-04-runner-control-bodies-streamed-design.md
	// B8, B12). Zero: 10 s for a hello or RunnerConfig body, the hold-ack
	// timeout for an ack body.
	HelloBodyTimeout  time.Duration
	ConfigBodyTimeout time.Duration
	AckBodyTimeout    time.Duration

	queues runnerQueues
}

// Handle decodes a RunnerMessage payload (the full bytes including the Kind byte,
// as produced by RunnerMessage.MustAppend) and applies it to the Registry and TaskStore.
// Decode failures and missing inner variants are logged and silently dropped (no panic).

// runnerRoutes is what each runner message kind is about (spec §5.7): the
// RunnerRouter accepts it only from the runner connection that owns that,
// and dispatch runs it. A kind whose variant is absent names nothing and is
// dropped with the "variant is nil" error dispatch used to log.
func (h *RunnerHandler) runnerRoutes() map[protocol.RunnerMessageType]gate.RunnerRoute[ConnHandle] {
	task := func(get func(*protocol.RunnerMessage) *protocol.TaskID) func(*protocol.RunnerMessage) gate.Owned {
		return func(m *protocol.RunnerMessage) gate.Owned {
			if id := get(m); id != nil {
				return gate.OwnedTask(*id)
			}
			return gate.Owned{}
		}
	}
	forward := func(id uint64, ok bool) gate.Owned {
		if !ok {
			return gate.Owned{}
		}
		return gate.OwnedForward(id)
	}
	self := func(present bool) gate.Owned {
		if !present {
			return gate.Owned{}
		}
		return gate.Self()
	}
	route := func(names func(*protocol.RunnerMessage) gate.Owned) gate.RunnerRoute[ConnHandle] {
		return gate.RunnerRoute[ConnHandle]{Names: names, Handle: h.dispatch}
	}
	return map[protocol.RunnerMessageType]gate.RunnerRoute[ConnHandle]{
		protocol.RunnerMessageType_Hello: route(func(m *protocol.RunnerMessage) gate.Owned { return self(m.Hello() != nil) }),
		protocol.RunnerMessageType_TaskAccepted: route(task(func(m *protocol.RunnerMessage) *protocol.TaskID {
			if v := m.TaskAccepted(); v != nil {
				return &v.TaskId
			}
			return nil
		})),
		protocol.RunnerMessageType_TaskStarted: route(task(func(m *protocol.RunnerMessage) *protocol.TaskID {
			if v := m.TaskStarted(); v != nil {
				return &v.TaskId
			}
			return nil
		})),
		protocol.RunnerMessageType_TaskExecPlace: route(task(func(m *protocol.RunnerMessage) *protocol.TaskID {
			if v := m.TaskExecPlace(); v != nil {
				return &v.TaskId
			}
			return nil
		})),
		protocol.RunnerMessageType_TaskFinished: route(task(func(m *protocol.RunnerMessage) *protocol.TaskID {
			if v := m.TaskFinished(); v != nil {
				return &v.TaskId
			}
			return nil
		})),
		protocol.RunnerMessageType_Heartbeat:         route(func(*protocol.RunnerMessage) gate.Owned { return gate.Dead() }),
		protocol.RunnerMessageType_TrsfStateResponse: route(func(*protocol.RunnerMessage) gate.Owned { return gate.Dead() }),
		protocol.RunnerMessageType_EstablishRelayResponse: route(func(m *protocol.RunnerMessage) gate.Owned {
			r := m.EstablishRelayResponse()
			if r == nil {
				return gate.Owned{}
			}
			// The answer to the slot it names (relayWaitKey).
			return gate.AnswersRequest(gate.AnswerEstablishRelay, uint32(r.SlotId))
		}),
		protocol.RunnerMessageType_AuthorizeDataPlaneResponse: route(func(m *protocol.RunnerMessage) gate.Owned {
			r := m.AuthorizeDataPlaneResponse()
			if r == nil {
				return gate.Owned{}
			}
			// The answer to the slot it names (dpWaitKey).
			return gate.AnswersRequest(gate.AnswerAuthorizeDataPlane, uint32(r.SlotId))
		}),
		// The server keeps no waiter for a revoke answer: its one effect is a
		// log line naming the sender (P-8).
		protocol.RunnerMessageType_RevokeDataPlaneResponse: route(func(m *protocol.RunnerMessage) gate.Owned {
			return self(m.RevokeDataPlaneResponse() != nil)
		}),
		protocol.RunnerMessageType_RequestChainedRelay: route(func(m *protocol.RunnerMessage) gate.Owned { return self(m.RequestChainedRelay() != nil) }),
		// Keyed by the sender's own identity (deliverHoldTasksAck).
		protocol.RunnerMessageType_HoldTasksAck: route(func(m *protocol.RunnerMessage) gate.Owned { return self(m.HoldTasksAck() != nil) }),
		// Never served as itself: Handle reads its ids off the stream and serves
		// the HoldTasksAck they make (runner_bodies.go finishBody).
		protocol.RunnerMessageType_HoldTasksAckStreamed: route(func(m *protocol.RunnerMessage) gate.Owned {
			return self(m.HoldTasksAckStreamed() != nil)
		}),
		// The runner's own configuration (roots-reload spec §5.4).
		protocol.RunnerMessageType_RunnerConfig: route(func(m *protocol.RunnerMessage) gate.Owned { return self(m.RunnerConfig() != nil) }),
		// The runner's own agents (agents-reload spec §5.4).
		protocol.RunnerMessageType_RunnerAgents: route(func(m *protocol.RunnerMessage) gate.Owned { return self(m.RunnerAgents() != nil) }),
		// A reading of the runner's own machine.
		protocol.RunnerMessageType_HostStats:    route(func(m *protocol.RunnerMessage) gate.Owned { return self(m.HostStats() != nil) }),
		protocol.RunnerMessageType_HostCpuUsage: route(func(m *protocol.RunnerMessage) gate.Owned { return self(m.HostCpuUsage() != nil) }),
		protocol.RunnerMessageType_HostMachine:  route(func(m *protocol.RunnerMessage) gate.Owned { return self(m.HostMachine() != nil) }),
		protocol.RunnerMessageType_DirectSocket: route(func(m *protocol.RunnerMessage) gate.Owned { return self(m.DirectSocket() != nil) }),
		protocol.RunnerMessageType_CheckPathsResponse: route(func(m *protocol.RunnerMessage) gate.Owned {
			if v := m.CheckPathsResponse(); v != nil {
				return gate.AnswersRequest(gate.AnswerCheckPaths, v.RequestId)
			}
			return gate.Owned{}
		}),
		protocol.RunnerMessageType_UpdateTargets: route(func(m *protocol.RunnerMessage) gate.Owned { return self(m.UpdateTargets() != nil) }),
		protocol.RunnerMessageType_UpdateEnded:   route(func(m *protocol.RunnerMessage) gate.Owned { return self(m.UpdateEnded() != nil) }),
		// The answer to an edit of its roots file.
		protocol.RunnerMessageType_RootsEdited: route(func(m *protocol.RunnerMessage) gate.Owned {
			if v := m.RootsEdited(); v != nil {
				return gate.AnswersRequest(gate.AnswerRootsEdit, v.RequestId)
			}
			return gate.Owned{}
		}),
		// Read after the run ended, so from the runner that ran it.
		protocol.RunnerMessageType_TaskUsage: route(func(m *protocol.RunnerMessage) gate.Owned {
			if v := m.TaskUsage(); v != nil {
				return gate.OwnedRanTask(v.TaskId)
			}
			return gate.Owned{}
		}),
		protocol.RunnerMessageType_MaintenanceTargets: route(func(m *protocol.RunnerMessage) gate.Owned {
			return self(m.MaintenanceTargets() != nil)
		}),
		protocol.RunnerMessageType_MaintenanceEnded: route(func(m *protocol.RunnerMessage) gate.Owned {
			return self(m.MaintenanceEnded() != nil)
		}),
		protocol.RunnerMessageType_RemoteForwardConn: route(func(m *protocol.RunnerMessage) gate.Owned {
			v := m.RemoteForwardConn()
			return forward(func() uint64 {
				if v == nil {
					return 0
				}
				return v.ForwardId
			}(), v != nil)
		}),
		protocol.RunnerMessageType_ForwardSetupResult: route(func(m *protocol.RunnerMessage) gate.Owned {
			v := m.ForwardSetupResult()
			if v == nil {
				return gate.Owned{}
			}
			return forward(v.ForwardId, true)
		}),
		protocol.RunnerMessageType_ForwardEnded: route(func(m *protocol.RunnerMessage) gate.Owned {
			v := m.ForwardEnded()
			if v == nil {
				return gate.Owned{}
			}
			return forward(v.ForwardId, true)
		}),
		protocol.RunnerMessageType_ExecRunFinished: route(func(m *protocol.RunnerMessage) gate.Owned {
			if v := m.ExecRunFinished(); v != nil {
				return gate.OwnedExec(v.ExecId)
			}
			return gate.Owned{}
		}),
		protocol.RunnerMessageType_DataPlaneFinished: route(func(m *protocol.RunnerMessage) gate.Owned {
			if v := m.DataPlaneFinished(); v != nil {
				return gate.OwnedDataPlane(v.GrantId)
			}
			return gate.Owned{}
		}),
	}
}

// router is the RunnerRouter over runnerRoutes, built once. Its facts are the
// server's (Facts, wired in Server.New); a handler built alone in a test reads
// the same implementation over its own registry and task store, so ownership
// is still checked and an answer is awaited by nobody.
func (h *RunnerHandler) router() *gate.RunnerRouter[ConnHandle] {
	h.routerOnce.Do(func() {
		f := h.Facts
		if f == nil {
			f = gateFacts{&TaskHandler{Registry: h.Registry, Tasks: h.Tasks}}
		}
		h.runnerRouter = gate.NewRunnerRouter(f, h.runnerRoutes())
	})
	return h.runnerRouter
}

// dispatch runs one runner message the router admitted. The ownership it
// checked arrives on c as a report, which the effect that needs it takes.
func (h *RunnerHandler) dispatch(c *gate.RunnerCall[ConnHandle]) {
	conn, msg := c.Conn(), c.Msg()
	runnerID := conn.ConnectionID()
	now := h.Now()

	switch msg.Kind {
	case protocol.RunnerMessageType_Hello:
		hello := msg.Hello()
		if hello == nil {
			slog.Error("RunnerHandler: Hello variant is nil", "runnerID", runnerID)
			return
		}
		maxTasks := int(hello.MaxTasks)
		if maxTasks < 1 {
			maxTasks = 1
		}
		entry := runnerEntryFromHello(runnerID, *hello, maxTasks, now)
		entry.Conn = conn
		// What the server knew when it made this connection, if it did. nil:
		// the runner dialed in.
		var origin *DialOrigin
		if h.TakePendingDialOrigin != nil {
			origin = h.TakePendingDialOrigin(conn.ConnectionID())
		}
		entry.Link = protocol.RunnerLink_DialedIn
		if origin != nil {
			entry.Link = origin.Link
			entry.LinkRecord = origin.RecordID
			entry.LinkTarget = origin.Candidate
			if origin.Via != nil {
				entry.Via = origin.Via.Via
				entry.ViaDialAddr = origin.Via.ViaDialAddr
				if origin.Via.Via != nil {
					entry.LinkVia = origin.Via.Via.Identity
				}
			}
		}
		if h.AuthOf != nil {
			entry.Key = h.AuthOf(conn.ConnectionID())
		}
		if h.BindingOf != nil && entry.Key != nil {
			ids, ok := h.BindingOf(entry.Key)
			if !ok {
				slog.Warn("runner registration refused: its key is no longer enrolled",
					"key", keyPrefix(entry.Key), "identity", hello.RunnerId.Hex())
				if origin != nil && origin.OnRefused != nil {
					origin.OnRefused("key no longer enrolled: " + keyPrefix(entry.Key))
				}
				if h.KickConn != nil {
					h.KickConn(conn.ConnectionID())
				}
				return
			}
			if len(ids) > 0 {
				entry.Bound = make(map[string]struct{}, len(ids))
				for _, id := range ids {
					entry.Bound[hex.EncodeToString(id.Id[:])] = struct{}{}
				}
			}
		}
		// A dial record names the key its runner must prove. Checked BEFORE
		// the registry: the gate has already answered ok, so a refusal here is
		// the only one that keeps the connection out of the registry — and out
		// of the runner's notion of "my server" (no RunnerHelloResponse is
		// sent, which is what makes a listen-mode runner switch connections).
		// Same shape as the identity-key refusal below: a plain drop.
		if origin != nil && origin.ExpectKey != nil && !origin.ExpectKey.Equal(entry.Key) {
			reason := "key mismatch: " + keyPrefix(entry.Key)
			slog.Warn("runner registration refused: dial record bound to another key",
				"record", fmt.Sprintf("%08x", origin.RecordID), "key", keyPrefix(entry.Key),
				"want", keyPrefix(origin.ExpectKey))
			if origin.OnRefused != nil {
				origin.OnRefused(reason)
			}
			if h.KickConn != nil {
				h.KickConn(conn.ConnectionID())
			}
			return
		}
		displaced, err := h.Registry.Add(entry)
		if err != nil {
			// Another key claims a live identity. The gate already said ok, so
			// the runner sees a plain drop and retries.
			var held string
			if cur, ok := h.Registry.GetByIdentity(hello.RunnerId); ok {
				held = keyPrefix(cur.Key)
			}
			slog.Warn("runner registration refused", "err", err, "identity", hello.RunnerId.Hex(),
				"key", keyPrefix(entry.Key), "held_by_key", held)
			if origin != nil && origin.OnRefused != nil {
				origin.OnRefused("refused: its identity is held by a runner on key " + held)
			}
			if h.KickConn != nil {
				h.KickConn(conn.ConnectionID())
			}
			return
		}
		if h.OnRunnerRegistered != nil {
			h.OnRunnerRegistered(conn, hello.RunnerId)
		}
		if displaced != (objproto.ConnectionID{}) && h.OnRunnerDisplaced != nil {
			h.OnRunnerDisplaced(displaced)
		}
		if origin != nil && origin.OnRegistered != nil {
			origin.OnRegistered(hello.RunnerId)
		}

		// Notify the server that runner identity is now established so it can
		// emit a conn_identified event on conns.status.
		if h.OnConnIdentified != nil {
			h.OnConnIdentified(runnerID)
		}

		// Echo the identity the runner minted back at it. It is no longer an
		// assignment — the runner already knows the value, and could not be
		// told a stable one anyway (the server would have to recognise the
		// runner before it could re-issue the same id, which requires the
		// runner to name itself first). It stays on the wire so a value that
		// comes back different is visible instead of silently disagreeing, and
		// because the runner gates HARNESS_RUNNER_ID on having heard it.
		// Re-adoption happens HERE, in the same step as registration, because
		// the report rode in on the hello. A runner that held nothing sends an
		// empty list and this is a no-op.
		var readopted ReadoptResult
		if h.OnHeldTasksReported != nil {
			readopted = h.OnHeldTasksReported(hello.RunnerId, hello.Held)
		}

		rhResp := &protocol.RunnerRequest{Kind: protocol.RunnerRequestType_RunnerHelloResponse}
		resp := protocol.RunnerHelloResponse{YourRunnerId: hello.RunnerId}
		// This server reads update_targets and update_ended (runner update);
		// a runner sends neither before it has seen this.
		resp.SetReadsUpdateTargets(true)
		// ... and maintenance_targets / maintenance_ended (maintenance
		// operations), which a runner sends instead once it has seen this.
		resp.SetReadsMaintenanceTargets(true)
		// ... and a HostStats carrying the temp dir (tmp_present).
		resp.SetReadsHostTmp(true)
		// ... and a TaskExecPlace after a task's start (exec-place spec P10).
		resp.SetReadsTaskExecPlace(true)
		// ... and what a task used (issue 4da8d0ab).
		resp.SetReadsTaskUsage(true)
		// The ACCEPTED ids, not the refused ones: the runner kills every held
		// child absent from this list, so a set the server forgets to fill
		// kills children (loud, recoverable) instead of stranding them
		// (silent). It is also the only channel that reaches a task cancelled
		// while it was held.
		// Declined: this server did not reconcile the report (it is shutting
		// down), so the empty accepted list below must not be read as "none
		// of yours survives". The runner keeps its children and waits for the
		// next server.
		resp.SetDeclined(readopted.Declined)
		if hello.BodiesV2() {
			// A bitmap over the report's order instead of the id list, so 8192
			// held tasks still fit one datagram; and this server reads the
			// runner's streamed ack and RunnerConfig (bodies-streamed spec B6,
			// B10). A declined answer carries an empty bitmap.
			accepted := make(map[int]bool, len(readopted.AcceptedIdx))
			for _, i := range readopted.AcceptedIdx {
				accepted[i] = true
			}
			n := len(hello.Held.Tasks)
			if readopted.Declined {
				n = 0
			}
			resp.SetAcceptedBitmapPresent(true)
			resp.SetReadsStreamedBodies(true)
			if !resp.SetAcceptedBitmap(protocol.EncodeAcceptedBitmap(n, func(i int) bool { return accepted[i] })) {
				slog.Error("RunnerHandler: accepted bitmap too long for the response",
					"runner", runnerID, "reported", n)
			}
		} else if !resp.SetAccepted(readopted.Accepted) {
			slog.Error("RunnerHandler: accepted list too long for the response",
				"runner", runnerID, "count", len(readopted.Accepted))
		}
		rhResp.SetRunnerHelloResponse(resp)
		if err := sendRunnerRequest(conn, rhResp); err != nil {
			slog.Error("RunnerHandler: send RunnerHelloResponse failed", "runner", runnerID, "err", err)
		}

	case protocol.RunnerMessageType_TaskAccepted:
		ta := msg.TaskAccepted()
		if ta == nil {
			slog.Error("runner_handler: TaskAccepted variant missing", "runner", runnerID)
			return
		}
		accepted := hex.EncodeToString(ta.TaskId.Id[:])
		if !c.TaskReport().Covers(accepted) {
			return
		}
		if !h.Registry.NoteTaskActivity(runnerID, now) {
			slog.Error("runner_handler: NoteTaskActivity on unknown runner", "runner", runnerID)
			return
		}

	case protocol.RunnerMessageType_TaskStarted:
		taskStarted := msg.TaskStarted()
		if taskStarted == nil {
			slog.Error("RunnerHandler: TaskStarted variant is nil", "runnerID", runnerID)
			return
		}
		taskID := hex.EncodeToString(taskStarted.TaskId.Id[:])
		if !c.TaskReport().Covers(taskID) {
			return
		}
		if !h.Tasks.SetWorktreeDir(taskID, string(taskStarted.WorktreeDir)) {
			slog.Error("RunnerHandler: TaskStarted for unknown task", "runnerID", runnerID, "taskID", taskID)
			return
		}
		if h.OnTaskStarted != nil {
			h.OnTaskStarted(taskID)
		}

	case protocol.RunnerMessageType_TaskExecPlace:
		v := msg.TaskExecPlace()
		if v == nil {
			slog.Error("RunnerHandler: TaskExecPlace variant is nil", "runnerID", runnerID)
			return
		}
		taskID := hex.EncodeToString(v.TaskId.Id[:])
		if !c.TaskReport().Covers(taskID) {
			return
		}
		if !h.Tasks.SetExecRunPlace(taskID, v.Place) {
			slog.Error("RunnerHandler: TaskExecPlace for unknown task", "runnerID", runnerID, "taskID", taskID)
			return
		}

	case protocol.RunnerMessageType_ExecRunFinished:
		if fin := msg.ExecRunFinished(); fin != nil && h.OnExecRunFinished != nil {
			h.OnExecRunFinished(c.ExecReport(), fin)
		}

	case protocol.RunnerMessageType_TaskFinished:
		tf := msg.TaskFinished()
		if tf == nil {
			slog.Error("RunnerHandler: TaskFinished variant is nil", "runnerID", runnerID)
			return
		}
		taskID := hex.EncodeToString(tf.TaskId.Id[:])
		if !c.TaskReport().Covers(taskID) {
			return
		}
		// Tasks.Finish silently no-ops if task is not found — that is acceptable.
		h.Tasks.Finish(taskID, tf.ExitCode, tf.ErrorMessage)
		// Release the capacity slot so the dispatcher can re-use it.
		h.Registry.UnbindTask(runnerID, taskID)
		// Revoke the auth ticket so the agent can no longer authenticate for this task.
		boardRevokeTask(h.Board, identityOfConn(h.Registry, runnerID), taskID)

	case protocol.RunnerMessageType_EstablishRelayResponse:
		er := msg.EstablishRelayResponse()
		if er == nil {
			slog.Error("RunnerHandler: EstablishRelayResponse variant is nil", "runnerID", runnerID)
			return
		}
		if h.OnEstablishRelayResponse != nil {
			h.OnEstablishRelayResponse(conn, *er)
		} else {
			slog.Warn("RunnerHandler: EstablishRelayResponse arrived but no handler wired",
				"runnerID", runnerID, "status", er.Status)
		}
		// EstablishRelayResponse does not mutate Registry/Tasks; suppress the
		// trailing OnChange so we don't run a spurious Scheduler.Tick.
		return

	case protocol.RunnerMessageType_AuthorizeDataPlaneResponse:
		ad := msg.AuthorizeDataPlaneResponse()
		if ad == nil {
			slog.Error("RunnerHandler: AuthorizeDataPlaneResponse variant is nil", "runnerID", runnerID)
			return
		}
		if h.OnAuthorizeDataPlaneResponse != nil {
			h.OnAuthorizeDataPlaneResponse(conn, *ad)
		} else {
			slog.Warn("RunnerHandler: AuthorizeDataPlaneResponse arrived but no handler wired",
				"runnerID", runnerID, "status", ad.Status)
		}
		// Mutates nothing schedulable, same as the relay response above.
		return

	case protocol.RunnerMessageType_HoldTasksAck:
		ha := msg.HoldTasksAck()
		if ha == nil {
			slog.Error("RunnerHandler: HoldTasksAck variant is nil", "runnerID", runnerID)
			return
		}
		if h.OnHoldTasksAck != nil {
			// Keyed by identity, not by this connection's id: the ack is
			// answering a request addressed to the runner PROCESS.
			h.OnHoldTasksAck(identityOfConn(h.Registry, runnerID).Hex(), *ha)
		}
		// The ack changes nothing schedulable by itself; the shutdown sequence
		// it unblocks is what writes anything.
		return

	case protocol.RunnerMessageType_DataPlaneFinished:
		df := msg.DataPlaneFinished()
		if df == nil {
			slog.Error("RunnerHandler: DataPlaneFinished variant is nil", "runnerID", runnerID)
			return
		}
		if h.OnDataPlaneFinished != nil {
			h.OnDataPlaneFinished(c.DataPlaneReport(), df.GrantId)
		}
		return

	case protocol.RunnerMessageType_RevokeDataPlaneResponse:
		// Revoke is fire-and-forget; the count is only interesting in a log.
		if rd := msg.RevokeDataPlaneResponse(); rd != nil {
			slog.Debug("RunnerHandler: revoke data plane acknowledged",
				"runnerID", runnerID, "closed", rd.Closed)
		}
		return

	case protocol.RunnerMessageType_RequestChainedRelay:
		rcr := msg.RequestChainedRelay()
		if rcr == nil {
			slog.Error("RunnerHandler: RequestChainedRelay variant is nil", "runnerID", runnerID)
			return
		}
		if h.ChainedRelay == nil {
			slog.Warn("RunnerHandler: RequestChainedRelay arrived but no handler wired",
				"runnerID", runnerID)
			return
		}
		// Off this goroutine: walking a chain waits on every hop (up to its
		// timeout), and the runner may have several requests in flight, one per
		// agent ceremony, each answered by its own slot_id.
		go func(req protocol.RequestChainedRelay) {
			resp := h.ChainedRelay.Handle(context.Background(), conn, req)
			rrResp := &protocol.RunnerRequest{Kind: protocol.RunnerRequestType_ChainedRelayResponse}
			rrResp.SetChainedRelayResponse(resp)
			if err := sendRunnerRequest(conn, rrResp); err != nil {
				slog.Error("RunnerHandler: send ChainedRelayResponse failed", "runner", runnerID, "err", err)
			}
		}(*rcr)
		// RequestChainedRelay does not mutate Registry/Tasks; suppress the
		// trailing OnChange so we don't run a spurious Scheduler.Tick.
		return

	case protocol.RunnerMessageType_RemoteForwardConn:
		rfc := msg.RemoteForwardConn()
		if rfc == nil {
			slog.Error("RunnerHandler: RemoteForwardConn variant is nil", "runnerID", runnerID)
			return
		}
		if h.OnRemoteForwardConn != nil {
			// Run async: handleRemoteForwardConn blocks on WaitForBidirectionalStream
			// for the runner-created data stream, and this dispatch runs on the
			// connection's recv goroutine — blocking it would stall the very
			// stream-frame demux we are waiting on (self-deadlock until timeout).
			go h.OnRemoteForwardConn(conn, c.ForwardReport(), rfc)
		}
		// Does not mutate Registry/Tasks; suppress the trailing OnChange.
		return

	case protocol.RunnerMessageType_ForwardSetupResult:
		br := msg.ForwardSetupResult()
		if br == nil {
			slog.Error("RunnerHandler: ForwardSetupResult variant is nil", "runnerID", runnerID)
			return
		}
		if h.OnForwardSetupResult != nil {
			// Non-blocking (signals a buffered channel); safe to run inline.
			h.OnForwardSetupResult(c.ForwardReport(), br)
		}
		return

	case protocol.RunnerMessageType_ForwardEnded:
		fe := msg.ForwardEnded()
		if fe == nil {
			slog.Error("RunnerHandler: ForwardEnded variant is nil", "runnerID", runnerID)
			return
		}
		if h.OnForwardEnded != nil {
			// Inline: teardown writes one record per stream and blocks on nothing.
			h.OnForwardEnded(c.ForwardReport(), fe)
		}
		return

	case protocol.RunnerMessageType_RunnerConfig:
		rc := msg.RunnerConfig()
		roots := make([]string, len(rc.AllowedRoots))
		for i, ar := range rc.AllowedRoots {
			roots[i] = path.Clean(string(ar.Path)) // as a hello's (runnerEntryFromHello)
		}
		var errText string
		if e := rc.Error(); rc.ErrorPresent() && e != nil {
			errText = string(*e)
		}
		entry, ok := h.Registry.UpdateConfig(runnerID, roots, rc.RootModes, rc.SkillsInjected(), rc.RemoteEdit(), rc.DataRoutes(), rc.DataRoutesKnown(), int(rc.MaxTasks), errText)
		if !ok {
			return
		}
		slog.Info("RunnerHandler: runner sent its roots-file configuration", "runnerID", runnerID,
			"roots", len(roots), "max_tasks", entry.MaxTasks, "file_and_forward_routes", entry.DataRoutes.String(), "error", errText)
		if h.OnRunnerUpdated != nil {
			h.OnRunnerUpdated(entry)
		}

	case protocol.RunnerMessageType_RunnerAgents:
		ra := msg.RunnerAgents()
		var errText string
		if e := ra.Error(); ra.ErrorPresent() && e != nil {
			errText = string(*e)
		}
		names := agentProfileNames(ra.AgentProfiles)
		entry, ok := h.Registry.UpdateAgents(runnerID, string(ra.AgentBin), names, ra.IsolatedState(), errText)
		if !ok {
			return
		}
		slog.Info("RunnerHandler: runner's agents", "runnerID", runnerID, "agents", names, "error", errText)
		if h.OnRunnerUpdated != nil {
			h.OnRunnerUpdated(entry)
		}

	case protocol.RunnerMessageType_HostStats:
		// Kept for the listing only: it changes nothing schedulable, so no
		// OnChange, and no event -- the TUI refreshes its runners view on its
		// own timer and the WebUI polls (an event per reading would be one
		// full snapshot per runner every 30 s in every TUI).
		if hs := msg.HostStats(); hs != nil {
			h.Registry.SetHostStats(runnerID, *hs, now)
		}
		return

	case protocol.RunnerMessageType_HostCpuUsage:
		// Listing-only, like host_stats.
		if u := msg.HostCpuUsage(); u != nil {
			h.Registry.SetHostCPUUsage(runnerID, *u, now)
		}
		return

	case protocol.RunnerMessageType_HostMachine:
		// Listing-only, like host_stats.
		if m := msg.HostMachine(); m != nil {
			h.Registry.SetHostMachine(runnerID, m.Kind)
		}
		return

	case protocol.RunnerMessageType_DirectSocket:
		if m := msg.DirectSocket(); m != nil {
			observer := string(m.Observer)
			if _, _, err := protocol.ParseObserver(observer); observer != "" && err != nil {
				slog.Warn("RunnerHandler: observer refused", "runnerID", runnerID, "err", err)
				observer = ""
			}
			h.Registry.SetDirectSocket(runnerID, observer)
		}
		return

	case protocol.RunnerMessageType_CheckPathsResponse:
		if m := msg.CheckPathsResponse(); m != nil && h.OnCheckPaths != nil {
			h.OnCheckPaths(*m)
		}
		return

	case protocol.RunnerMessageType_UpdateTargets:
		// Listing-only, like host_stats: nothing schedulable changes.
		if ut := msg.UpdateTargets(); ut != nil {
			targets := make([]string, len(ut.Targets))
			for i, t := range ut.Targets {
				targets[i] = string(t.Name)
			}
			h.Registry.SetUpdateTargets(runnerID, targets)
		}
		return

	case protocol.RunnerMessageType_UpdateEnded:
		if ue := msg.UpdateEnded(); ue != nil && h.OnUpdateEnded != nil {
			if entry, ok := h.Registry.Get(runnerID); ok {
				h.OnUpdateEnded(entry, *ue)
			}
		}
		return

	case protocol.RunnerMessageType_RootsEdited:
		if v := msg.RootsEdited(); v != nil && h.OnRootsEdited != nil {
			h.OnRootsEdited(*v)
		}
		return

	case protocol.RunnerMessageType_TaskUsage:
		v := msg.TaskUsage()
		if v == nil {
			slog.Error("RunnerHandler: TaskUsage variant is nil", "runnerID", runnerID)
			return
		}
		taskID := hex.EncodeToString(v.TaskId.Id[:])
		if !c.TaskReport().Covers(taskID) {
			return
		}
		if h.Tasks.SetUsage(taskID, v) && h.OnTaskUsage != nil {
			h.OnTaskUsage(taskID)
		}

	case protocol.RunnerMessageType_MaintenanceTargets:
		// Listing-only, like update_targets.
		if mt := msg.MaintenanceTargets(); mt != nil {
			entries := make([]MaintTarget, len(mt.Entries))
			for i, x := range mt.Entries {
				entries[i] = MaintTarget{Target: string(x.Target.Name), Name: string(x.Op.Name.Name), Restarts: x.Op.Restarts()}
			}
			h.Registry.SetMaintenanceTargets(runnerID, entries)
		}
		return

	case protocol.RunnerMessageType_MaintenanceEnded:
		if me := msg.MaintenanceEnded(); me != nil && h.OnMaintEnded != nil {
			if entry, ok := h.Registry.Get(runnerID); ok {
				h.OnMaintEnded(entry, *me)
			}
		}
		return

	default:
		slog.Error("RunnerHandler: unhandled message kind", "runnerID", runnerID, "kind", msg.Kind)
		return
	}

	if h.OnChange != nil {
		h.OnChange()
	}
}

func agentProfileNames(ps []protocol.AgentProfileName) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = string(p.Name)
	}
	return out
}

// runnerEntryFromHello is the registry entry a runner's hello describes. Its
// own function so a test can see every hello field reach the entry: a field
// dropped here is a runner the server misjudges for as long as it stays up
// (the transcripts bit, for one, decides whether it may be asked at all).
func runnerEntryFromHello(runnerID objproto.ConnectionID, hello protocol.RunnerHello, maxTasks int, now time.Time) *RunnerEntry {
	roots := make([]string, len(hello.AllowedRoots))
	for i, ar := range hello.AllowedRoots {
		// Wire is POSIX '/'-paths; use path.Clean (not filepath.Clean) so a
		// Windows-running server doesn't convert '/' to '\' and break
		// protocol.RootMatches.
		roots[i] = path.Clean(string(ar.Path))
	}
	var build *protocol.RunnerBuild
	if b := hello.Build(); b != nil {
		cp := *b
		build = &cp
	}
	var buildOrder *protocol.BuildOrder
	if o := hello.BuildOrder(); o != nil {
		cp := *o
		buildOrder = &cp
	}
	var rootModes []protocol.TaskWorkMode
	if m := hello.RootModes(); hello.RootModesPresent() && m != nil {
		rootModes = append([]protocol.TaskWorkMode{}, *m...)
	}
	return &RunnerEntry{
		ID:             runnerID,
		RootModes:      rootModes,
		Identity:       hello.RunnerId,
		Hostname:       string(hello.Hostname),
		GOOS:           string(hello.Goos),
		Build:          build,
		BuildOrder:     buildOrder,
		AllowedRoots:   roots,
		MaxTasks:       maxTasks,
		AgentBin:       string(hello.AgentBin),
		AgentProfiles:  agentProfileNames(hello.AgentProfiles),
		SkillsInjected: hello.SkillsInjected(),
		Transcripts:    hello.Transcripts(),
		TranscriptMessages: func() bool {
			f := hello.Features()
			return f != nil && f.TranscriptMessages()
		}(),
		TranscriptTiming: func() bool {
			f := hello.Features()
			return f != nil && f.TranscriptTiming()
		}(),
		TranscriptUsage: func() bool {
			f := hello.Features()
			return f != nil && f.TranscriptUsage()
		}(),
		TranscriptStores: func() bool {
			f := hello.Features()
			return f != nil && f.TranscriptStores()
		}(),
		UsageSamples: func() bool {
			f := hello.Features()
			return f != nil && f.UsageSamples()
		}(),
		RunnerUpdate: func() bool {
			f := hello.Features()
			return f != nil && f.RunnerUpdate()
		}(),
		RunnerMaintenance: func() bool {
			f := hello.Features()
			return f != nil && f.RunnerMaintenance()
		}(),
		EditRoots: func() bool {
			f := hello.Features()
			return f != nil && f.EditRoots()
		}(),
		OneshotSessions:  hello.OneshotSessions(),
		HostLogs:         hello.HostLogs(),
		IsolatedState:    hello.IsolatedState(),
		ActiveTasks:      make(map[string]struct{}),
		ConnectedAt:      now,
		LastTaskActivity: now,
	}
}
