package gate

import (
	"encoding/hex"
	"log/slog"
	"sort"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// Runner messages (spec §5.7, D9; authz gate P4 Task 5). Each message kind
// declares what it is about; the RunnerRouter drops, with one WARN, a message
// whose sender is not the runner Facts says owns that, and hands the handler
// the ownership it checked as a report value the effect takes.

// AnswerKind names which of the server's questions an answer is to.
type AnswerKind uint8

const (
	answerUnset AnswerKind = iota
	// AnswerTelemetry: a telemetry question, matched by request id and the
	// connection it was put on.
	AnswerTelemetry
	// AnswerEstablishRelay: a relay setup, matched by the connection it was
	// sent on and the slot_id the answer names (the request id here).
	AnswerEstablishRelay
	// AnswerAuthorizeDataPlane: a data-plane grant push, matched the same way.
	AnswerAuthorizeDataPlane
	// AnswerRootsEdit: an edit of the runner's roots file, matched by request
	// id and the connection it was put on.
	AnswerRootsEdit
	// AnswerCheckPaths: a check_paths, matched as AnswerRootsEdit.
	AnswerCheckPaths
)

type ownedKind uint8

const (
	ownedUnset ownedKind = iota // the message names nothing it can be checked against
	ownedTask
	ownedRanTask
	ownedForward
	ownedExec
	ownedDataPlane
	ownedAnswer
	ownedSelf
	ownedDead
)

// Owned is what a runner message is about.
type Owned struct {
	kind      ownedKind
	task      protocol.TaskID
	id        uint64
	grant     [16]byte
	answer    AnswerKind
	requestID uint32
}

// OwnedTask: a report about a task, accepted only from the connection of the
// runner the task is assigned to (Registry ownership).
func OwnedTask(id protocol.TaskID) Owned { return Owned{kind: ownedTask, task: id} }

// OwnedRanTask: a report about a task that may have ended, accepted from the
// runner that ran it last as well: ownership (OwnedTask) ends with the run.
func OwnedRanTask(id protocol.TaskID) Owned { return Owned{kind: ownedRanTask, task: id} }

// OwnedForward: about a forward, accepted only from the runner connection
// holding its runner-side state.
func OwnedForward(id uint64) Owned { return Owned{kind: ownedForward, id: id} }

// OwnedExec: about an exec, accepted only from the current connection of the
// runner it was assigned to.
func OwnedExec(id uint64) Owned { return Owned{kind: ownedExec, id: id} }

// OwnedDataPlane: about a data-plane grant, accepted only from the runner
// connection the grant was issued on.
func OwnedDataPlane(grant [16]byte) Owned { return Owned{kind: ownedDataPlane, grant: grant} }

// AnswersRequest: an answer, accepted only from the connection the question
// was put on.
func AnswersRequest(kind AnswerKind, requestID uint32) Owned {
	return Owned{kind: ownedAnswer, answer: kind, requestID: requestID}
}

// Self: about the sender alone (its hello, a hold ack keyed by its own
// identity, a relay it asks for).
func Self() Owned { return Owned{kind: ownedSelf} }

// Dead: a reserved ordinal nothing sends; dropped.
func Dead() Owned { return Owned{kind: ownedDead} }

// RunnerConn is what the router needs of a runner connection.
type RunnerConn interface {
	ConnectionID() objproto.ConnectionID
}

// RunnerTaskReport: the sender owns the task its report names, or ran it last
// (OwnedRanTask).
type RunnerTaskReport struct {
	task string
	ok   bool
}

func (r RunnerTaskReport) Covers(taskHex string) bool { return r.ok && taskHex == r.task }

// RunnerDataPlaneReport: the grant was issued on the sender's connection.
type RunnerDataPlaneReport struct {
	grant [16]byte
	ok    bool
}

func (r RunnerDataPlaneReport) Covers(grant [16]byte) bool { return r.ok && grant == r.grant }

// RunnerCall is one runner message the RunnerRouter admitted.
type RunnerCall[C RunnerConn] struct {
	conn    C
	msg     *protocol.RunnerMessage
	task    RunnerTaskReport
	forward RunnerForwardReport
	exec    RunnerExecReport
	grant   RunnerDataPlaneReport
}

func (c *RunnerCall[C]) Conn() C                                { return c.conn }
func (c *RunnerCall[C]) Msg() *protocol.RunnerMessage           { return c.msg }
func (c *RunnerCall[C]) TaskReport() RunnerTaskReport           { return c.task }
func (c *RunnerCall[C]) ForwardReport() RunnerForwardReport     { return c.forward }
func (c *RunnerCall[C]) ExecReport() RunnerExecReport           { return c.exec }
func (c *RunnerCall[C]) DataPlaneReport() RunnerDataPlaneReport { return c.grant }

// RunnerRoute is one message kind: what it is about, and its handler.
type RunnerRoute[C RunnerConn] struct {
	Names  func(*protocol.RunnerMessage) Owned
	Handle func(*RunnerCall[C])
}

type RunnerRouter[C RunnerConn] struct {
	f      Facts
	routes map[protocol.RunnerMessageType]RunnerRoute[C]
}

// NewRunnerRouter panics on a route with no Names or no Handle.
func NewRunnerRouter[C RunnerConn](f Facts, routes map[protocol.RunnerMessageType]RunnerRoute[C]) *RunnerRouter[C] {
	for k, rt := range routes {
		if rt.Names == nil || rt.Handle == nil {
			panic("gate: runner route for " + k.String() + " has no Names or no Handle")
		}
	}
	return &RunnerRouter[C]{f: f, routes: routes}
}

// Kinds lists the routed kinds, for the server's completeness test (G5).
func (r *RunnerRouter[C]) Kinds() []protocol.RunnerMessageType {
	out := make([]protocol.RunnerMessageType, 0, len(r.routes))
	for k := range r.routes {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// Serve runs msg's handler if its sender owns what it names.
func (r *RunnerRouter[C]) Serve(conn C, msg *protocol.RunnerMessage) {
	rt, ok := r.routes[msg.Kind]
	if !ok {
		slog.Error("RunnerHandler: unhandled message kind", "runnerID", conn.ConnectionID(), "kind", msg.Kind)
		return
	}
	cid := conn.ConnectionID()
	o := rt.Names(msg)
	call := &RunnerCall[C]{conn: conn, msg: msg}
	drop := func(what string) {
		slog.Warn("runner message from a connection that does not own what it names; dropped",
			"kind", msg.Kind, "runner", cid, "names", what)
	}
	switch o.kind {
	case ownedUnset:
		slog.Error("RunnerHandler: variant is nil", "runnerID", cid, "kind", msg.Kind)
		return
	case ownedDead:
		slog.Error("RunnerHandler: unhandled message kind", "runnerID", cid, "kind", msg.Kind)
		return
	case ownedSelf:
	case ownedTask:
		taskHex := hex.EncodeToString(o.task.Id[:])
		if !r.f.RunnerOwnsTask(cid, taskHex) {
			drop("task " + taskHex)
			return
		}
		call.task = RunnerTaskReport{task: taskHex, ok: true}
	case ownedRanTask:
		taskHex := hex.EncodeToString(o.task.Id[:])
		if last, ok := r.f.LastRunner(taskHex); !ok || !r.f.RunnerCurrentFor(cid, last) {
			drop("task " + taskHex)
			return
		}
		call.task = RunnerTaskReport{task: taskHex, ok: true}
	case ownedForward:
		rep, ok := OnRunnerForward(r.f, cid, o.id)
		if !ok {
			drop("a forward")
			return
		}
		call.forward = rep
	case ownedExec:
		rep, ok := OnRunnerExec(r.f, cid, o.id)
		if !ok {
			drop("an exec")
			return
		}
		call.exec = rep
	case ownedDataPlane:
		if on, ok := r.f.DataPlaneGrantRunner(o.grant); !ok || on != cid {
			drop("a data-plane grant")
			return
		}
		call.grant = RunnerDataPlaneReport{grant: o.grant, ok: true}
	case ownedAnswer:
		if !AcceptAnswer(r.f, cid, o.answer, o.requestID) {
			drop("an answer")
			return
		}
	}
	rt.Handle(call)
}

// AcceptAnswer reports whether an answer of kind to requestID is awaited from
// cid: the connection the question was put on (spec §5.7, telemetry).
func AcceptAnswer(f Facts, cid objproto.ConnectionID, kind AnswerKind, requestID uint32) bool {
	return kind != answerUnset && f.AwaitsAnswer(cid, kind, requestID)
}

// Test constructors for the runner reports, for a test that calls an effect
// as setup without a runner message. The server's guard test (G4) refuses a
// call to any of them from a non-test server file.

func TestRunnerForwardReport(cid objproto.ConnectionID, id uint64) RunnerForwardReport {
	return RunnerForwardReport{cid: cid.String(), id: id, ok: true}
}

func TestRunnerDataPlaneReport(grant [16]byte) RunnerDataPlaneReport {
	return RunnerDataPlaneReport{grant: grant, ok: true}
}
