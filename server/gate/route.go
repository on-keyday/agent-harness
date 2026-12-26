package gate

import (
	"encoding/hex"
	"log/slog"
	"sort"
	"strconv"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Conn is what the gate needs of a connection: a way to answer.
type Conn interface {
	SendMessage(b []byte) (int, uint64, error)
}

type targetKind uint8

const (
	targetUnset targetKind = iota
	targetTask
	targetConditioned
	targetVisible
	targetVisibleExisting
	targetLookup
	targetTopic
	targetOwn
	targetListing
	targetInfra
)

// TaskOf reads the task a request names; false when the body is absent.
type TaskOf = func(*protocol.TaskControlRequest) (protocol.TaskID, bool)

// TargetSpec is what a kind's request is about, which decides what the gate
// checks before the handler runs. The four task-bearing specs name a task the
// gate checks; the others name something else and the gate checks only the
// request's clauses.
type TargetSpec struct {
	kind targetKind
	id   TaskOf
}

// TaskTarget: the clauses, then the task in the scope bit's action set — the
// bit authority.ScopeBit picks for the request, else the kind's CentralCap. A
// conditioned bit reaches nothing here.
func TaskTarget(id TaskOf) TargetSpec { return TargetSpec{targetTask, id} }

// ConditionedTarget is TaskTarget with the scope bit's grant condition left
// out: the handler knows the object (a port, an action) and must still pass an
// object-aware check.
func ConditionedTarget(id TaskOf) TargetSpec { return TargetSpec{targetConditioned, id} }

// VisibleTarget: the task in the caller's visible set, then the clauses. For a
// kind that reports what `ls` already shows, so no action scope binds it.
func VisibleTarget(id TaskOf) TargetSpec { return TargetSpec{targetVisible, id} }

// VisibleExistingTarget is VisibleTarget for a kind that also refuses a task
// the store does not hold (an id a grant names may outlive its task).
func VisibleExistingTarget(id TaskOf) TargetSpec { return TargetSpec{targetVisibleExisting, id} }

// Lookup: the handler resolves its target (a forward, an exec, a schedule)
// and checks it through the Call.
func Lookup() TargetSpec { return TargetSpec{kind: targetLookup} }

// Topic: a board topic; reach is the board's.
func Topic() TargetSpec { return TargetSpec{kind: targetTopic} }

// Own: the caller's own row or identity.
func Own() TargetSpec { return TargetSpec{kind: targetOwn} }

// Listing: a listing the handler filters through the caller's sets.
func Listing() TargetSpec { return TargetSpec{kind: targetListing} }

// Infra: a runner, key, dial record, action or host log; bounded by its bit.
func Infra() TargetSpec { return TargetSpec{kind: targetInfra} }

func (s TargetSpec) bearsTask() bool { return s.kind >= targetTask && s.kind <= targetVisibleExisting }

// TaskOf is the task the spec reads from req; false for a spec that names no
// task, or an absent body.
func (s TargetSpec) TaskOf(req *protocol.TaskControlRequest) (protocol.TaskID, bool) {
	if !s.bearsTask() || s.id == nil {
		return protocol.TaskID{}, false
	}
	return s.id(req)
}

// Route is one kind's entry in the router.
type Route[C Conn] struct {
	Target TargetSpec
	// OutOfReach is the kind's own "no such …" answer, for a target the
	// caller may not reach and for a clause whose refusal names no bit. The
	// gate sets its RequestId.
	OutOfReach func(*protocol.TaskControlRequest) protocol.TaskControlResponse
	// Deferred are the clauses the handler checks itself, where it checked
	// them before the gate existed: between lookups, answered with the kind's
	// own status. The gate checks every other clause first.
	Deferred []authority.ClauseID
	Handle   func(*Call[C])
}

// Router authorizes each TaskControl request before its kind's handler.
type Router[C Conn] struct {
	f       Facts
	routes  map[protocol.TaskControlKind]Route[C]
	discard func(C, *protocol.TaskControlRequest, func())
	denied  func(C, Identity, protocol.TaskControlKind, protocol.Capability) protocol.Capability
}

// OnDenied sets what the router calls with each permission_denied it sends:
// the connection, who was refused, the kind, and the failing clause's weakest bit
// (authority.Clause.Least) -- the caps-request record
// (docs/superpowers/specs/2026-12-10-caps-request-design.md, D2/D3). It
// answers the bit it recorded as pending, 0 for none, which the answer
// carries as recorded_cap (D14).
func (r *Router[C]) OnDenied(f func(C, Identity, protocol.TaskControlKind, protocol.Capability) protocol.Capability) {
	r.denied = f
}

// NewRouter checks every route against what its kind can need, and panics on
// one that could answer wrongly: no handler or target; a task-bearing target
// or a clause whose refusal names no bit (Report 0) without an OutOfReach; a
// deferred clause the kind never needs; a retired kind.
//
// discard cancels a refused request's payload streams, which would otherwise
// sit in the receive buffer until the connection ends, and then runs done
// (when non-nil). The streams' frames arrive on the loop Serve runs on, so a
// request that names one is discarded, and done run, off that loop.
func NewRouter[C Conn](f Facts, routes map[protocol.TaskControlKind]Route[C], discard func(C, *protocol.TaskControlRequest, func())) *Router[C] {
	for kind, rt := range routes {
		bad := func(why string) { panic("gate: route " + kind.String() + ": " + why) }
		switch {
		case rt.Handle == nil:
			bad("nil Handle")
		case rt.Target.kind == targetUnset:
			bad("no Target")
		case rt.Target.bearsTask() && rt.Target.id == nil:
			bad("task-bearing Target with no id function")
		case rt.Target.bearsTask() && rt.OutOfReach == nil:
			bad("task-bearing Target with no OutOfReach")
		}
		deferred := map[authority.ClauseID]bool{}
		for _, id := range rt.Deferred {
			deferred[id] = false
		}
		for _, v := range authority.Variants(kind) {
			need := authority.RequestNeed(v)
			if need.Class == authority.NeedRetired {
				bad("the kind is retired")
			}
			for _, cl := range need.Clauses {
				if _, d := deferred[cl.ID]; d {
					deferred[cl.ID] = true
				} else if cl.Report == 0 && rt.OutOfReach == nil {
					bad("a clause refused without naming a bit needs OutOfReach")
				}
			}
		}
		for id, seen := range deferred {
			if !seen {
				bad("deferred clause " + strconv.Itoa(int(id)) + " is never needed")
			}
		}
	}
	return &Router[C]{f: f, routes: routes, discard: discard}
}

// Kinds lists the routed kinds, for the server's completeness test.
func (r *Router[C]) Kinds() []protocol.TaskControlKind {
	out := make([]protocol.TaskControlKind, 0, len(r.routes))
	for k := range r.routes {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// Serve authorizes req from a connection that authenticated as id and, if
// nothing refuses it, runs its kind's handler. A refusal sends one answer and
// discards the request's payload streams. In order:
//
//  1. a visible target must be visible (and, for VisibleExistingTarget, exist),
//     before any bit is asked about it: a missing-bit answer about a task the
//     caller cannot see would say the task exists;
//  2. every clause the route does not defer must be held — permission_denied
//     naming its Report, or the kind's OutOfReach when Report is 0;
//  3. a task or conditioned target must be in the scope bit's action set.
func (r *Router[C]) Serve(conn C, id Identity, req *protocol.TaskControlRequest) {
	kind := req.Header.Kind
	rt, ok := r.routes[kind]
	if !ok {
		slog.Error("TaskHandler: unhandled kind", "kind", kind)
		return
	}
	p := Resolve(r.f, id)
	call := &Call[C]{Principal: p, conn: conn, req: req}
	// readTarget is false when the body is absent, which DecodeExact cannot
	// produce: the generated accessor returns the arm the decoder stored for
	// this kind. Logged and unanswered, as the kinds' own nil checks were.
	readTarget := func() bool {
		tid, ok := rt.Target.id(req)
		if !ok {
			slog.Error("TaskHandler: variant is nil", "kind", kind)
			return false
		}
		call.target, call.hasTarget = hex.EncodeToString(tid.Id[:]), true
		return true
	}
	// An out-of-reach answer is sent once the body is discarded, as the exec
	// open answered before the gate; a denial is sent at once, as the central
	// gate sent it.
	outOfReach := func() {
		resp := rt.OutOfReach(req)
		resp.RequestId = req.Header.RequestId
		out := resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})
		r.discard(conn, req, func() { conn.SendMessage(out) }) //nolint:errcheck
	}

	switch rt.Target.kind {
	case targetVisible, targetVisibleExisting:
		if !readTarget() {
			return
		}
		if (rt.Target.kind == targetVisibleExisting && !r.f.TaskExists(call.target)) || !p.Visible(call.target) {
			outOfReach()
			return
		}
	}

	deferred := map[authority.ClauseID]bool{}
	for _, d := range rt.Deferred {
		deferred[d] = true
	}
	for _, cl := range authority.RequestNeed(req).Clauses {
		if deferred[cl.ID] || p.HasAny(cl.AnyOf) {
			continue
		}
		if cl.Report == 0 {
			outOfReach()
			return
		}
		slog.Warn("capability denied", "kind", kind, "required_cap", cl.Report)
		var recorded protocol.Capability
		if r.denied != nil {
			recorded = r.denied(conn, id, kind, cl.Least())
		}
		conn.SendMessage(EncodeDenied(kind, req.Header.RequestId, cl.Report, recorded)) //nolint:errcheck
		r.discard(conn, req, nil)
		return
	}

	switch rt.Target.kind {
	case targetTask, targetConditioned:
		if !readTarget() {
			return
		}
		bit, ok := authority.ScopeBit(req, p.Held().Caps())
		if !ok {
			bit, ok = authority.CentralCap(kind)
		}
		if !ok {
			slog.Error("gate: no scope bit for a task target", "kind", kind)
			outOfReach()
			return
		}
		in := p.InScope(bit, call.target)
		if rt.Target.kind == targetConditioned {
			in = p.InScopeIgnoringCondition(bit, call.target)
		}
		if !in {
			outOfReach()
			return
		}
	}
	rt.Handle(call)
}

// EncodeDenied is a permission_denied answer to kind naming report, and the
// bit the refusal put on the caller's caps-request list (0 = none).
func EncodeDenied(kind protocol.TaskControlKind, requestID uint32, report, recorded protocol.Capability) []byte {
	resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_PermissionDenied, RequestId: requestID}
	resp.SetPermissionDenied(protocol.PermissionDeniedResponse{RequestedKind: kind, RequiredCap: report, RecordedCap: recorded})
	return resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})
}
