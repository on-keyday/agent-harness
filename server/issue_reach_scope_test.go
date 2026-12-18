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

// What a task may read of the issue tracker is the scope of the issue bits it
// holds (issue_view, issue_edit, issue_decide) over the issue's filer, and
// nothing else. The visibility half of a scope says which TASKS it may see; an
// id named in a grant for another bit (board_peer's, a view-only extra) is a
// task it may see or message. None of those is a grant to read that task's
// issues. (Until this was changed, `--scope global/subtree` read every issue.)

// A global visibility rank over a subtree action rank sees every task and
// reads the issues of its own subtree only: issue_edit's scope is subtree.
func TestIssueGlobalVisibilityRankDoesNotOpenIssues(t *testing.T) {
	e := newIssueEnv(t)
	other, _ := e.agent(t, issueEditBit, "")
	idOther := issueHex(e.newIssue(t, other, "other's", "b", "").Id)
	idOp := e.seedIssue(t, "operator's", "")

	scope := authority.Scope{Base: protocol.ScopeBase_Subtree, VisBase: protocol.ScopeBase_Global, VisBasePresent: true}
	watcher, _ := e.agentScoped(t, issueAgentCaps, scope, "")
	idMine := issueHex(e.newIssue(t, watcher, "mine", "b", "").Id)

	if got := issueTitles(t, e, watcher); got != "mine" {
		t.Errorf("a global visibility rank lists %q, want only its own subtree's issue", got)
	}
	for _, id := range []string{idOther, idOp} {
		if r := issueResp(t, e.byID(t, watcher, protocol.TaskControlKind_IssueShow, id)); r.Status != protocol.IssueStatus_NoSuchIssue {
			t.Errorf("show of an issue only the visibility rank reaches: %v, want no_such_issue", r.Status)
		}
	}
	if r := issueResp(t, e.byID(t, watcher, protocol.TaskControlKind_IssueShow, idMine)); r.Status != protocol.IssueStatus_Ok {
		t.Errorf("show of its own issue: %v", r.Status)
	}
}

// An id a grant names for ANOTHER bit, or as a view-only extra, makes that task
// visible. It does not make the task's issues readable. The board_peer case is
// the one met in use: a task given board_peer over one peer to report to it
// could then read that peer's issues.
func TestIssueTaskIDsInAGrantDoNotOpenThatTasksIssues(t *testing.T) {
	e := newIssueEnv(t)
	other, idOtherTask := e.agent(t, issueEditBit, "")
	idOther := issueHex(e.newIssue(t, other, "other's", "b", "").Id)

	for name, scope := range map[string]authority.Scope{
		"board_peer override ids": {Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{
			{Caps: protocol.Capability_BoardPeer, Base: protocol.ScopeBase_Subtree, IDs: []string{idOtherTask}}}},
		"view-only ids": {Base: protocol.ScopeBase_Subtree, VisIDs: []string{idOtherTask}},
		"action ids of another bit": {Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{
			{Caps: protocol.Capability_Cancel, Base: protocol.ScopeBase_Subtree, IDs: []string{idOtherTask}}}},
	} {
		t.Run(name, func(t *testing.T) {
			caps := issueAgentCaps | protocol.Capability_BoardPeer | protocol.Capability_Cancel
			c, _ := e.agentScoped(t, caps, scope, "")
			if got := issueTitles(t, e, c); got != "" {
				t.Errorf("lists %q, want nothing: naming the task is not a grant to read its issues", got)
			}
			if r := issueResp(t, e.byID(t, c, protocol.TaskControlKind_IssueShow, idOther)); r.Status != protocol.IssueStatus_NoSuchIssue {
				t.Errorf("show: %v, want no_such_issue", r.Status)
			}
		})
	}
}

// Control for the two above: the same task id written into an ISSUE bit's own
// scope does open that task's issues, so the refusals are about which grant
// names it, not about the task.
func TestIssueTaskIDInAnIssueBitsScopeOpensThatTasksIssues(t *testing.T) {
	e := newIssueEnv(t)
	other, idOtherTask := e.agent(t, issueEditBit, "")
	e.newIssue(t, other, "other's", "b", "")

	scope := authority.Scope{Base: protocol.ScopeBase_Subtree, Overrides: []authority.ScopeOverride{
		{Caps: authority.IssueViewCap, Base: protocol.ScopeBase_Subtree, IDs: []string{idOtherTask}}}}
	c, _ := e.agentScoped(t, protocol.Capability_IssueView, scope, "")
	if got := issueTitles(t, e, c); got != "other's" {
		t.Errorf("lists %q, want other's: issue_view's scope names that task", got)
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

// issue_decide's own scope reaches an issue outside the subtree, and a wider
// scope takes nothing away: the decider still answers the issue it filed.
func TestIssueDecideScopeGlobalDecidesOthersAndItsOwn(t *testing.T) {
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
	if r := issueResp(t, e.decide(t, decider, mine, -1, "go")); r.Status != protocol.IssueStatus_Ok {
		t.Errorf("decide of its own issue: %v %q", r.Status, r.Message)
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
