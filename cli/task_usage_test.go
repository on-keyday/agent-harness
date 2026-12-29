package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// What a task used reads as a number only when it was measured: each other
// status is a word, and no report at all is nothing in a row.
func TestTaskUsageWords(t *testing.T) {
	measured := protocol.TaskUsageInfo{Status: protocol.TaskUsageStatus_Measured, ReportedAt: 5,
		Total:     protocol.TokenCounts{Requests: 34, InputTokens: 12_000, OutputTokens: 45_000, CacheReadTokens: 1_100_000, CacheCreationTokens: 60_000},
		Subagents: protocol.TokenCounts{Requests: 2, InputTokens: 100}}
	part := measured
	part.SetIncomplete(true)
	part.Cost.SetPresent(true)
	part.Cost.SetPartial(true)
	part.Cost.MicroUsd = 1_230_000
	for _, c := range []struct {
		u          protocol.TaskUsageInfo
		row, lines string
		json       string
	}{
		{protocol.TaskUsageInfo{}, "", "not reported", `"status":"unreported","incomplete":false,"total":null,"subagents":null,"cost":null`},
		{measured, "1.22M", "1.22M in 34 calls: input 12.0k, output 45.0k,|cache read 1.10M, cache write 60.0k|of it by subagents 100 in 2 calls|cost not reported by the agent", `"total_tokens":1217000`},
		{part, "1.22M+", "1.22M in 34 calls: input 12.0k, output 45.0k,|cache read 1.10M, cache write 60.0k|of it by subagents 100 in 2 calls|incomplete: some of the task's use is not in this|cost $1.23+ as the agent reported it, for a part", `"cost":{"micro_usd":1230000,"partial":true}`},
		{protocol.TaskUsageInfo{Status: protocol.TaskUsageStatus_Measured}, "0", "0 in 0 calls: input 0, output 0,|cache read 0, cache write 0|cost not reported by the agent", `"total_tokens":0`},
		{protocol.TaskUsageInfo{Status: protocol.TaskUsageStatus_AgentUnsupported}, "n/a", "not measured: its agent records no token counts", `"status":"agent_unsupported","incomplete":false,"total":null`},
		{protocol.TaskUsageInfo{Status: protocol.TaskUsageStatus_SharedDirectory}, "shared", "not measured: its directory is shared with other work", `"status":"shared_directory"`},
		{protocol.TaskUsageInfo{Status: protocol.TaskUsageStatus_Withheld}, "withheld", "withheld", `"status":"withheld"`},
	} {
		ti := protocol.TaskInfo{Kind: protocol.TaskKind_Interactive, StartedAt: 1, Usage: c.u}
		if got := TaskTokens(c.u); got != c.row {
			t.Errorf("%v: row %q, want %q", c.u.Status, got, c.row)
		}
		if got := strings.Join(TaskUsageLines(&ti), "|"); got != c.lines {
			t.Errorf("%v: lines\n%s\nwant\n%s", c.u.Status, got, c.lines)
		}
		b, err := json.Marshal(newTaskJSON(&ti, nil))
		if err != nil || !strings.Contains(string(b), c.json) {
			t.Errorf("%v: json lacks %s: %v\n%s", c.u.Status, c.json, err, b)
		}
		line := taskLine(ti, nil, 0, nil, nil)
		if want := "  tok=" + c.row; (c.row != "") != strings.Contains(line, "tok=") || c.row != "" && !strings.Contains(line, want+" ") {
			t.Errorf("%v: ls row %q", c.u.Status, line)
		}
	}
	if l := TaskUsageLines(&protocol.TaskInfo{Kind: protocol.TaskKind_Interactive}); l != nil {
		t.Errorf("a task that never started: %q", l)
	}
}
