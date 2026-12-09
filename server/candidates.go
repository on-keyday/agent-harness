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

// hiddenChoice answers an ambiguous open for a caller without runner_view
// (runner-view spec §5.3, D4, D5): profile_required with the profile names
// when the request named none and the combos offer several, else
// runner_choice_hidden. Neither message names a runner, a host, a root or a
// connection; the profile names are the agent kinds the fleet runs.
func hiddenChoice(combos []interactiveCombo, profileNamed bool) (protocol.OpenInteractiveStatus, string) {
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
	return protocol.OpenInteractiveStatus_RunnerChoiceHidden,
		"more than one runner can take this task and you may not see runners (runner_view); " +
			"a holder of runner_view, or the operator, has to choose one with --runner or --host"
}
