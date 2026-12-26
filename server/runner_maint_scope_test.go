package server

import (
	"crypto/ed25519"
	"encoding/hex"
	"reflect"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// runner_maint: its reach by scope and by a runner_op_set condition
// (docs/superpowers/specs/2026-12-22-runner-maint-bit-design.md).

// maintainer is a task principal holding caps with scope.
func maintainer(t *testing.T, h *TaskHandler, caps protocol.Capability, scope authority.Scope) *fakeConn {
	t.Helper()
	id := h.Tasks.Create("r", "maint", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: caps, Scope: scope}, "")
	conn := keyVerbConn(h)
	h.recordIdentity(conn.ConnectionID(), h.connGenOf(conn.ConnectionID()), gate.TaskIdentity(hexToTaskID(t, id), [32]byte{}))
	return conn
}

type opsOn struct {
	key ed25519.PublicKey // nil = any runner
	ops []string
}

// runnerOpsScope is a runner_maint override of base with a condition of pairs.
func runnerOpsScope(t *testing.T, base protocol.ScopeBase, pairs ...opsOn) authority.Scope {
	t.Helper()
	var in []authority.RunnerOps
	for _, p := range pairs {
		name := authority.AnyRunner
		if p.key != nil {
			name = authority.RunnerKeyName(p.key)
		}
		in = append(in, authority.RunnerOps{Runner: name, Ops: p.ops})
	}
	c, err := authority.NewRunnerOpCondition(in)
	if err != nil {
		t.Fatal(err)
	}
	return authority.Scope{Base: protocol.ScopeBase_None, Overrides: []authority.ScopeOverride{{
		Caps: protocol.Capability_RunnerMaint, Base: base, Cond: c}}}
}

const maintBit = protocol.Capability_RunnerMaint

func TestMaintNeedsRunnerMaint(t *testing.T) {
	for _, kind := range []protocol.TaskControlKind{protocol.TaskControlKind_RunnerMaint, protocol.TaskControlKind_RunnerUpdate} {
		if got := requiredCapOf(kind); got != maintBit {
			t.Errorf("%v gated on %v, want runner_maint", kind, got)
		}
	}
	f := newUpdateFixture(t)
	lab := f.add(t, "ws:127.0.0.1:9900-1", "lab", f.newKey(t, "lab"), nil)
	f.addMaint(t, "ws:127.0.0.1:9901-1", "gmk", f.newKey(t, "gmk"), labOps)
	conn := maintainer(t, f.h, protocol.Capability_RunnerEnroll, authority.Scope{Base: protocol.ScopeBase_Global})
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RunnerMaint, RequestId: 9}}
	r := protocol.RunnerMaintRequest{}
	r.SetPrefix([]byte(lab.Identity.Hex()))
	r.Name.SetName([]byte("helpers"))
	req.SetRunnerMaint(r)
	f.h.Handle(conn, encodeTaskControlRequest(t, req))
	if resp := lastTaskControlResponse(t, conn); resp.RunnerMaint() != nil {
		t.Fatalf("runner_enroll alone ran an operation: %v", resp.RunnerMaint().Status)
	}
}

func TestMaintReachByScopeAndCondition(t *testing.T) {
	f := newUpdateFixture(t)
	mine, other := boundTarget(t, f.h), boundTarget(t, f.h)
	unbound := f.newKey(t, "lab")
	bound, _, _ := ed25519.GenerateKey(nil)
	if _, err := f.keys.Enroll(RunnerKeyRecord{Key: bound, Label: "own", Bound: []protocol.TaskID{mine}}); err != nil {
		t.Fatal(err)
	}
	upKey := f.newKey(t, "gmk")
	lab := f.add(t, "ws:127.0.0.1:9910-1", "lab", unbound, nil)
	own := f.add(t, "ws:127.0.0.1:9911-1", "own", bound, nil)
	f.n.reg.mu.Lock()
	f.n.reg.runners[own.ID].Bound = map[string]struct{}{hex.EncodeToString(mine.Id[:]): {}}
	f.n.reg.mu.Unlock()
	f.addMaint(t, "ws:127.0.0.1:9912-1", "gmk", upKey, append([]MaintTarget{
		{Target: "own", Name: "update", Restarts: true}, {Target: "own", Name: "helpers"}}, labOps...))

	const (
		offer   = protocol.MaintStatus_UnknownOperation // an empty name: the offer alone, nothing starts
		unknown = protocol.MaintStatus_NotFound
		outside = protocol.MaintStatus_OutsideCondition
	)
	type want struct {
		lab, own protocol.MaintStatus
		offers   []string // on lab
	}
	both := []string{"helpers", "update"}
	for _, tc := range []struct {
		name  string
		scope authority.Scope
		op    string
		want  want
	}{
		{"global", authority.Scope{Base: protocol.ScopeBase_Global}, "", want{offer, offer, both}},
		{"a scope over the bound task", idsScope(mine), "", want{unknown, offer, nil}},
		{"a scope over another task", idsScope(other), "", want{unknown, unknown, nil}},
		{"named, no scope", runnerOpsScope(t, protocol.ScopeBase_None, opsOn{unbound, []string{"update"}}), "", want{offer, unknown, []string{"update"}}},
		{"named, another operation", runnerOpsScope(t, protocol.ScopeBase_None, opsOn{unbound, []string{"update"}}), "helpers", want{outside, unknown, []string{"update"}}},
		{"a bound key named", runnerOpsScope(t, protocol.ScopeBase_None, opsOn{bound, []string{"*"}}), "", want{unknown, offer, nil}},
		{"any runner, no scope", runnerOpsScope(t, protocol.ScopeBase_None, opsOn{nil, []string{"*"}}), "", want{unknown, unknown, nil}},
		{"any runner, global", runnerOpsScope(t, protocol.ScopeBase_Global, opsOn{nil, []string{"helpers"}}), "update", want{outside, outside, []string{"helpers"}}},
		{"an unreadable condition", authority.Scope{Base: protocol.ScopeBase_Global, Overrides: []authority.ScopeOverride{{
			Caps: maintBit, Base: protocol.ScopeBase_Global, Cond: &authority.Condition{}}}}, "", want{unknown, unknown, nil}},
	} {
		conn := maintainer(t, f.h, maintBit, tc.scope)
		st, body := f.maintAs(t, conn, lab.Identity.Hex(), tc.op, false)
		if st != tc.want.lab {
			t.Errorf("%s: lab %v, want %v", tc.name, st, tc.want.lab)
		}
		if tc.want.offers != nil && (body == nil || !reflect.DeepEqual(offeredNames(body.Offered), tc.want.offers)) {
			t.Errorf("%s: offers %+v, want %q", tc.name, body, tc.want.offers)
		}
		if st, _ := f.maintAs(t, conn, own.Identity.Hex(), tc.op, false); st != tc.want.own {
			t.Errorf("%s: own %v, want %v", tc.name, st, tc.want.own)
		}
	}
}

// A holder limited to the target neither reaches the updater nor sees the
// tasks: the operation still finds the one and is held by the other.
func TestMaintAnswersHonestlyOutsideTheCallersView(t *testing.T) {
	f := newUpdateFixture(t)
	key := f.newKey(t, "lab")
	hidden := boundTarget(t, f.h)
	hid := hex.EncodeToString(hidden.Id[:])
	lab := f.add(t, "ws:127.0.0.1:9920-1", "lab", key, nil)
	f.add(t, "ws:127.0.0.1:9921-1", "lab2", key, nil, hid) // another slot of the machine
	up := f.addMaint(t, "ws:127.0.0.1:9922-1", "gmk", f.newKey(t, "gmk"), labOps)
	scope := runnerOpsScope(t, protocol.ScopeBase_None, opsOn{key, []string{"*"}})

	conn := maintainer(t, f.h, maintBit, scope)
	st, body := f.maintAs(t, conn, lab.Identity.Hex(), "update", false)
	if st != protocol.MaintStatus_InUse || body.HiddenTasks != 1 || len(body.Tasks) != 0 || len(body.Updaters) != 0 {
		t.Fatalf("a task out of view: %v %+v", st, body)
	}
	if got := runMaintSentTo(up.Conn); len(got) != 0 {
		t.Fatalf("a refused update was sent: %q", got)
	}
	// runner_view names the updater; seeing the task names it.
	scope.Overrides = append(scope.Overrides, authority.ScopeOverride{Caps: protocol.Capability_Cancel})
	scope.VisBase, scope.VisBasePresent = protocol.ScopeBase_Global, true
	conn = maintainer(t, f.h, maintBit|protocol.Capability_RunnerView, scope)
	st, body = f.maintAs(t, conn, lab.Identity.Hex(), "update", false)
	if st != protocol.MaintStatus_InUse || body.HiddenTasks != 0 || len(body.Tasks) != 1 || len(body.Updaters) != 1 {
		t.Fatalf("a task in view: %v %+v", st, body)
	}
	if st, _ := f.maintAs(t, conn, lab.Identity.Hex(), "update", true); st != protocol.MaintStatus_Started {
		t.Fatalf("forced: %v", st)
	}
	if got := runMaintSentTo(up.Conn); !reflect.DeepEqual(got, [][2]string{{"lab", "update"}}) {
		t.Fatalf("sent %q", got)
	}
}

func TestRunnerNamerResolvesOnlyWhatTheCallerMayName(t *testing.T) {
	f := newUpdateFixture(t)
	lab, gate1 := f.newKey(t, "lab"), f.newKey(t, "gate:1")
	labHex := hex.EncodeToString(lab)
	twin1, twin2 := f.newKey(t, "twin"), f.newKey(t, "twin")
	_, _ = twin1, twin2
	f.newKey(t, labHex[:8]) // a label that reads like lab's prefix
	namer := func(caps protocol.Capability, s authority.Scope) authority.RunnerNamer {
		conn := maintainer(t, f.h, caps, s)
		return f.h.runnerNamer(pOf(f.h, conn.ConnectionID()))
	}
	all := namer(maintBit, authority.Scope{Base: protocol.ScopeBase_Global})
	for text, want := range map[string]ed25519.PublicKey{"lab": lab, labHex[:12]: lab, strings.ToUpper(labHex[:12]): lab, "gate:1": gate1} {
		if got, err := all(protocol.ConditionKind_RunnerOpSet, text); err != nil || !want.Equal(ed25519.PublicKey(got)) {
			t.Errorf("%q = %x, %v", text, got, err)
		}
	}
	for _, text := range []string{"twin", labHex[:8], labHex[:7], "nobody"} {
		if got, err := all(protocol.ConditionKind_RunnerOpSet, text); err == nil {
			t.Errorf("%q resolved to %x", text, got)
		}
	}
	only := namer(maintBit, runnerOpsScope(t, protocol.ScopeBase_None, opsOn{lab, []string{"update"}}))
	if got, err := only(protocol.ConditionKind_RunnerOpSet, "lab"); err != nil || !lab.Equal(ed25519.PublicKey(got)) {
		t.Errorf("its own runner: %x, %v", got, err)
	}
	_, errThere := only(protocol.ConditionKind_RunnerOpSet, "gate:1")
	_, errNot := only(protocol.ConditionKind_RunnerOpSet, "gate:2")
	if errThere == nil || errNot == nil || strings.Replace(errThere.Error(), "gate:1", "gate:2", 1) != errNot.Error() {
		t.Errorf("an enrolled label out of reach answers apart from an unknown one: %v / %v", errThere, errNot)
	}
	if _, err := namer(protocol.Capability_Spawn, authority.Scope{Base: protocol.ScopeBase_Global})(protocol.ConditionKind_RunnerOpSet, "lab"); err == nil {
		t.Error("a caller without runner_maint resolved a label")
	}
}

func TestRunnerOpConditionSurvivesTheWAL(t *testing.T) {
	key, _, _ := ed25519.GenerateKey(nil)
	c := runnerOpsScope(t, protocol.ScopeBase_None, opsOn{key, []string{"update"}}, opsOn{nil, []string{"*"}}).Overrides[0].Cond
	w := conditionToWAL(c)
	if back := conditionFromWAL(w); back == nil || back.Spec() != c.Spec() {
		t.Fatalf("back = %v, want %s", back, c.Spec())
	}
	// A record naming a runner by anything but its key reaches nothing.
	w.Runners[1].Runner = "lab"
	if back := conditionFromWAL(w); back == nil || back.Kind != 0 {
		t.Fatalf("a label in the log was read as %v", back)
	}
}

// Adding runner_maint to a task whose scope is kept refuses when the granter
// holds the bit under a condition that scope does not carry (spec §4): the
// caps half of caps set, of a re-granting resume and of an approval are all
// grantFor's.
func TestAddingTheBitLaterKeepsTheGrantersCondition(t *testing.T) {
	key := make(ed25519.PublicKey, ed25519.PublicKeySize)
	cond := runnerOpsScope(t, protocol.ScopeBase_None, opsOn{key, []string{"probe"}})
	plain := authority.Scope{Base: protocol.ScopeBase_Global}
	g := authority.NewGranter("p", authority.Grant{Caps: maintBit, Scope: cond, DelegateCaps: maintBit, DelegateScope: plain}, nil)
	h := &TaskHandler{}
	onto := func(scope authority.Scope) grantBase {
		return grantBaseOf(strings.Repeat("c", 32), TaskEntry{Scope: scope}, true)
	}
	if _, err := h.grantFor(g, grantRequest{Caps: maintBit, CapsPresent: true}, onto(plain)); err == nil {
		t.Error("the bit was added over a scope without the condition")
	}
	if u, err := h.grantFor(g, grantRequest{Caps: maintBit, CapsPresent: true}, onto(cond)); err != nil || u.To.Caps != maintBit {
		t.Errorf("a scope that carries the condition: %v, %v", u.To.Caps, err)
	}
	u, err := h.grantFor(g, grantRequest{Caps: maintBit, CapsPresent: true, ScopePresent: true, Scope: authority.DefaultScope()}, onto(plain))
	if err != nil || u.To.Scope.CondFor(maintBit) == nil {
		t.Errorf("a scope written with the bit inherits the condition: %+v, %v", u.To.Scope, err)
	}
	if _, err := h.grantFor(nil, grantRequest{Caps: maintBit, CapsPresent: true}, onto(plain)); err != nil {
		t.Errorf("the operator: %v", err)
	}
}
