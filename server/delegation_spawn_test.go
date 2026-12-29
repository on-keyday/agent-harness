package server

import (
	"encoding/hex"
	"reflect"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

const delegHeld = protocol.Capability_Spawn | protocol.Capability_FileRead | protocol.Capability_Cancel |
	protocol.Capability_Resume | protocol.Capability_ResumeExact

// delegFixture is a handler with one runner on /r and an agent P (created by
// the operator, holding spawn,file_read,cancel and both resume bits over scope) carrying bound
// dcaps / dscope. It returns P's id, its connection id, and R — a terminal
// child of P to resume.
func delegFixture(t *testing.T, scope authority.Scope, dcaps protocol.Capability, dscope authority.Scope) (h *TaskHandler, p string, cid objproto.ConnectionID, r string) {
	t.Helper()
	h = newTestHandler(t)
	openRunner(t, h)
	p = h.Tasks.Create("/r", "p", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "",
		protocol.RunnerSelector{}, nil, authority.Grant{Caps: delegHeld, Scope: scope, DelegateCaps: dcaps, DelegateScope: dscope}, "")
	r = h.Tasks.Create("/r", "r", protocol.TaskKind_Oneshot, protocol.CallerOf(protocol.CallerKind_Agent), hexToTaskID(t, p), "",
		protocol.RunnerSelector{}, nil, authority.Grant{}, "")
	h.Tasks.Assign(r, testRunnerID("R"), RunnerHost{}, "/wt/r", nil, false)
	h.Tasks.Finish(r, 0, nil)
	cid = bindPrincipal(t, h, p)
	return h, p, cid, r
}

// spawnSite is one of the places authority is granted. It sends a
// request carrying caps, scope and bound from (cid, creatorCaps), and returns
// the record of the task it wrote plus the refusal text, if any.
type spawnSite struct {
	name string
	do   func(t *testing.T, h *TaskHandler, cid objproto.ConnectionID, r string, creatorCaps protocol.Capability, a delegReq) (TaskEntry, string, bool)
}

type delegReq struct {
	caps   protocol.Capability
	scope  authority.Scope
	dcaps  protocol.Capability
	dscope authority.Scope
	// which parts the request names
	capsPresent, scopePresent, dcapsPresent, dscopePresent bool
}

func entryOf(t *testing.T, h *TaskHandler, tid protocol.TaskID) TaskEntry {
	t.Helper()
	e, ok := h.Tasks.Get(hex.EncodeToString(tid.Id[:]))
	if !ok {
		t.Fatalf("task %x not in the store", tid.Id[:4])
	}
	return e
}

// named is a with every part named, as a client sends a fresh open.
func (a delegReq) named() delegReq {
	a.capsPresent, a.scopePresent, a.dcapsPresent, a.dscopePresent = true, true, true, true
	return a
}

func openReq(a delegReq) *protocol.OpenInteractiveRequest {
	req := detachedOpen(0, 0)
	if a.capsPresent {
		req.Grant.PutCaps(a.caps)
	}
	if a.scopePresent {
		req.Grant.PutScope(a.scope.ToWire(), a.scope.OverridesToWire())
	}
	if a.dcapsPresent {
		req.Grant.PutDelegateCaps(a.dcaps)
	}
	if a.dscopePresent {
		req.Grant.PutDelegateScope(a.dscope.ToWire())
	}
	return req
}

var spawnSites = []spawnSite{
	{"open", func(t *testing.T, h *TaskHandler, cid objproto.ConnectionID, _ string, cc protocol.Capability, a delegReq) (TaskEntry, string, bool) {
		resp, _ := h.handleOpenInteractive(pOf(h, cid), heldOf(h, cid, cc), nil, openReq(a.named()), protocol.CallerOf(protocol.CallerKind_Agent), "")
		if resp.Status != protocol.OpenInteractiveStatus_Ok {
			return TaskEntry{}, string(resp.ErrorMsg), false
		}
		return entryOf(t, h, resp.TaskId), "", true
	}},
	{"open resume", func(t *testing.T, h *TaskHandler, cid objproto.ConnectionID, r string, cc protocol.Capability, a delegReq) (TaskEntry, string, bool) {
		req := openReq(a)
		req.ResumeTaskId = hexToTaskID(t, r)
		resp, _ := h.handleOpenInteractive(pOf(h, cid), heldOf(h, cid, cc), nil, req, protocol.CallerOf(protocol.CallerKind_Agent), "")
		if resp.Status != protocol.OpenInteractiveStatus_Ok {
			return TaskEntry{}, string(resp.ErrorMsg), false
		}
		return entryOf(t, h, resp.TaskId), "", true
	}},
}

func isResume(site string) bool { return strings.HasSuffix(site, "resume") }

func TestSpawnCapsThroughBound(t *testing.T) {
	fr, cn := protocol.Capability_FileRead, protocol.Capability_Cancel
	requests := []protocol.Capability{0, fr, fr | cn, protocol.Capability_All}
	for _, g := range []struct {
		name     string
		operator bool
		bound    protocol.Capability
		// refused[i]: requests[i] holds a bit outside the bound (or not held),
		// so the grant is refused instead of narrowed. Otherwise the child gets
		// exactly requests[i].
		refused []bool
	}{
		{"operator", true, 0, []bool{false, false, false, false}},
		{"bound none", false, 0, []bool{false, true, true, true}},
		{"bound file_read", false, fr, []bool{false, false, true, true}},
	} {
		for _, site := range spawnSites {
			for i, req := range requests {
				h, _, cid, r := delegFixture(t, authority.Scope{}, g.bound, authority.Scope{})
				cc := delegHeld
				if g.operator {
					cid, cc = objproto.ConnectionID{}, protocol.Capability_All
				}
				before := len(h.Tasks.List(0))
				recBefore, _ := h.Tasks.Get(r)
				e, msg, ok := site.do(t, h, cid, r, cc, delegReq{caps: req, capsPresent: true})
				if g.refused[i] {
					if ok {
						t.Errorf("%s / %s / requested %s: granted %s, want refused", g.name, site.name, CapsLabelT(req), CapsLabelT(e.Capabilities))
						continue
					}
					// Every bit of the request beyond the bound that P holds is
					// named as outside what it may delegate.
					if !strings.Contains(msg, "caps refused:") || !strings.Contains(msg, "outside what you may delegate") {
						t.Errorf("%s / %s / requested %s: message %q is not a delegate refusal", g.name, site.name, CapsLabelT(req), msg)
					}
					for _, bit := range strings.Split(CapsLabelT(req&^g.bound&delegHeld), ",") {
						if !strings.Contains(msg, bit) {
							t.Errorf("%s / %s / requested %s: message %q does not name %s", g.name, site.name, CapsLabelT(req), msg, bit)
						}
					}
					if got := len(h.Tasks.List(0)); got != before {
						t.Errorf("%s / %s / requested %s: refused grant created a task (%d -> %d)", g.name, site.name, CapsLabelT(req), before, got)
					}
					if rec, _ := h.Tasks.Get(r); !reflect.DeepEqual(rec, recBefore) {
						t.Errorf("%s / %s / requested %s: refused grant changed the resumed record", g.name, site.name, CapsLabelT(req))
					}
					continue
				}
				if !ok {
					t.Fatalf("%s / %s / %s: refused: %s", g.name, site.name, CapsLabelT(req), msg)
				}
				if e.Capabilities != req {
					t.Errorf("%s / %s / requested %s: child caps %s, want exactly the request",
						g.name, site.name, CapsLabelT(req), CapsLabelT(e.Capabilities))
				}
			}
		}
	}
}

func CapsLabelT(c protocol.Capability) string { return authority.CapsLabel(c) }

// Review Focus 1: the ceiling's refusal text reaches the requester through the
// open's error_msg, fresh and resuming — which is how agents spawn workers.
func TestSpawnScopeCeilingRefusalText(t *testing.T) {
	x := hex.EncodeToString(make([]byte, 15)) + "ab"
	for _, site := range spawnSites {
		h, _, cid, r := delegFixture(t, authority.Scope{IDs: []string{x}}, protocol.Capability_FileRead, authority.Scope{})
		_, msg, ok := site.do(t, h, cid, r, delegHeld, delegReq{
			caps: protocol.Capability_FileRead, scope: authority.Scope{Base: protocol.ScopeBase_None, IDs: []string{x}},
			capsPresent: true, scopePresent: true,
		})
		want := "scope id " + x + " is outside what you may delegate (see whoami: delegate-scope)"
		if ok || msg != want {
			t.Errorf("%s: ok=%v msg=%q, want refused with %q", site.name, ok, msg, want)
		}
	}
}

func TestSpawnScopeOutsideOwnScopeText(t *testing.T) {
	x := hex.EncodeToString(make([]byte, 15)) + "cd"
	for _, site := range spawnSites {
		h, _, cid, r := delegFixture(t, authority.Scope{}, protocol.Capability_FileRead, authority.Scope{Base: protocol.ScopeBase_Global})
		_, msg, ok := site.do(t, h, cid, r, delegHeld, delegReq{
			caps: protocol.Capability_FileRead, scope: authority.Scope{Base: protocol.ScopeBase_None, IDs: []string{x}},
			capsPresent: true, scopePresent: true,
		})
		if want := "scope id " + x + " is outside your own scope"; ok || msg != want {
			t.Errorf("%s: ok=%v msg=%q, want refused with %q", site.name, ok, msg, want)
		}
	}
}

func TestSpawnWritesChildBound(t *testing.T) {
	for _, site := range spawnSites {
		h, _, cid, r := delegFixture(t, authority.Scope{}, protocol.Capability_FileRead, authority.Scope{})
		// A bound beyond P's own is refused and writes nothing.
		before := len(h.Tasks.List(0))
		recBefore, _ := h.Tasks.Get(r)
		_, msg, ok := site.do(t, h, cid, r, delegHeld, delegReq{
			dcaps: protocol.Capability_FileRead | protocol.Capability_Cancel, dscope: authority.Scope{Base: protocol.ScopeBase_None},
			dcapsPresent: true, dscopePresent: true,
		})
		if ok || !strings.Contains(msg, "delegate-caps refused: cancel outside what you may delegate") {
			t.Fatalf("%s: ok=%v msg=%q, want a delegate-caps refusal naming cancel", site.name, ok, msg)
		}
		if got := len(h.Tasks.List(0)); got != before {
			t.Errorf("%s: refused bound created a task (%d -> %d)", site.name, before, got)
		}
		if rec, _ := h.Tasks.Get(r); !reflect.DeepEqual(rec, recBefore) {
			t.Errorf("%s: refused bound changed the resumed record", site.name)
		}

		// Exactly P's bound is written to the child.
		e, msg, ok := site.do(t, h, cid, r, delegHeld, delegReq{
			dcaps: protocol.Capability_FileRead, dscope: authority.Scope{Base: protocol.ScopeBase_None},
			dcapsPresent: true, dscopePresent: true,
		})
		if !ok {
			t.Fatalf("%s: refused: %s", site.name, msg)
		}
		if e.DelegateCaps != protocol.Capability_FileRead || !reflect.DeepEqual(e.DelegateScope, authority.Scope{Base: protocol.ScopeBase_None}) {
			t.Errorf("%s: child bound %s / %+v, want file_read / none", site.name, CapsLabelT(e.DelegateCaps), e.DelegateScope)
		}

		// Under a none ceiling the child is not among P's delegable action ids.
		h, _, cid, r = delegFixture(t, authority.Scope{}, protocol.Capability_FileRead, authority.Scope{Base: protocol.ScopeBase_None})
		e, msg, ok = site.do(t, h, cid, r, delegHeld, delegReq{dcapsPresent: true, dscopePresent: true})
		if !ok {
			t.Fatalf("%s under none: refused: %s", site.name, msg)
		}
		if !e.DelegateScope.ExcludeSelf {
			t.Errorf("%s under a none ceiling: child bound %+v, want exclude_self forced on", site.name, e.DelegateScope)
		}
	}
}

func TestResumePresenceBitsWriteOneHalf(t *testing.T) {
	recorded := authority.Grant{DelegateCaps: protocol.Capability_FileRead, DelegateScope: authority.Scope{Base: protocol.ScopeBase_Global}}
	ask := delegReq{dcaps: protocol.Capability_Cancel, dscope: authority.Scope{Base: protocol.ScopeBase_None}}
	for _, site := range spawnSites {
		if !isResume(site.name) {
			continue
		}
		for _, tc := range []struct {
			name         string
			dcaps, dscop bool
			wantCaps     protocol.Capability
			wantScope    authority.Scope
		}{
			{"delegate caps only", true, false, protocol.Capability_Cancel, recorded.DelegateScope},
			{"delegate scope only", false, true, recorded.DelegateCaps, authority.Scope{Base: protocol.ScopeBase_None}},
			{"neither", false, false, recorded.DelegateCaps, recorded.DelegateScope},
		} {
			h, _, cid, r := delegFixture(t, authority.Scope{}, protocol.Capability_Cancel, authority.Scope{Base: protocol.ScopeBase_Global})
			h.Tasks.SetCaps(gate.TestPermit[gate.Regrant]("", 0), r, GrantUpdate{DelegateCaps: true, DelegateScope: true, To: recorded}, AuthorityWrite{})
			a := ask
			a.dcapsPresent, a.dscopePresent = tc.dcaps, tc.dscop
			e, msg, ok := site.do(t, h, cid, r, delegHeld, a)
			if !ok {
				t.Fatalf("%s / %s: refused: %s", site.name, tc.name, msg)
			}
			if e.DelegateCaps != tc.wantCaps || !reflect.DeepEqual(e.DelegateScope, tc.wantScope) {
				t.Errorf("%s / %s: bound %s / %+v, want %s / %+v", site.name, tc.name,
					CapsLabelT(e.DelegateCaps), e.DelegateScope, CapsLabelT(tc.wantCaps), tc.wantScope)
			}
		}
	}
}

func TestExactResumeRefusesBoundHalves(t *testing.T) {
	for _, tc := range []struct {
		flag         string
		dcaps, dscop bool
	}{{"--delegate-caps", true, false}, {"--delegate-scope", false, true}} {
		h, p, cid, _ := delegFixture(t, authority.Scope{}, 0, authority.Scope{})

		// An interactive record, so the kind check passes and only the bound
		// bit can be the mismatch.
		ri := h.Tasks.Create("/r", "", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Agent), hexToTaskID(t, p), "",
			protocol.RunnerSelector{}, nil, authority.Grant{}, "")
		h.Tasks.Finish(ri, 0, nil)
		oreq := openReq(delegReq{dcapsPresent: tc.dcaps, dscopePresent: tc.dscop})
		oreq.ResumeTaskId = hexToTaskID(t, ri)
		oreq.SetResumeExact(true)
		oresp, _ := h.handleOpenInteractive(pOf(h, cid), heldOf(h, cid, delegHeld), nil, oreq, protocol.CallerOf(protocol.CallerKind_Agent), "")
		if oresp.Status != protocol.OpenInteractiveStatus_ResumeExactMismatch || !strings.Contains(string(oresp.ErrorMsg), tc.flag) {
			t.Errorf("open %s: %v %q, want resume_exact_mismatch naming %s", tc.flag, oresp.Status, oresp.ErrorMsg, tc.flag)
		}
	}
}

// The reviewer's probe: a resume that re-grants only delegate_caps, carrying
// an UNWRITTEN delegate_scope its granter would refuse, writes the caps it
// asked for and reports ok — the unwritten half's refusal is not its concern.
func TestResumeCapsHalfIgnoresUnwrittenScopeRefusal(t *testing.T) {
	x := hex.EncodeToString(make([]byte, 15)) + "ef"
	for _, site := range spawnSites {
		if !isResume(site.name) {
			continue
		}
		h, _, cid, r := delegFixture(t, authority.Scope{IDs: []string{x}}, protocol.Capability_Cancel, authority.Scope{})
		e, msg, ok := site.do(t, h, cid, r, delegHeld, delegReq{
			dcaps: protocol.Capability_Cancel, dscope: authority.Scope{Base: protocol.ScopeBase_None, IDs: []string{x}},
			dcapsPresent: true,
		})
		if !ok || e.DelegateCaps != protocol.Capability_Cancel {
			t.Errorf("%s: ok=%v msg=%q delegate_caps=%s, want ok and cancel", site.name, ok, msg, CapsLabelT(e.DelegateCaps))
		}
	}
}

// A scope rank above the granter's delegate-scope is refused by name, fresh
// and resuming, as a bit outside its delegate is (2026-12-15): nothing is
// created and the resumed record is untouched. P holds a global scope of
// its own, so only the ceiling (subtree) can be what refuses.
func TestSpawnScopeRanksAboveCeilingRefused(t *testing.T) {
	global, subtree := protocol.ScopeBase_Global, protocol.ScopeBase_Subtree
	fr := protocol.Capability_FileRead
	for _, site := range spawnSites {
		for _, tc := range []struct {
			name string
			a    delegReq
			want []string
		}{
			{"base", delegReq{caps: fr, scope: authority.Scope{Base: global}},
				[]string{"scope refused: action base global above what you may delegate (whoami: delegate-scope=subtree)"}},
			{"visibility", delegReq{caps: fr, scope: authority.Scope{Base: subtree, VisBasePresent: true, VisBase: global}},
				[]string{"scope refused: visibility global"}},
			{"--scope-for", delegReq{caps: fr, scope: authority.Scope{Base: subtree,
				Overrides: []authority.ScopeOverride{{Caps: fr, Base: global}}}}, []string{"scope refused: --scope-for file_read=global"}},
			{"delegate-scope", delegReq{caps: fr, dscope: authority.Scope{Base: global}}, []string{"delegate-scope refused: action base global"}},
			{"every reason in one message", delegReq{caps: fr | protocol.Capability_Cancel, scope: authority.Scope{Base: global}},
				[]string{"caps refused: cancel outside what you may delegate", "scope refused: action base global"}},
		} {
			h, _, cid, r := delegFixture(t, authority.Scope{Base: global}, fr, authority.Scope{Base: subtree})
			a := tc.a
			a.capsPresent, a.scopePresent, a.dscopePresent = true, true, true
			before := len(h.Tasks.List(0))
			recBefore, _ := h.Tasks.Get(r)
			_, msg, ok := site.do(t, h, cid, r, delegHeld, a)
			if ok {
				t.Errorf("%s / %s: accepted, want refused", site.name, tc.name)
				continue
			}
			for _, w := range tc.want {
				if !strings.Contains(msg, w) {
					t.Errorf("%s / %s: %q lacks %q", site.name, tc.name, msg, w)
				}
			}
			if got := len(h.Tasks.List(0)); got != before {
				t.Errorf("%s / %s: a refusal created a task", site.name, tc.name)
			}
			if rec, _ := h.Tasks.Get(r); !reflect.DeepEqual(rec, recBefore) {
				t.Errorf("%s / %s: a refusal changed the resumed record", site.name, tc.name)
			}
		}

		// The control: the same request at the ceiling's rank is written.
		h, _, cid, r := delegFixture(t, authority.Scope{Base: global}, fr, authority.Scope{Base: subtree})
		e, msg, ok := site.do(t, h, cid, r, delegHeld, delegReq{caps: fr, scope: authority.Scope{Base: subtree},
			capsPresent: true, scopePresent: true})
		if !ok || e.Scope.Base != subtree || e.Capabilities != fr {
			t.Errorf("%s at the ceiling: ok=%v msg=%q scope=%+v", site.name, ok, msg, e.Scope)
		}
		// A resume that does not write the scope is not refused for one it
		// carries: only a written half is checked.
		if isResume(site.name) {
			h, _, cid, r = delegFixture(t, authority.Scope{Base: global}, fr, authority.Scope{Base: subtree})
			if _, msg, ok := site.do(t, h, cid, r, delegHeld, delegReq{caps: fr, scope: authority.Scope{Base: global}, capsPresent: true}); !ok {
				t.Errorf("%s with the scope unwritten: refused: %s", site.name, msg)
			}
		}
		// Under a ceiling below the default scope, the default (an omitted
		// --scope) is narrowed, not refused, as an omitted --caps is none.
		h, _, cid, r = delegFixture(t, authority.Scope{Base: global}, fr,
			authority.Scope{Base: subtree, VisBasePresent: true, VisBase: protocol.ScopeBase_None})
		e, msg, ok = site.do(t, h, cid, r, delegHeld, delegReq{caps: fr, scope: authority.DefaultScope(), capsPresent: true, scopePresent: true})
		if !ok || e.Scope.VisRank() != protocol.ScopeBase_None {
			t.Errorf("%s default scope under none/subtree: ok=%v msg=%q scope=%+v, want written as none/subtree", site.name, ok, msg, e.Scope)
		}
	}
}
