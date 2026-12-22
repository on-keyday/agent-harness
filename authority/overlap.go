package authority

import "github.com/on-keyday/agent-harness/runner/protocol"

// OverlapBits are the bits that can change what an action does from outside
// it: writing the files the command reads, typing into the task's session
// (exec_control implies exec_cowrite). An unconditioned exec_run is not
// listed for an exec_run condition: one scope carries at most one override
// per bit, so a grant cannot hold exec_run both conditioned and not.
const OverlapBits = protocol.Capability_FileWrite | protocol.Capability_ExecCowrite | protocol.Capability_ExecControl

// ActionOverlap is the § Surfaces warning of the grant conditions spec: the
// bits of OverlapBits that caps holds over a target an ActionSet-conditioned
// exec_run or exec_host also reaches. An action is only as narrow as the
// files it reads, so a holder of such a bit there can change what the action
// runs. 0 when neither is held ActionSet-conditioned. Target sets are scope's,
// over children (a client passes the tasks it can see).
//
// The other place's bit is such a bit too when it is held without an
// ActionSet condition over a common target: a command run in the task's
// environment writes the worktree a host action reads (so exec_run beside
// exec_host=actions:<id> leads to the host through that action), and a
// command run on the host does the same to an action bounded in the task's
// environment.
func ActionOverlap(selfHex string, caps protocol.Capability, s Scope, children map[string][]string) protocol.Capability {
	var out protocol.Capability
	for _, run := range []protocol.Capability{protocol.Capability_ExecRun, protocol.Capability_ExecHost} {
		if caps&run == 0 {
			continue
		}
		if c := s.CondFor(run); c == nil || c.Kind != protocol.ConditionKind_ActionSet {
			continue
		}
		rAll, rSet := ActionSet(selfHex, s, run, children)
		other := ExecPlaceCaps &^ run
		for _, bit := range []protocol.Capability{protocol.Capability_FileWrite, protocol.Capability_ExecCowrite, protocol.Capability_ExecControl, other} {
			if caps&bit == 0 {
				continue
			}
			if bit == other {
				if c := s.CondFor(bit); c != nil && c.Kind == protocol.ConditionKind_ActionSet {
					continue // bounded itself: it runs named actions only
				}
			}
			all, set := ActionSet(selfHex, s, bit, children)
			if setsMeet(rAll, rSet, all, set) {
				out |= bit
			}
		}
	}
	return out
}

func setsMeet(aAll bool, a map[string]bool, bAll bool, b map[string]bool) bool {
	nonEmpty := func(m map[string]bool) bool {
		for _, in := range m {
			if in {
				return true
			}
		}
		return false
	}
	switch {
	case aAll && bAll:
		return true
	case aAll:
		return nonEmpty(b)
	case bAll:
		return nonEmpty(a)
	}
	for id, in := range a {
		if in && b[id] {
			return true
		}
	}
	return false
}
