package authority

import (
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The warning fires when a bit that can change an action's inputs reaches a
// target the ActionSet-conditioned exec_run reaches, and only then.
func TestActionOverlap(t *testing.T) {
	const self, child, other = "aa", "bb", "cc"
	children := map[string][]string{self: {child}}
	runOn := func(ids ...string) ScopeOverride {
		return ScopeOverride{Caps: protocol.Capability_ExecRun, Base: protocol.ScopeBase_None, ExcludeSelf: true, IDs: ids,
			Cond: &Condition{Kind: protocol.ConditionKind_ActionSet, Actions: [][16]byte{{1}}}}
	}
	caps := protocol.Capability_ExecRun | protocol.Capability_FileWrite
	inside := Scope{Base: protocol.ScopeBase_Subtree, Overrides: []ScopeOverride{runOn(child)}}
	if got := ActionOverlap(self, caps, inside, children); got != protocol.Capability_FileWrite {
		t.Fatalf("child in file_write's subtree: %s, want file_write", CapsLabel(got))
	}
	outside := Scope{Base: protocol.ScopeBase_Subtree, Overrides: []ScopeOverride{runOn(other)}}
	if got := ActionOverlap(self, caps, outside, children); got != 0 {
		t.Fatalf("exec_run on a task outside file_write's subtree: %s, want none", CapsLabel(got))
	}
	plain := Scope{Base: protocol.ScopeBase_Subtree}
	if got := ActionOverlap(self, caps, plain, children); got != 0 {
		t.Fatalf("unconditioned exec_run: %s, want none", CapsLabel(got))
	}
	if got := ActionOverlap(self, protocol.Capability_FileWrite, inside, children); got != 0 {
		t.Fatalf("exec_run not held: %s, want none", CapsLabel(got))
	}
	ctl := protocol.Capability_ExecRun | protocol.Capability_ExecControl
	if got := ActionOverlap(self, ctl, inside, children); got != protocol.Capability_ExecControl {
		t.Fatalf("exec_control: %s, want exec_control", CapsLabel(got))
	}
}

// An ActionSet-conditioned exec_host is warned about like exec_run's
// (exec-place spec P7): what can change an action's inputs on a target it
// reaches can change what runs on the host there.
func TestActionOverlapOfAHostCondition(t *testing.T) {
	const self, child, other = "aa", "bb", "cc"
	children := map[string][]string{self: {child}}
	hostOn := func(ids ...string) ScopeOverride {
		return ScopeOverride{Caps: protocol.Capability_ExecHost, Base: protocol.ScopeBase_None, ExcludeSelf: true, IDs: ids,
			Cond: &Condition{Kind: protocol.ConditionKind_ActionSet, Actions: [][16]byte{{1}}}}
	}
	caps := protocol.Capability_ExecHost | protocol.Capability_FileWrite
	inside := Scope{Base: protocol.ScopeBase_Subtree, Overrides: []ScopeOverride{hostOn(child)}}
	if got := ActionOverlap(self, caps, inside, children); got != protocol.Capability_FileWrite {
		t.Fatalf("child in file_write's subtree: %s, want file_write", CapsLabel(got))
	}
	outside := Scope{Base: protocol.ScopeBase_Subtree, Overrides: []ScopeOverride{hostOn(other)}}
	if got := ActionOverlap(self, caps, outside, children); got != 0 {
		t.Fatalf("exec_host on a task outside file_write's subtree: %s, want none", CapsLabel(got))
	}
	if got := ActionOverlap(self, protocol.Capability_FileWrite, inside, children); got != 0 {
		t.Fatalf("exec_host not held: %s, want none", CapsLabel(got))
	}
	// An unconditioned exec_run over the same task is named: a command run in
	// the task's environment writes the files the host action reads.
	both := protocol.Capability_ExecHost | protocol.Capability_ExecRun
	if got := ActionOverlap(self, both, inside, children); got != protocol.Capability_ExecRun {
		t.Fatalf("unconditioned exec_run beside it: %s, want exec_run", CapsLabel(got))
	}
	// Controls: not where exec_run does not reach the host condition's task,
	// and not when exec_run is itself bounded to actions.
	if got := ActionOverlap(self, both, outside, children); got != 0 {
		t.Fatalf("exec_run not reaching the task: %s, want none", CapsLabel(got))
	}
	bounded := Scope{Base: protocol.ScopeBase_Subtree, Overrides: []ScopeOverride{{
		Caps: both, Base: protocol.ScopeBase_None, ExcludeSelf: true, IDs: []string{child},
		Cond: &Condition{Kind: protocol.ConditionKind_ActionSet, Actions: [][16]byte{{1}}}}}}
	if got := ActionOverlap(self, both, bounded, children); got != 0 {
		t.Fatalf("both bounded to actions: %s, want none", CapsLabel(got))
	}
	// The mirror: an unconditioned exec_host beside exec_run=actions.
	runOn := Scope{Base: protocol.ScopeBase_Subtree, Overrides: []ScopeOverride{{
		Caps: protocol.Capability_ExecRun, Base: protocol.ScopeBase_None, ExcludeSelf: true, IDs: []string{child},
		Cond: &Condition{Kind: protocol.ConditionKind_ActionSet, Actions: [][16]byte{{1}}}}}}
	if got := ActionOverlap(self, both, runOn, children); got != protocol.Capability_ExecHost {
		t.Fatalf("unconditioned exec_host beside exec_run=actions: %s, want exec_host", CapsLabel(got))
	}
}
