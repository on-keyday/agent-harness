package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// caps approve --scope-for / --grant-condition (issue 759a4d6c), client side:
// the grammar the three command lines share, and the stream body.

const approveTask = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func TestCapsApproveParsesScopeForAndGrantCondition(t *testing.T) {
	a, err := verb.ParseCmdCapsApprove(verb.CLI, []string{approveTask, "--caps", "forward_local",
		"--scope-for", "forward_local=ids:" + strings.Repeat("b", 32), "--grant-condition", "forward_local=ports:8080"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Overrides) != 1 || a.Overrides[0].Caps != protocol.Capability_ForwardLocal || a.Overrides[0].Base != protocol.ScopeBase_None ||
		len(a.Overrides[0].Ids) != 1 || len(a.GrantConditions) != 1 {
		t.Fatalf("parsed %+v", a)
	}
	// Unlike caps set, no --scope is needed: the override joins the task's own.
	if _, err := verb.ParseCmdCapsApprove(verb.CLI, []string{approveTask, "--scope-for", "notify=none"}, nil); err != nil {
		t.Fatalf("a lone --scope-for: %v", err)
	}
	// Refused: a condition with no override, and a scope on a rejection.
	if _, err := verb.ParseCmdCapsApprove(verb.CLI, []string{approveTask, "--grant-condition", "forward_local=ports:8080"}, nil); err == nil {
		t.Fatal("--grant-condition without --scope-for was accepted")
	}
	if _, err := verb.ParseCmdCapsReject(verb.CLI, []string{approveTask, "--scope-for", "notify=none"}, nil); err == nil {
		t.Fatal("caps reject accepted --scope-for")
	}
}

func TestCapsApproveScopeBody(t *testing.T) {
	if enc, err := capsApproveScopeBody(CapsApproveScope{}); err != nil || enc != nil {
		t.Fatalf("no scope: %v %v", enc, err)
	}
	_, ov, err := verb.ParseScopeFor("forward_local=descendants")
	if err != nil {
		t.Fatal(err)
	}
	cond := mustGrantCondition(t, "forward_local=ports:8000-8100")
	enc, err := capsApproveScopeBody(CapsApproveScope{Overrides: []protocol.ScopeOverride{ov}, GrantConditions: []protocol.GrantCondition{cond}})
	if err != nil {
		t.Fatal(err)
	}
	var b protocol.CapsApproveScope
	if err := b.DecodeExact(enc); err != nil {
		t.Fatal(err)
	}
	if len(b.Overrides) != 1 || !b.Overrides[0].Conditioned() || !b.Overrides[0].ExcludeSelf() || len(b.GrantConditions.Conditions) != 1 {
		t.Fatalf("body %+v: the override must be marked conditioned, its body beside it", b)
	}

	// Refused before sending: a condition no override names, and a body
	// past the stream's bound.
	if _, err := capsApproveScopeBody(CapsApproveScope{GrantConditions: []protocol.GrantCondition{cond}}); err == nil {
		t.Fatal("a condition with no override was encoded")
	}
	_, other, _ := verb.ParseScopeFor("notify=none")
	if _, err := capsApproveScopeBody(CapsApproveScope{Overrides: []protocol.ScopeOverride{other}, GrantConditions: []protocol.GrantCondition{cond}}); err == nil {
		t.Fatal("a condition naming no override's mask was encoded")
	}
	big := other
	ids := make([]protocol.TaskID, protocol.CapsApproveScopeMax/16+1)
	for i := range ids {
		ids[i].Id[0], ids[i].Id[1] = byte(i), byte(i>>8)
	}
	big.SetIds(ids)
	if _, err := capsApproveScopeBody(CapsApproveScope{Overrides: []protocol.ScopeOverride{big}}); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("an oversized body: %v", err)
	}
}

func TestCapsRejectRefusesAScope(t *testing.T) {
	_, ov, _ := verb.ParseScopeFor("notify=none")
	var c *Client // refused before anything is sent
	if _, _, err := c.CapsRequestDecide(context.Background(), approveTask, 0, false, CapsApproveScope{Overrides: []protocol.ScopeOverride{ov}}); err == nil ||
		!strings.Contains(err.Error(), "belong to an approval") {
		t.Fatalf("reject with a scope: %v", err)
	}
}

func TestCapsApproveResultLineNamesTheScope(t *testing.T) {
	if got := capsApproveScopeLabel(CapsApproveScope{}); got != " (the task's own scope)" {
		t.Fatalf("no scope: %q", got)
	}
	_, ov, _ := verb.ParseScopeFor("forward_local=none")
	cond := mustGrantCondition(t, "forward_local=ports:8080")
	got := capsApproveScopeLabel(CapsApproveScope{Overrides: []protocol.ScopeOverride{ov}, GrantConditions: []protocol.GrantCondition{cond}})
	if !strings.Contains(got, "forward_local:none") || !strings.Contains(got, "ports:8080") {
		t.Fatalf("label %q", got)
	}
}
