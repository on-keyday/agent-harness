//go:build !js

package main

import (
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// spawnOpts turns the shared action into the client's option bag.
//
// --caps / --scope / --scope-for are already parsed and merged by the verb's
// Build, which is where that grammar lives; the pointers carry "the operator
// said nothing" separately from "the operator said none", because both zero
// values are meaningful.
func spawnOpts(a verb.SpawnAction) (cli.SessionOpts, error) {
	sel, err := cli.BuildSelector(cli.SelectorOpts{Runner: a.Runner, Host: a.Host, IP: a.IP})
	if err != nil {
		// Returned, not died on: an MCP tool call runs this in a server that
		// must outlive one bad --runner.
		return cli.SessionOpts{}, err
	}
	o := cli.SessionOpts{
		Selector: sel, ExtraArgs: a.ExtraArgs, ResumeTaskID: a.ResumeTaskID,
		ResumeConversation: a.ResumeConversation, AgentProfile: a.Agent,
		ResumeExact: a.Exact,
	}
	// On a resume only what was typed is re-granted; the value alone may come
	// from a default.
	resume := a.ResumeTaskID != ""
	if !resume || a.CapsPresent {
		o.Caps = a.Caps
	}
	if !resume || a.ScopePresent {
		o.Scope, o.Overrides = a.Scope, a.Overrides
		if o.Scope == nil && (a.ScopePresent || len(a.Overrides) != 0) {
			o.Scope = &protocol.TaskScope{} // --scope-for alone names the default scope
		}
	}
	// Passed whatever was typed: the open refuses a condition with no
	// --scope-for to attach to rather than dropping it.
	o.GrantConditions = a.GrantConditions
	if !resume || a.DelegateCapsPresent {
		o.DelegateCaps = a.DelegateCaps
	}
	if !resume || a.DelegateScopePresent {
		o.DelegateScope = a.DelegateScope
	}
	if !resume || a.SpawnDepthPresent {
		o.SpawnDepth = a.SpawnDepth
	}
	if !resume || a.MaxDescendantsPresent {
		o.MaxDescendants = a.MaxDescendants
	}
	return o, nil
}
