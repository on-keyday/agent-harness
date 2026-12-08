package server

import (
	"sort"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// An issue is reached through its filer in the bit's task scope, as a schedule
// is through its target. These pin the three scopes an operator can write; the
// default (subtree) is TestIssueAgentSeesOnlyOwnSubtree's.

func issueTitles(t *testing.T, e *issueEnv, c *fakeConn) string {
	t.Helper()
	var out []string
	for _, r := range e.list(t, c) {
		out = append(out, string(r.Title))
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

// A global visibility rank over a subtree action rank (`--scope global/subtree`):
// the task reads every issue, the operator's included, and acts on none but
// its own subtree's. Reading is what the rank widens, never doing.
func TestIssueGlobalVisibilityReadsEverythingActsOnOwn(t *testing.T) {
	e := newIssueEnv(t)
	other, _ := e.agent(t, issueEditBit, "")
	idOther := issueHex(e.newIssue(t, other, "other's", "b", "").Id)
	idOp := e.seedIssue(t, "operator's", "")

	scope := authority.Scope{Base: protocol.ScopeBase_Subtree, VisBase: protocol.ScopeBase_Global, VisBasePresent: true}
	watcher, _ := e.agentScoped(t, issueAgentCaps, scope, "")
	idMine := issueHex(e.newIssue(t, watcher, "mine", "b", "").Id)

	if got := issueTitles(t, e, watcher); got != "mine,operator's,other's" {
		t.Errorf("a global visibility rank lists %q, want every issue", got)
	}
	for _, id := range []string{idOther, idOp} {
		if r := issueResp(t, e.byID(t, watcher, protocol.TaskControlKind_IssueShow, id)); r.Status != protocol.IssueStatus_Ok {
			t.Errorf("show of an issue it can see: %v", r.Status)
		}
		for _, k := range []protocol.TaskControlKind{protocol.TaskControlKind_IssueClose, protocol.TaskControlKind_IssueRm} {
			if r := issueResp(t, e.byID(t, watcher, k, id)); r.Status != protocol.IssueStatus_NoSuchIssue {
				t.Errorf("%v of an issue it only sees: %v, want no_such_issue (visibility widens reading, not acting)", k, r.Status)
			}
		}
		if r := issueResp(t, e.decide(t, watcher, id, -1, "go")); r.Status != protocol.IssueStatus_NoSuchIssue {
			t.Errorf("decide of an issue it only sees: %v, want no_such_issue", r.Status)
		}
	}
	if r := issueResp(t, e.byID(t, watcher, protocol.TaskControlKind_IssueClose, idMine)); r.Status != protocol.IssueStatus_Ok {
		t.Errorf("close of its own issue: %v", r.Status)
	}
}

// issue_edit's own scope (`--scope-for issue_edit=global`) lets a task act on
// issues outside its subtree with the filer's verbs, and does not carry over
// to decide, which is issue_decide's bit and scope.
func TestIssueEditScopeGlobalActsOnAnyIssueButNotDecide(t *testing.T) {
	e := newIssueEnv(t)
	other, _ := e.agent(t, issueEditBit, "")
	idOther := issueHex(e.newIssue(t, other, "other's", "b", "").Id)
	idOp := e.seedIssue(t, "operator's", "")

	scope := authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{
		{Caps: authority.IssueEditCap, Base: protocol.ScopeBase_Global},
	}}
	triager, _ := e.agentScoped(t, issueAgentCaps, scope, "")
	if got := issueTitles(t, e, triager); got != "operator's,other's" {
		t.Errorf("lists %q, want every issue: issue_edit's scope also opens ls", got)
	}
	for _, id := range []string{idOther, idOp} {
		if r := issueResp(t, e.byID(t, triager, protocol.TaskControlKind_IssueClose, id)); r.Status != protocol.IssueStatus_Ok {
			t.Errorf("close with issue_edit global: %v", r.Status)
		}
		if r := issueResp(t, e.decide(t, triager, id, -1, "go")); r.Status != protocol.IssueStatus_NoSuchIssue {
			t.Errorf("decide through issue_edit's scope: %v, want no_such_issue (issue_decide's scope is the default)", r.Status)
		}
	}
}

// issue_decide's own scope reaches an issue outside the subtree, but a decider
// still may not answer an issue its own family filed.
func TestIssueDecideScopeGlobalDecidesOthersNotItsOwn(t *testing.T) {
	e := newIssueEnv(t)
	other, _ := e.agent(t, issueEditBit, "")
	idOther := issueHex(e.newIssue(t, other, "other's", "b", "").Id)

	scope := authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{
		{Caps: authority.IssueDecideCap, Base: protocol.ScopeBase_Global},
	}}
	decider, _ := e.agentScoped(t, issueAgentCaps, scope, "")
	if r := issueResp(t, e.decide(t, decider, idOther, -1, "go")); r.Status != protocol.IssueStatus_Ok {
		t.Errorf("decide of another subtree's issue with issue_decide global: %v %q", r.Status, r.Message)
	}
	mine := issueHex(e.newIssue(t, decider, "mine", "b", "").Id)
	if r := issueResp(t, e.decide(t, decider, mine, -1, "go")); r.Status != protocol.IssueStatus_SelfRefused {
		t.Errorf("decide of its own issue: %v, want self_refused (a wider scope never lifts D21's refusal)", r.Status)
	}
}

// A scope override on a bit the task does not hold reaches nothing: the other
// bit's default scope must not widen it.
func TestIssueScopeOfAnAbsentBitReachesNothing(t *testing.T) {
	e := newIssueEnv(t)
	other, _ := e.agent(t, issueEditBit, "")
	e.newIssue(t, other, "other's", "b", "")

	scope := authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{
		{Caps: authority.IssueDecideCap, Base: protocol.ScopeBase_Global}, // granted a scope, not the bit
	}}
	agent, _ := e.agentScoped(t, issueEditBit, scope, "")
	if got := issueTitles(t, e, agent); got != "" {
		t.Errorf("lists %q: a scope written for a bit it does not hold widened reading", got)
	}
}
