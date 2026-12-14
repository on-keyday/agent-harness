package authority

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The tree every delegation test grants over: P created S, S created G, and X
// is unrelated to all three — reachable by P only through its explicit ids.
var (
	delegP = hexID(1)
	delegS = hexID(2)
	delegX = hexID(3)
	delegG = hexID(4)

	delegTree = map[string][]string{delegP: {delegS}, delegS: {delegG}}
)

const (
	fileRead = protocol.Capability_FileRead
	cancel   = protocol.Capability_Cancel
)

// granterP is P holding spawn,file_read,cancel over subtree+ids:X, with the
// given bound.
func granterP(delegateCaps protocol.Capability, ceiling Scope) *Granter {
	return NewGranter(delegP, Grant{
		Caps:          protocol.Capability_Spawn | fileRead | cancel,
		Scope:         Scope{Base: protocol.ScopeBase_Subtree, IDs: []string{delegX}},
		DelegateCaps:  delegateCaps,
		DelegateScope: ceiling,
	}, delegTree)
}

func TestChildCapsTable(t *testing.T) {
	requests := []protocol.Capability{protocol.Capability_None, fileRead, fileRead | cancel, protocol.Capability_All}
	for _, tc := range []struct {
		bound protocol.Capability
		want  []protocol.Capability
	}{
		{protocol.Capability_None, []protocol.Capability{0, 0, 0, 0}},
		{fileRead, []protocol.Capability{0, fileRead, fileRead, fileRead}},
	} {
		g := granterP(tc.bound, Scope{})
		for i, req := range requests {
			if got := g.ChildCaps(req); got != tc.want[i] {
				t.Errorf("bound %s, requested %s: got %s, want %s", CapsLabel(tc.bound), CapsLabel(req), CapsLabel(got), CapsLabel(tc.want[i]))
			}
		}
	}
	var operator *Granter
	if got := operator.ChildCaps(protocol.Capability_All); got != protocol.Capability_All {
		t.Errorf("operator requested all: got %s, want all", CapsLabel(got))
	}
}

// D13: the bound is kept as written and intersected at use, so a bit the
// holder lacks is not delegated, and granting the bit back re-enables it.
func TestChildCapsBoundNamesBitHolderLacks(t *testing.T) {
	held := Grant{Caps: fileRead, DelegateCaps: cancel}
	if got := NewGranter(delegP, held, delegTree).ChildCaps(cancel); got != 0 {
		t.Errorf("holder without cancel delegated %s", CapsLabel(got))
	}
	held.Caps |= cancel
	if got := NewGranter(delegP, held, delegTree).ChildCaps(cancel); got != cancel {
		t.Errorf("holder granted cancel back: got %s, want cancel", CapsLabel(got))
	}
}

func TestChildScopeVisClampedToCeiling(t *testing.T) {
	g := NewGranter(delegP, Grant{
		Caps:  fileRead,
		Scope: Scope{Base: protocol.ScopeBase_Subtree, VisBase: protocol.ScopeBase_Global, VisBasePresent: true},
	}, delegTree)
	got, err := g.ChildScope(Scope{Base: protocol.ScopeBase_Subtree, VisBase: protocol.ScopeBase_Global, VisBasePresent: true}, fileRead)
	if err != nil {
		t.Fatal(err)
	}
	if got.Base != protocol.ScopeBase_Subtree || got.VisBasePresent || got.VisBase != 0 {
		t.Errorf("got %+v, want plain subtree (visibility clamped to the ceiling, canonical encoding)", got)
	}
}

// wantDelegRefused asserts err is the ceiling's refusal naming id in field.
func wantDelegRefused(t *testing.T, what string, err error, id, field string) {
	t.Helper()
	var od *OutOfDelegationError
	if !errors.As(err, &od) || od.ID != id || od.Field != field {
		t.Errorf("%s: err = %v, want OutOfDelegationError{%s, %s}", what, err, id, field)
	}
}

func childScope(t *testing.T, g *Granter, s Scope) error {
	t.Helper()
	_, err := g.ChildScope(s, fileRead)
	return err
}

func TestChildScopeDefaultCeilingIDs(t *testing.T) {
	g := granterP(fileRead, Scope{})
	if err := childScope(t, g, Scope{Base: protocol.ScopeBase_None, IDs: []string{delegP}}); err != nil {
		t.Errorf("ids:<P>: %v", err)
	}
	if err := childScope(t, g, Scope{Base: protocol.ScopeBase_None, IDs: []string{delegS}}); err != nil {
		t.Errorf("ids:<S>: %v", err)
	}
	wantDelegRefused(t, "ids:X", childScope(t, g, Scope{Base: protocol.ScopeBase_None, IDs: []string{delegX}}), delegX, "scope")
}

// D22: a descendants ceiling keeps P's own id out of the action ids it hands
// down, never out of the view-only ones.
func TestChildScopeDescendantsCeiling(t *testing.T) {
	g := granterP(fileRead, Scope{Base: protocol.ScopeBase_Subtree, ExcludeSelf: true})
	wantDelegRefused(t, "ids:<P>", childScope(t, g, Scope{Base: protocol.ScopeBase_None, IDs: []string{delegP}}), delegP, "scope")
	if err := childScope(t, g, Scope{Base: protocol.ScopeBase_None, VisIDs: []string{delegP}}); err != nil {
		t.Errorf("vis-ids:<P>: %v", err)
	}
	if err := childScope(t, g, Scope{Base: protocol.ScopeBase_None, IDs: []string{delegS}}); err != nil {
		t.Errorf("ids:<S>: %v", err)
	}
}

func TestChildBoundNoneCeilingForcesExcludeSelf(t *testing.T) {
	g := granterP(fileRead, Scope{Base: protocol.ScopeBase_None, IDs: []string{delegX}})
	for _, id := range []string{delegP, delegX} {
		if err := childScope(t, g, Scope{Base: protocol.ScopeBase_None, IDs: []string{id}}); err != nil {
			t.Errorf("ids:%s: %v", id[:2], err)
		}
	}
	wantDelegRefused(t, "ids:<S>", childScope(t, g, Scope{Base: protocol.ScopeBase_None, IDs: []string{delegS}}), delegS, "scope")
	_, bound, err := g.ChildBound(0, Scope{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if !bound.ExcludeSelf {
		t.Error("a new child outside a none ceiling's action ids must get exclude_self forced on")
	}
}

func TestChildScopeCeilingIDLists(t *testing.T) {
	ids := func(id string) Scope { return Scope{Base: protocol.ScopeBase_None, IDs: []string{id}} }
	vis := func(id string) Scope { return Scope{Base: protocol.ScopeBase_None, VisIDs: []string{id}} }

	if err := childScope(t, granterP(fileRead, Scope{IDs: []string{delegX}}), ids(delegX)); err != nil {
		t.Errorf("ceiling subtree+ids:X, ids:X: %v", err)
	}
	g := granterP(fileRead, Scope{VisIDs: []string{delegX}})
	if err := childScope(t, g, vis(delegX)); err != nil {
		t.Errorf("ceiling subtree+vis-ids:X, vis-ids:X: %v", err)
	}
	wantDelegRefused(t, "ceiling subtree+vis-ids:X, ids:X", childScope(t, g, ids(delegX)), delegX, "scope")
	if err := childScope(t, granterP(fileRead, Scope{Base: protocol.ScopeBase_Global}), ids(delegX)); err != nil {
		t.Errorf("ceiling global, ids:X: %v", err)
	}
	over := Scope{Base: protocol.ScopeBase_Subtree, Overrides: []ScopeOverride{{Caps: fileRead, Base: protocol.ScopeBase_None, IDs: []string{delegX}}}}
	wantDelegRefused(t, "override ids:X under a subtree ceiling", childScope(t, granterP(fileRead, Scope{}), over), delegX, "scope")
}

// The ceiling's two id sets are Reach over C around P, not a second reading
// of it: with P's own scope global (so only the ceiling can refuse), what the
// ceiling admits is exactly ActionSet ∩ VisibleSet and VisibleSet over C.
func TestCeilingSetsAreReachOverCeiling(t *testing.T) {
	tree := map[string][]string{delegP: {delegS}, delegS: {delegG}, delegX: {hexID(5)}}
	all := []string{delegP, delegS, delegG, delegX, hexID(5)}
	for _, c := range []Scope{
		{},
		{Base: protocol.ScopeBase_Subtree, ExcludeSelf: true},
		{Base: protocol.ScopeBase_None, IDs: []string{delegX}, VisIDs: []string{hexID(5)}},
		{Base: protocol.ScopeBase_Global},
	} {
		g := NewGranter(delegP, Grant{Caps: fileRead, Scope: Scope{Base: protocol.ScopeBase_Global}, DelegateScope: c}, tree)
		actAll, act := ActionSet(delegP, c, fileRead, tree)
		visAll, visible := VisibleSet(delegP, c, tree)
		for _, id := range all {
			wantVis := visAll || visible[id]
			wantAct := wantVis && (actAll || act[id])
			_, errAct := g.ChildScope(Scope{Base: protocol.ScopeBase_None, IDs: []string{id}}, fileRead)
			_, errVis := g.ChildScope(Scope{Base: protocol.ScopeBase_None, VisIDs: []string{id}}, fileRead)
			if (errAct == nil) != wantAct {
				t.Errorf("C=%s id %s: action admitted=%v, want %v", c, id[:2], errAct == nil, wantAct)
			}
			if (errVis == nil) != wantVis {
				t.Errorf("C=%s id %s: view-only admitted=%v, want %v", c, id[:2], errVis == nil, wantVis)
			}
		}
	}
}

func TestChildBoundClampsToGranters(t *testing.T) {
	g := granterP(fileRead, Scope{})
	caps, bound, err := g.ChildBound(fileRead|cancel, Scope{Base: protocol.ScopeBase_Global, VisIDs: []string{delegS}}, "")
	if err != nil {
		t.Fatal(err)
	}
	want := Scope{Base: protocol.ScopeBase_Subtree, VisIDs: []string{delegS}}
	if caps != fileRead || !reflect.DeepEqual(bound, want) {
		t.Errorf("child bound = %s / %+v, want file_read / %+v", CapsLabel(caps), bound, want)
	}

	// A child spawned with the default bound delegates nothing further, even
	// when its own child asks for everything.
	child := NewGranter(delegS, Grant{Caps: g.ChildCaps(protocol.Capability_All)}, delegTree)
	if got := child.ChildCaps(protocol.Capability_All); got != 0 {
		t.Errorf("grandchild of a default-bound child holds %s, want none", CapsLabel(got))
	}
}

func TestChildBoundRefusesOverrides(t *testing.T) {
	_, _, err := granterP(fileRead, Scope{}).ChildBound(0, Scope{Overrides: []ScopeOverride{{Caps: fileRead, Base: protocol.ScopeBase_None}}}, "")
	var inv *InvalidScopeError
	if !errors.As(err, &inv) {
		t.Errorf("err = %v, want InvalidScopeError", err)
	}
}

func TestClampDescendantDropsInsteadOfRefusing(t *testing.T) {
	g := NewGranter(delegP, Grant{
		Caps:         fileRead | cancel,
		Scope:        Scope{Base: protocol.ScopeBase_Subtree, IDs: []string{delegX}},
		DelegateCaps: fileRead,
	}, delegTree)
	d := Grant{
		Caps:          fileRead | cancel,
		Scope:         Scope{Base: protocol.ScopeBase_Subtree, IDs: []string{delegX}},
		DelegateCaps:  fileRead | cancel,
		DelegateScope: Scope{Base: protocol.ScopeBase_Subtree, VisIDs: []string{delegX}},
	}
	got := g.ClampDescendant(d, delegS)
	want := Grant{
		Caps:          fileRead,
		Scope:         Scope{Base: protocol.ScopeBase_Subtree, IDs: []string{}},
		DelegateCaps:  fileRead,
		DelegateScope: Scope{Base: protocol.ScopeBase_Subtree, VisIDs: []string{}},
	}
	if got.Caps != want.Caps || got.DelegateCaps != want.DelegateCaps ||
		len(got.Scope.IDs) != 0 || len(got.DelegateScope.VisIDs) != 0 || got.DelegateScope.ExcludeSelf {
		t.Errorf("ClampDescendant = %+v, want %+v", got, want)
	}
	if out := g.ClampDescendant(d, delegX); !out.DelegateScope.ExcludeSelf {
		t.Error("a descendant outside T's delegable action ids must get exclude_self forced on its bound")
	}
}

func TestDelegationErrorTexts(t *testing.T) {
	id := hexID(10)
	if got, want := (&OutOfDelegationError{ID: id, Field: "scope"}).Error(),
		"scope id "+id+" is outside what you may delegate (see whoami: delegate-scope)"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got, want := (&OutOfDelegationError{ID: id, Field: "delegate-scope"}).Error(),
		"delegate-scope id "+id+" is outside what you may delegate (see whoami: delegate-scope)"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got, want := (&OutOfReachError{ID: id}).Error(), "scope id "+id+" is outside your own scope"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// The two halves of a bound are independent: a refused scope half must not
// change what the caps half computes, or a resume that re-grants only the
// caps writes them from the other half's failed check.
func TestChildBoundCapsSurviveAScopeRefusal(t *testing.T) {
	g := granterP(fileRead|cancel, Scope{})
	caps, _, err := g.ChildBound(cancel, Scope{Base: protocol.ScopeBase_None, IDs: []string{delegX}}, "")
	if err == nil {
		t.Fatal("ids:X under a subtree ceiling was admitted; the fixture no longer refuses")
	}
	if caps != cancel {
		t.Errorf("caps beside a refused scope = %s, want cancel", CapsLabel(caps))
	}
}

// A ceiling whose visibility rank is below its base does not see a new child,
// so the child is not among the action ids it may hand down: exclude_self is
// forced, as it is for an existing child under the same ceiling.
func TestChildBoundForcesExcludeSelfUnderLowVisibility(t *testing.T) {
	for _, base := range []protocol.ScopeBase{protocol.ScopeBase_Subtree, protocol.ScopeBase_Global} {
		g := granterP(fileRead, Scope{Base: base, VisBase: protocol.ScopeBase_None, VisBasePresent: true})
		_, fresh, err := g.ChildBound(0, Scope{}, "")
		if err != nil {
			t.Fatal(err)
		}
		_, existing, _ := g.ChildBound(0, Scope{}, delegS)
		if !fresh.ExcludeSelf || !existing.ExcludeSelf {
			t.Errorf("ceiling %s/none: fresh excl=%v existing excl=%v, want both forced", base, fresh.ExcludeSelf, existing.ExcludeSelf)
		}
	}
}

// A bit the granter cannot write is refused by name, split into "not held" and
// "held but outside its delegate"; nothing is dropped silently. all is every
// bit, so it is refused whenever any bit is missing.
func TestRefuseCapsNamesWhatIsMissing(t *testing.T) {
	held := Grant{Caps: fileRead | cancel, DelegateCaps: fileRead}
	g := NewGranter(delegP, held, delegTree)
	if err := g.RefuseCaps(fileRead); err != nil {
		t.Errorf("a delegable bit was refused: %v", err)
	}
	err := g.RefuseCaps(fileRead | cancel | protocol.Capability_Spawn)
	var ne *CapsNotGrantableError
	if !errors.As(err, &ne) {
		t.Fatalf("err = %v, want *CapsNotGrantableError", err)
	}
	if ne.NotHeld != protocol.Capability_Spawn || ne.NotDelegable != cancel {
		t.Errorf("NotHeld=%v NotDelegable=%v, want spawn / cancel", ne.NotHeld, ne.NotDelegable)
	}
	for _, want := range []string{"spawn not held by you", "cancel outside what you may delegate"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message %q lacks %q", err, want)
		}
	}
	if err := g.RefuseCaps(protocol.Capability_All); err == nil {
		t.Error("all was accepted although bits are missing: it must mean every bit")
	}
	var operator *Granter
	if err := operator.RefuseCaps(protocol.Capability_All); err != nil {
		t.Errorf("the operator was refused: %v", err)
	}
}

func TestRefuseDelegateCapsOnlyChecksTheBound(t *testing.T) {
	g := NewGranter(delegP, Grant{Caps: fileRead, DelegateCaps: fileRead | cancel}, delegTree)
	// A bound may name a bit its writer does not hold, as ChildBound allows.
	if err := g.RefuseDelegateCaps(cancel); err != nil {
		t.Errorf("a bit inside the bound was refused: %v", err)
	}
	err := g.RefuseDelegateCaps(protocol.Capability_Spawn)
	var ne *CapsNotGrantableError
	if !errors.As(err, &ne) || ne.NotDelegable != protocol.Capability_Spawn || ne.NotHeld != 0 || ne.Field != "delegate-caps" {
		t.Errorf("err = %#v, want delegate-caps / spawn not delegable", err)
	}
}

// A scope rank above the granter's delegate-scope is refused by name, like a
// bit outside its delegate (2026-12-15): the action base, a spelled
// visibility rank and each --scope-for rank, every one in one message. A
// rank inside the ceiling, the operator, and the default scope (what an
// omitted --scope sends) pass.
func TestRefuseScopeRanksNamesEveryRank(t *testing.T) {
	global, subtree, none := protocol.ScopeBase_Global, protocol.ScopeBase_Subtree, protocol.ScopeBase_None
	g := granterP(fileRead, Scope{Base: subtree}) // ceiling subtree
	for _, tc := range []struct {
		name string
		req  Scope
		want []string // "" = passes
	}{
		{"inside", Scope{Base: subtree, IDs: []string{delegS}}, nil},
		{"narrower", Scope{Base: none}, nil},
		{"base above, visibility following it named once", Scope{Base: global},
			[]string{"scope refused: action base global above what you may delegate (whoami: delegate-scope=subtree)"}},
		{"visibility spelled above", Scope{Base: subtree, VisBasePresent: true, VisBase: global},
			[]string{"visibility global"}},
		{"both spelled above", Scope{Base: global, VisBasePresent: true, VisBase: global},
			[]string{"action base global; visibility global"}},
		{"override above", Scope{Base: subtree, Overrides: []ScopeOverride{{Caps: fileRead, Base: global}}},
			[]string{"--scope-for file_read=global"}},
		{"override at the ceiling", Scope{Base: none, Overrides: []ScopeOverride{{Caps: fileRead, Base: subtree}}}, nil},
		{"every reason at once", Scope{Base: global, Overrides: []ScopeOverride{{Caps: cancel, Base: global}}},
			[]string{"action base global; --scope-for cancel=global above"}},
	} {
		err := g.RefuseScopeRanks(tc.req)
		if tc.want == nil {
			if err != nil {
				t.Errorf("%s: refused: %v", tc.name, err)
			}
			continue
		}
		var se *ScopeNotGrantableError
		if !errors.As(err, &se) || se.Field != "scope" {
			t.Errorf("%s: err = %v, want a *ScopeNotGrantableError for scope", tc.name, err)
			continue
		}
		for _, w := range tc.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: %q lacks %q", tc.name, err, w)
			}
		}
	}
	// A ceiling below the default (none/subtree: visibility none, action
	// subtree): the default scope is narrowed, as an
	// omitted --caps is none, but a typed scope that names more is refused.
	low := granterP(fileRead, Scope{Base: subtree, VisBasePresent: true, VisBase: none})
	if err := low.RefuseScopeRanks(DefaultScope()); err != nil {
		t.Errorf("the default scope was refused: %v", err)
	}
	if err := low.RefuseScopeRanks(Scope{Base: subtree, IDs: []string{delegS}}); err == nil ||
		!strings.Contains(err.Error(), "visibility subtree above what you may delegate (whoami: delegate-scope=none/subtree)") {
		t.Errorf("a typed subtree under a none/subtree ceiling: %v", err)
	}
	var operator *Granter
	if err := operator.RefuseScopeRanks(Scope{Base: global}); err != nil {
		t.Errorf("the operator was refused: %v", err)
	}
	if err := g.RefuseDelegateScopeRanks(Scope{Base: global}); err == nil || !strings.HasPrefix(err.Error(), "delegate-scope refused: action base global") {
		t.Errorf("--delegate-scope global: %v", err)
	}
}

// RefuseGrant gives every reason, caps and scope alike, in one error, and
// checks only the halves a request writes.
func TestRefuseGrantJoinsEveryReason(t *testing.T) {
	g := granterP(fileRead, Scope{Base: protocol.ScopeBase_Subtree})
	caps, dcaps := cancel, protocol.Capability_Spawn
	scope, dscope := Scope{Base: protocol.ScopeBase_Global}, Scope{Base: protocol.ScopeBase_Global}
	err := g.RefuseGrant(&caps, &dcaps, &scope, &dscope)
	for _, w := range []string{"caps refused: cancel outside", "delegate-caps refused: spawn", "scope refused: action base global",
		"delegate-scope refused: action base global"} {
		if err == nil || !strings.Contains(err.Error(), w) {
			t.Errorf("%v lacks %q", err, w)
		}
	}
	if err := g.RefuseGrant(nil, nil, nil, nil); err != nil {
		t.Errorf("nothing written, yet refused: %v", err)
	}
	ok := fileRead
	if err := g.RefuseGrant(&ok, nil, nil, nil); err != nil {
		t.Errorf("a grantable request was refused: %v", err)
	}
}
