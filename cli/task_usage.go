package cli

import (
	"fmt"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// TaskInfo.usage in words, one wording for every surface: what the task's
// agents used in tokens, as its runner last read it from their transcripts.

// TaskTokens is the usage in at most eight characters, for a list's row:
// every token the task used, with "+" when some of its use is not in it;
// "n/a" when its agents record no counts, "shared" when its directory is
// shared with other work, "withheld" for a row that is not the caller's to
// read; "" when no runner has reported. Never 0 for a use that is unknown.
func TaskTokens(u protocol.TaskUsageInfo) string {
	switch u.Status {
	case protocol.TaskUsageStatus_Measured:
		s := CompactTokens(SumTokens(u.Total))
		if u.Incomplete() {
			s += "+"
		}
		return s
	case protocol.TaskUsageStatus_AgentUnsupported:
		return "n/a"
	case protocol.TaskUsageStatus_SharedDirectory:
		return "shared"
	case protocol.TaskUsageStatus_Withheld:
		return "withheld"
	}
	return ""
}

// TaskUsageLines is the usage in full, for a task's detail: the total with
// its parts, then the cost, each short enough for an 80-cell popup. A status that has no numbers says why. nil for a
// task that has not started and has no reading.
func TaskUsageLines(t *protocol.TaskInfo) []string {
	u := t.Usage
	switch u.Status {
	case protocol.TaskUsageStatus_Measured:
		c := u.Total
		out := []string{
			fmt.Sprintf("%s in %d calls: input %s, output %s,", CompactTokens(SumTokens(c)), c.Requests, CompactTokens(c.InputTokens), CompactTokens(c.OutputTokens)),
			fmt.Sprintf("cache read %s, cache write %s", CompactTokens(c.CacheReadTokens), CompactTokens(c.CacheCreationTokens)),
		}
		if u.Subagents != (protocol.TokenCounts{}) {
			out = append(out, fmt.Sprintf("of it by subagents %s in %d calls", CompactTokens(SumTokens(u.Subagents)), u.Subagents.Requests))
		}
		if u.Incomplete() {
			out = append(out, "incomplete: some of the task's use is not in this")
		}
		switch cost := CostText(u.Cost); {
		case cost == "":
			return append(out, "cost not reported by the agent")
		case u.Cost.Partial():
			return append(out, "cost "+cost+" as the agent reported it, for a part")
		default:
			return append(out, "cost "+cost+" as the agent reported it")
		}
	case protocol.TaskUsageStatus_AgentUnsupported:
		return []string{"not measured: its agent records no token counts"}
	case protocol.TaskUsageStatus_SharedDirectory:
		return []string{"not measured: its directory is shared with other work"}
	case protocol.TaskUsageStatus_Withheld:
		return []string{"withheld"}
	}
	if t.StartedAt == 0 || t.Kind == protocol.TaskKind_Credential {
		return nil
	}
	return []string{"not reported"}
}

// TaskUsageJSON is TaskInfo.usage in `ls --json`. status is the wire's word:
// unreported, measured, agent_unsupported, shared_directory or withheld;
// total and subagents are null unless it is measured, and cost where no agent
// reported one.
type TaskUsageJSON struct {
	Status       string            `json:"status"`
	Incomplete   bool              `json:"incomplete"`
	Total        *TokenCountsJSON  `json:"total"`
	Subagents    *TokenCountsJSON  `json:"subagents"`
	Cost         *ReportedCostJSON `json:"cost"`
	ReportedAtNs uint64            `json:"reported_at_ns"` // the server's clock; 0 when unreported
}

func taskUsageJSON(u protocol.TaskUsageInfo) TaskUsageJSON {
	j := TaskUsageJSON{Status: EnumWireName(u.Status.String()), Incomplete: u.Incomplete(), Cost: reportedCostJSON(u.Cost), ReportedAtNs: u.ReportedAt}
	if u.Status == protocol.TaskUsageStatus_Measured {
		total, sub := tokenCountsJSON(u.Total), tokenCountsJSON(u.Subagents)
		j.Total, j.Subagents = &total, &sub
	}
	return j
}
