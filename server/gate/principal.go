package gate

import (
	"encoding/hex"
	"errors"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Principal is an identity read against the server's state. It is not a
// snapshot: every method reads Facts when it is called, so a grant rewritten
// while a request waits for its body is seen by the checks after the rewrite,
// as the server's checks always did. Held is the explicit snapshot.
type Principal struct {
	f  Facts
	id Identity
}

// Resolve binds an identity to the server's state. The Router resolves every
// request's caller; a server path that is not a request and needs a principal
// calls this directly, and only the functions listed in callers.go may.
func Resolve(f Facts, id Identity) Principal { return Principal{f: f, id: id} }

// Held is the bits a principal held when Held() was called.
type Held struct{ caps protocol.Capability }

// Has reports whether every bit of want is held.
func (h Held) Has(want protocol.Capability) bool { return h.caps&want == want }

// HasAny reports whether at least one bit of want is held: the clauses whose
// alternatives satisfy the same request (an attach mode, either file bit).
func (h Held) HasAny(want protocol.Capability) bool { return h.caps&want != 0 }

// Narrow is h with only the bits of mask: a caller acting with less than it
// holds. It never adds a bit.
func (h Held) Narrow(mask protocol.Capability) Held { return Held{caps: h.caps & mask} }

// Caps is the raw mask, for grant computation (a child's caps are bounded by
// it) and whoami's display. A check reads Has / HasAny.
func (h Held) Caps() protocol.Capability { return h.caps }

func (p Principal) IsOperator() bool { return p.id.IsOperator() }

// Actor is the task the caller acts as, zero for the operator and for no
// identity: what a write is attributed to, never what decides it.
func (p Principal) Actor() protocol.TaskID { return p.id.Task() }

// Owner is the user the caller belongs to now, zero for the operator's side;
// false when the caller holds nothing, which is not to be read as the
// operator's.
func (p Principal) Owner() (protocol.TaskID, bool) {
	if p.IsOperator() {
		return protocol.TaskID{}, true
	}
	r, ok := p.record()
	return r.Owner, ok
}

// record is the caller's task record when it holds anything now.
func (p Principal) record() (Record, bool) {
	if p.id.kind != identityTask {
		return Record{}, false
	}
	return p.f.LiveRecord(p.id.task, p.id.credKey)
}

// Holds reports whether the caller holds anything now: the operator does; a
// task does while its record is live for the key the connection proved; no
// identity never does.
func (p Principal) Holds() bool {
	if p.IsOperator() {
		return true
	}
	_, ok := p.record()
	return ok
}

// Held is the caller's bits now. The operator is the trusted root and holds
// every bit; a principal that holds nothing holds none.
func (p Principal) Held() Held {
	if p.IsOperator() {
		return Held{caps: protocol.Capability_All}
	}
	if r, ok := p.record(); ok {
		return Held{caps: r.Grant.Caps}
	}
	return Held{caps: protocol.Capability_None}
}

func (p Principal) Has(want protocol.Capability) bool    { return p.Held().Has(want) }
func (p Principal) HasAny(want protocol.Capability) bool { return p.Held().HasAny(want) }

// ConditionedActionSet is the caller's target set for want with want's grant
// condition left unapplied and returned beside it: nil for the operator, for
// the visibility branch (want == Capability_None) and for an unconditioned
// bit. Every caller applies the condition (ActionSetWith, AuthorizeObject) or
// names it (an action's holders).
//
// A principal that holds nothing reaches nothing, itself included — not the
// default scope a missing record once fell back to, which handed a connection
// whose task was pruned its whole former subtree to read (I7).
func (p Principal) ConditionedActionSet(want protocol.Capability, children map[string][]string) (all bool, allowed map[string]bool, cond *authority.Condition) {
	if p.IsOperator() {
		return true, nil, nil
	}
	r, ok := p.record()
	if !ok {
		return false, map[string]bool{}, nil
	}
	self := hex.EncodeToString(p.id.task.Id[:])
	scope := r.Grant.Scope
	if want == protocol.Capability_None {
		all, allowed = authority.VisibleSet(self, scope, children)
		return all, allowed, nil
	}
	all, allowed = authority.ActionSet(self, scope, want, children)
	return all, allowed, scope.CondFor(want)
}

// ActionSetWith is the caller's TARGET set for want over a caller-supplied
// creator index: all=true for the operator and a global base; otherwise self
// (unless excluded) ∪ the scope's ids ∪, for subtree, every descendant.
//
// It does not consult the visibility rank, which widens what may be SEEN;
// folding it in would make it widen what may be DONE. want ==
// Capability_None asks for the visibility set instead.
//
// The index is a parameter for restore, whose targets were already pruned:
// the live index has no edge to them, so restore merges the WAL's creator
// edges in and the same policy decides.
//
// A bit whose override carries a grant condition reaches NOTHING here (grant
// conditions C7): this set does not know which object inside the target is
// reached, so it cannot evaluate the condition. AuthorizeObject is the only
// way past a conditioned bit.
func (p Principal) ActionSetWith(want protocol.Capability, children map[string][]string) (all bool, allowed map[string]bool) {
	all, allowed, cond := p.ConditionedActionSet(want, children)
	if cond != nil {
		return false, map[string]bool{}
	}
	return all, allowed
}

// ActionSet is ActionSetWith over the live creator index.
func (p Principal) ActionSet(want protocol.Capability) (all bool, allowed map[string]bool) {
	return p.ActionSetWith(want, p.f.Children())
}

// InScope reports whether targetHex is in the caller's target set for want,
// ignoring whether the bit is held. It exists so a check can answer the two
// failures differently: a missing bit is permission_denied (it says nothing
// about any task), an out-of-scope target is the kind's own "no such task"
// (anything else about a target the caller cannot see is an existence oracle).
func (p Principal) InScope(want protocol.Capability, targetHex string) bool {
	all, allowed := p.ActionSet(want)
	return all || allowed[targetHex]
}

// Authorize is the bit AND the target in its scope. A false answer covers
// both, so a caller answers it with the kind's "no such task".
func (p Principal) Authorize(want protocol.Capability, targetHex string) bool {
	return p.Has(want) && p.InScope(want, targetHex)
}

// AuthorizeObject is Authorize for a check that knows the object it reaches
// inside the target: the bit's condition, if any, must admit obj. It is the
// only check a conditioned bit passes. A caller that answers "outside the
// condition" differently asks InScopeIgnoringCondition first.
func (p Principal) AuthorizeObject(want protocol.Capability, targetHex string, obj authority.Object) bool {
	if !p.Has(want) {
		return false
	}
	all, allowed, cond := p.ConditionedActionSet(want, p.f.Children())
	return (all || allowed[targetHex]) && cond.Allows(obj)
}

// InScopeIgnoringCondition is InScope with want's condition left unapplied.
// It decides nothing alone: an object-aware check uses it to tell an
// out-of-condition object (named, no oracle: the target is in reach) from an
// out-of-scope target, and still passes AuthorizeObject.
func (p Principal) InScopeIgnoringCondition(want protocol.Capability, targetHex string) bool {
	all, allowed, _ := p.ConditionedActionSet(want, p.f.Children())
	return all || allowed[targetHex]
}

// VisibleSet is what the caller may SEE: the visibility rank, every id its
// grant names, and self even when self is excluded from an action.
func (p Principal) VisibleSet() (all bool, allowed map[string]bool) {
	if p.IsOperator() {
		return true, nil
	}
	return p.ActionSet(protocol.Capability_None)
}

func (p Principal) Visible(taskHex string) bool {
	all, allowed := p.VisibleSet()
	return all || allowed[taskHex]
}

// ListVisible is VisibleSet plus the caller's direct creator, returned
// separately as parentHex: the one task a child needs to know is alive and
// whose id it already reads from whoami. The hop is justified by the creator
// relationship, so it holds under every base, and it must never feed an
// action: the creator holds, by attenuation, a superset of the caller's bits.
// Exactly one hop; "" for the operator, a global visibility rank, a task with
// no creator, and a creator already in the set (then it is a full row).
func (p Principal) ListVisible() (all bool, allowed map[string]bool, parentHex string) {
	all, allowed = p.VisibleSet()
	if all {
		return true, nil, ""
	}
	r, ok := p.record()
	if !ok || r.Creator.Id == ([16]byte{}) {
		return false, allowed, ""
	}
	creator := hex.EncodeToString(r.Creator.Id[:])
	if allowed[creator] {
		return false, allowed, ""
	}
	return false, allowed, creator
}

// Granter is the caller as the task that will write a grant, holding held:
// nil for the operator, which is unbounded in what it grants as in what it
// holds. A principal that holds nothing keeps held's bits but reaches and
// delegates nothing.
func (p Principal) Granter(held Held) *authority.Granter {
	if p.IsOperator() {
		return nil
	}
	g := authority.Grant{Caps: held.caps, Scope: authority.Scope{Base: protocol.ScopeBase_None},
		DelegateScope: authority.Scope{Base: protocol.ScopeBase_None}}
	if r, ok := p.record(); ok {
		g = r.Grant
		g.Caps = held.caps
	}
	var self string
	if p.id.kind == identityTask {
		self = hex.EncodeToString(p.id.task.Id[:])
	}
	return authority.NewGranter(self, g, p.f.Children())
}

// anyResume is a non-zero resume id: which bits a resume needs does not
// depend on which task it names.
var anyResume = protocol.TaskID{Id: [16]byte{1}}

// ResumeTargetAllowed is a resume's target check: some bit the caller holds
// that permits this resume has the target in that bit's OWN scope. Each
// resume bit is a grant the operator writes separately, so narrowing a task
// that holds both takes narrowing both scopes.
//
// It says which tasks, not which agent: a bit's agent_set condition is left
// unapplied, and whoever starts the agent asks RefuseResumeStart (the task
// store does, through the permit). A re-grant or a rename starts none.
func (p Principal) ResumeTargetAllowed(exact bool, targetHex string) bool {
	return len(p.resumeBitsOver(exact, targetHex)) > 0
}

// resumeBitsOver is the held bits that permit this resume and whose own scope
// has the target, conditions left unapplied.
func (p Principal) resumeBitsOver(exact bool, targetHex string) []protocol.Capability {
	var out []protocol.Capability
	bits := authority.ResumeCap(anyResume, exact)
	for b := protocol.Capability(1); b != 0 && b <= bits; b <<= 1 {
		if bits&b != 0 && p.Has(b) && p.InScopeIgnoringCondition(b, targetHex) {
			out = append(out, b)
		}
	}
	return out
}

var errNoStart = errors.New("nothing you hold starts an agent there")

// RefuseResumeStart is why the caller may not resume targetHex running st, nil
// when it may: one bit that permits the resume, reaching the target, must
// admit st by its own condition. With several, the first refusal is told.
func (p Principal) RefuseResumeStart(exact bool, targetHex string, st authority.AgentStart) error {
	refusal := errNoStart
	for i, b := range p.resumeBitsOver(exact, targetHex) {
		_, _, cond := p.ConditionedActionSet(b, p.f.Children())
		err := cond.RefuseStart(st)
		if err == nil {
			return nil
		}
		if i == 0 {
			refusal = err
		}
	}
	return refusal
}

// RefuseCreateStart is why the caller may not create a task running st, nil
// when it may. The task store asks the same of the creator's record when it
// creates; this is for a caller that stores a start for later (a schedule).
func (p Principal) RefuseCreateStart(st authority.AgentStart) error {
	if !p.Has(protocol.Capability_Spawn) {
		return errNoStart
	}
	_, _, cond := p.ConditionedActionSet(protocol.Capability_Spawn, nil)
	return cond.RefuseStart(st)
}

// ControlSeatAllowed is the scope half of an attached open: the opener takes
// the control seat, so the task must be in its exec_control scope, as for an
// attach --control. resumeHex is "" for a fresh open, whose task does not
// exist yet: then the scope must cover a new child.
func (p Principal) ControlSeatAllowed(resumeHex string) bool {
	seat := authority.AttachModeScopeCap(protocol.AttachMode_Control)
	if p.IsOperator() {
		return true
	}
	if resumeHex != "" {
		return p.InScope(seat, resumeHex)
	}
	r, ok := p.record()
	return ok && authority.CoversNewChild(r.Grant.Scope, seat)
}

// ResizeAllowed is whether an observer's resize of targetHex's PTY is honoured:
// the bit, and the target in the bit's OWN scope, so `--scope-for exec_resize`
// narrows it apart from the attach that carries it (I3).
func (p Principal) ResizeAllowed(targetHex string) bool {
	return p.Has(authority.ResizeCap) && p.InScope(authority.ResizeCap, targetHex)
}
