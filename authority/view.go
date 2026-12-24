package authority

import (
	"sort"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Task is the view of one task the reach functions read: who created it and
// the authority it holds. Clients build it from a listing, the server from its
// store, so both answer with the same rules. Creator is "" for a task an
// operator created.
type Task struct {
	ID, Creator                string
	Caps, DelegateCaps         protocol.Capability
	Scope, DelegateScope       Scope
	SpawnDepth, MaxDescendants protocol.SpawnLimit
}

// ReachResult is one task's reach over a listing. Act are the listed tasks it
// acts on, See those it only sees; both are sorted, See never repeats an Act
// id, and each is empty when the matching All is set — an "every task" answer
// is never spelled as the tasks this caller happens to list.
type ReachResult struct {
	ActAll, SeeAll bool
	Act, See       []string
}

// view indexes a listing once for the functions below.
type view struct {
	byID     map[string]Task
	ids      []string
	children map[string][]string
}

func newView(tasks []Task) view {
	v := view{byID: make(map[string]Task, len(tasks)), children: map[string][]string{}}
	for _, t := range tasks {
		v.byID[t.ID] = t
		v.ids = append(v.ids, t.ID)
		if t.Creator != "" {
			v.children[t.Creator] = append(v.children[t.Creator], t.ID)
		}
	}
	sort.Strings(v.ids)
	return v
}

// result lists the listed ids in act and, of the rest, those in see.
func (v view) result(actAll bool, act func(string) bool, seeAll bool, see func(string) bool) ReachResult {
	r := ReachResult{ActAll: actAll, SeeAll: seeAll}
	for _, id := range v.ids {
		switch {
		case actAll:
			// every listed task is acted on; nothing is only seen
		case act(id):
			r.Act = append(r.Act, id)
		case !seeAll && see(id):
			r.See = append(r.See, id)
		}
	}
	return r
}

func inSet(all bool, set map[string]bool) func(string) bool {
	return func(id string) bool { return all || set[id] }
}

// actionReach is the target set of t through bit as the server's gates
// resolve it, ok false when t does not exercise the bit. exec_resize is
// honoured only on an observer attach, which must itself pass exec_view's
// scope (resizeAllowed is checked inside the attach handler), so its reach is
// its own set inside exec_view's.
func actionReach(t Task, bit protocol.Capability, children map[string][]string) (all bool, set map[string]bool, ok bool) {
	exercised := ExercisedBits(t.Caps)
	if exercised&bit == 0 {
		return false, nil, false
	}
	all, set = ActionSet(t.ID, t.Scope, bit, children)
	if bit != protocol.Capability_ExecResize {
		return all, set, true
	}
	if exercised&protocol.Capability_ExecView == 0 {
		return false, nil, false
	}
	vAll, vSet := ActionSet(t.ID, t.Scope, protocol.Capability_ExecView, children)
	switch {
	case all && vAll:
		return true, nil, true
	case all:
		return false, vSet, true
	case vAll:
		return false, set, true
	}
	both := map[string]bool{}
	for x := range set {
		if vSet[x] {
			both[x] = true
		}
	}
	return false, both, true
}

// ReachOf is what the task id reaches over the listing through bit, as the
// server's gates resolve it: through every bit the task exercises
// (ExercisedBits), each under that bit's own scope. bit Capability_None asks
// only what it sees. An id not in the listing reaches nothing.
func ReachOf(tasks []Task, id string, bit protocol.Capability) ReachResult {
	v := newView(tasks)
	t, ok := v.byID[id]
	if !ok {
		return ReachResult{}
	}
	visAll, vis := VisibleSet(id, t.Scope, v.children)
	actAll, act := false, map[string]bool(nil)
	if bit != protocol.Capability_None {
		actAll, act, _ = actionReach(t, bit, v.children)
	}
	return v.result(actAll, inSet(actAll, act), visAll, inSet(visAll, vis))
}

// DelegableOf is what the task id may hand down: Act the ids it may write into
// a child's scope as action ids, See those it may hand down only as view-only
// ids. It is what Granter.ChildScope accepts for a child holding everything the
// task may delegate (Delegable): an id inside the task's OWN reach for
// those bits AND inside its delegation bound read as a scope around it.
// TestDelegableOfAgreesWithChildScope holds the two together.
func DelegableOf(tasks []Task, id string) ReachResult {
	v := newView(tasks)
	t, ok := v.byID[id]
	if !ok {
		return ReachResult{}
	}
	g := NewGranter(id, Grant{Caps: t.Caps, Scope: t.Scope, DelegateCaps: t.DelegateCaps, DelegateScope: t.DelegateScope}, v.children)
	held := ExercisedBits(g.Delegable())

	ceilAct, _ := ActionSet(id, t.DelegateScope, ceilingBit, v.children)
	ceilVis, _ := VisibleSet(id, t.DelegateScope, v.children)
	ownVis, _ := VisibleSet(id, t.Scope, v.children)
	ownAct := true
	for bit := protocol.Capability(1); bit != 0 && bit <= protocol.Capability_All; bit <<= 1 {
		if held&bit != 0 {
			all, _ := ActionSet(id, t.Scope, bit, v.children)
			ownAct = ownAct && all
		}
	}
	return v.result(ceilAct && ceilVis && ownVis && ownAct,
		func(x string) bool { return g.ceil.Reaches(x, ceilingBit) && g.own.Reaches(x, held) },
		ceilVis && ownVis,
		func(x string) bool {
			return g.ceil.Reaches(x, protocol.Capability_None) && g.own.Reaches(x, protocol.Capability_None)
		})
}

// Wider is how a task reaches further than its creator: the exercised bits
// whose target set, or condition, is not inside the creator's for that bit,
// and whether it sees more than the creator sees.
type Wider struct {
	Bits protocol.Capability
	Sees bool
}

// Empty reports that the task is not wider than its creator.
func (w Wider) Empty() bool { return w.Bits == 0 && !w.Sees }

// WiderThanParent compares a task with its creator over the listing. The
// task's own id is left out — a task always acts on itself, whatever its
// creator may do — and visibility is compared too. A global set is inside only
// a global one.
//
// It describes, never accuses: an operator's grant, a creator narrowed after
// the fact and a swap all produce it legitimately. Zero for an
// operator-created task and for one whose creator the listing does not hold,
// which leaves nothing to compare against.
func WiderThanParent(tasks []Task, id string) Wider {
	v := newView(tasks)
	t, ok := v.byID[id]
	if !ok || t.Creator == "" {
		return Wider{}
	}
	p, ok := v.byID[t.Creator]
	if !ok {
		return Wider{}
	}
	exceeds := func(cAll bool, cSet map[string]bool, pAll bool, pSet map[string]bool) bool {
		if pAll {
			return false
		}
		if cAll {
			return true
		}
		for x := range cSet {
			if x != id && !pSet[x] {
				return true
			}
		}
		return false
	}
	var w Wider
	for bit := protocol.Capability(1); bit != 0 && bit <= protocol.Capability_All; bit <<= 1 {
		cAll, cSet, ok := actionReach(t, bit, v.children)
		if !ok {
			continue
		}
		pAll, pSet, _ := actionReach(p, bit, v.children)
		// A condition wider than the creator's reaches objects the creator
		// cannot, over the same targets (grant conditions C5).
		if exceeds(cAll, cSet, pAll, pSet) || !p.Scope.coversCond(bit, t.Scope.CondFor(bit)) {
			w.Bits |= bit
		}
	}
	cAll, cVis := VisibleSet(id, t.Scope, v.children)
	pAll, pVis := VisibleSet(p.ID, p.Scope, v.children)
	w.Sees = exceeds(cAll, cVis, pAll, pVis)
	return w
}

// Via says which part of the holder's scope puts a target in a bit's reach.
type Via string

const (
	ViaGlobal   Via = "global"   // the bit's scope base is global
	ViaParent   Via = "parent"   // subtree base, and the holder created the target
	ViaAncestor Via = "ancestor" // subtree base, and the holder is further up
	ViaID       Via = "id"       // the scope names the target
)

// InfluenceBit is one capability the holder reaches the target through.
type InfluenceBit struct {
	Bit protocol.Capability
	Via Via
}

// Influence is what one task reaches of ONE other task: per exercised bit,
// lowest first, and whether it sees it. Other is the far end: the holder in
// the first list InfluenceOf returns, the target in the second.
type Influence struct {
	Other string
	Bits  []InfluenceBit
	Sees  bool
}

// InfluenceOf is the listing seen from one task: by, the tasks that reach it,
// and on, the tasks it reaches. Both resolve through ReachOf's rules, so
// `b is in on(a)` and `a is in by(b)` are the same statement. The task itself
// is in neither, and a pair with no bit and no visibility is left out. Both
// are nil for an id not in the listing.
func InfluenceOf(tasks []Task, id string) (by, on []Influence) {
	v := newView(tasks)
	self, ok := v.byID[id]
	if !ok {
		return nil, nil
	}
	others := make([]string, 0, len(v.ids))
	for _, x := range v.ids {
		if x == id {
			continue
		}
		others = append(others, x)
		for _, in := range v.influences(v.byID[x], []string{id}) {
			in.Other = x
			by = append(by, in)
		}
	}
	return by, v.influences(self, others)
}

// influences is what holder reaches of each target, Other being the target.
// The sets are resolved
// once per holder, not per target.
func (v view) influences(holder Task, targets []string) []Influence {
	out := make([]Influence, len(targets))
	visAll, vis := VisibleSet(holder.ID, holder.Scope, v.children)
	for i, x := range targets {
		out[i] = Influence{Other: x, Sees: visAll || vis[x]}
	}
	for bit := protocol.Capability(1); bit != 0 && bit <= protocol.Capability_All; bit <<= 1 {
		all, set, ok := actionReach(holder, bit, v.children)
		if !ok {
			continue
		}
		for i, x := range targets {
			if all || set[x] {
				out[i].Bits = append(out[i].Bits, InfluenceBit{Bit: bit, Via: v.via(holder, bit, x)})
			}
		}
	}
	kept := out[:0]
	for _, in := range out {
		if len(in.Bits) > 0 || in.Sees {
			kept = append(kept, in)
		}
	}
	return kept
}

// via names the widest part of the bit's scope that holds target, which the
// caller knows to be in the bit's reach. An id clause naming a descendant adds
// nothing to a subtree base, so the tree is the answer there.
func (v view) via(holder Task, bit protocol.Capability, target string) Via {
	base, _, _ := holder.Scope.ForCap(bit)
	switch base {
	case protocol.ScopeBase_Global:
		return ViaGlobal
	case protocol.ScopeBase_Subtree:
		seen := map[string]bool{}
		for x := v.byID[target].Creator; x != "" && !seen[x]; x = v.byID[x].Creator {
			if x == holder.ID {
				if v.byID[target].Creator == holder.ID {
					return ViaParent
				}
				return ViaAncestor
			}
			seen[x] = true
		}
	}
	return ViaID
}
