package server

import (
	"sort"
	"strings"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// candidatesBody turns the combos of an ambiguous spawn into one row per
// runner connection, in the order the combos arrive (Registry.Candidates'
// order), each row listing the profiles offered on it. Grouping is by
// connection, not identity: during a reconnect takeover two connections can
// briefly share one identity, and each is a separate row.
func candidatesBody(combos []interactiveCombo, repo string) *protocol.RunnerCandidatesBody {
	var rows []protocol.RunnerCandidate
	index := map[string]int{}
	for _, c := range combos {
		key := c.Entry.ID.String()
		i, ok := index[key]
		if !ok {
			var rc protocol.RunnerCandidate
			rc.RunnerId = c.Entry.Identity
			rc.SetCid([]byte(key))
			rc.SetHostname([]byte(c.Entry.Hostname))
			rc.SetMatchedRoot([]byte(matchedRoot(c.Entry.AllowedRoots, repo)))
			rc.ActiveTasks = uint16(len(c.Entry.ActiveTasks))
			rc.MaxTasks = uint16(c.Entry.MaxTasks)
			rows = append(rows, rc)
			i = len(rows) - 1
			index[key] = i
		}
		var name protocol.AgentProfileName
		name.SetName([]byte(c.Profile))
		rows[i].SetProfiles(append(rows[i].Profiles, name))
	}
	var body protocol.RunnerCandidatesBody
	body.SetCandidates(rows)
	return &body
}

// hiddenChoice answers an ambiguous open for a caller whose runner view does
// not show every candidate (runner-view spec §5.3, D4, D5; runner-view
// condition spec V7): profile_required with the profile names when the request
// named none and the combos offer several, else runner_choice_hidden. Neither message names a runner, a host, a root or a
// connection; the profile names are the agent kinds the fleet runs. limited is
// a caller that holds the bit for some runners: it is told that candidates
// are left out, never offered the rest as if they were all.
func hiddenChoice(combos []interactiveCombo, profileNamed, limited bool) (protocol.OpenInteractiveStatus, string) {
	if !profileNamed {
		seen := map[string]bool{}
		var names []string
		for _, c := range combos {
			if !seen[c.Profile] {
				seen[c.Profile] = true
				names = append(names, c.Profile)
			}
		}
		if len(names) > 1 {
			sort.Strings(names)
			return protocol.OpenInteractiveStatus_ProfileRequired,
				"several agent profiles can take this task (" + strings.Join(names, ", ") + "); name one with --agent"
		}
	}
	if limited {
		return protocol.OpenInteractiveStatus_RunnerChoiceHidden,
			"more than one runner can take this task and at least one of them is outside the runners your runner_view shows; " +
				"choose one you see with --runner or --host, or ask the operator to choose"
	}
	return protocol.OpenInteractiveStatus_RunnerChoiceHidden,
		"more than one runner can take this task and you may not see runners (runner_view); " +
			"a holder of runner_view, or the operator, has to choose one with --runner or --host"
}
