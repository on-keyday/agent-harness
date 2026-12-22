package runner

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/runner/transcriptproto"
)

// The tokens a task's sessions used (issue 4da8d0ab,
// docs/superpowers/specs/2026-12-23-task-token-usage-design.md): the
// transcript helper reads the sessions, this sums its answer for the wire.

// The rows one usage answer lists; its totals cover the rest too.
const (
	usageMaxModels   = 64
	usageMaxSessions = 64
	usageModelMax    = 128 // bytes of a model's name
	usageNameMax     = 255 // of an agent's, and of a session's id
)

func wireTokens(t transcriptproto.UsageTokens) protocol.TokenCounts {
	return protocol.TokenCounts{Requests: t.Requests, InputTokens: t.Input, OutputTokens: t.Output,
		CacheReadTokens: t.CacheRead, CacheCreationTokens: t.CacheCreation}
}

// usageSum is one session's counts: all of them, and its subagents' part.
func usageSum(s transcriptproto.UsageSession) (total, subagents transcriptproto.UsageTokens) {
	for _, r := range s.Rows {
		total.Add(r.UsageTokens)
		if r.Subagent {
			subagents.Add(r.UsageTokens)
		}
	}
	return total, subagents
}

func wireCost(micro *int64, partial bool) protocol.ReportedCost {
	var c protocol.ReportedCost
	if micro != nil {
		c.SetPresent(true)
		c.SetPartial(partial)
		c.MicroUsd = uint64(max(*micro, 0))
	}
	return c
}

// usageTotals is several sessions' use together.
type usageTotals struct {
	measured         bool // at least one session's agent records counts
	incomplete       bool // at least one's does not
	total, subagents transcriptproto.UsageTokens
	cost             protocol.ReportedCost // partial when a session with tokens reported none, or part
}

// sumUsage adds sessions up; holes says something else of the reading is missing.
func sumUsage(sessions []transcriptproto.UsageSession, holes bool) usageTotals {
	var (
		u             = usageTotals{incomplete: holes}
		cost          int64
		seen, missing bool
	)
	for _, s := range sessions {
		if s.Unsupported {
			u.incomplete = true
			continue
		}
		u.measured = true
		t, sub := usageSum(s)
		u.total.Add(t)
		u.subagents.Add(sub)
		if s.CostMicroUSD != nil {
			seen = true
			cost += *s.CostMicroUSD
			missing = missing || s.CostPartial
		} else if t != (transcriptproto.UsageTokens{}) {
			missing = true
		}
	}
	if seen {
		u.cost = wireCost(&cost, missing || u.incomplete)
	}
	return u
}

// transcriptUsageBody is a helper's usage answer as the wire carries it.
func transcriptUsageBody(resp transcriptproto.Response, shared bool) (protocol.TranscriptUsageBody, error) {
	var b protocol.TranscriptUsageBody
	u := resp.Usage
	if u == nil {
		return b, fmt.Errorf("the transcript helper answered a usage request without its usage")
	}
	type model struct {
		agent, name string
		subagent    bool
	}
	var (
		models   = map[model]transcriptproto.UsageTokens{}
		sessions []protocol.TranscriptUsageSession
		all      = sumUsage(u.Sessions, u.Incomplete)
	)
	for _, s := range slices.Backward(u.Sessions) {
		var row protocol.TranscriptUsageSession
		// Names are the agents' own; one cut short does not cost the answer.
		row.SetAgent([]byte(s.Agent[:min(len(s.Agent), usageNameMax)]))
		row.SetSession([]byte(s.ID[:min(len(s.ID), usageNameMax)]))
		if s.Unsupported {
			row.Support = protocol.UsageSupport_AgentUnsupported
			sessions = append(sessions, row)
			continue
		}
		t, _ := usageSum(s)
		for _, r := range s.Rows {
			k := model{s.Agent, r.Model, r.Subagent}
			m := models[k]
			m.Add(r.UsageTokens)
			models[k] = m
		}
		row.Counts, row.Cost = wireTokens(t), wireCost(s.CostMicroUSD, s.CostPartial)
		sessions = append(sessions, row)
	}
	if !all.measured {
		b.Support = protocol.UsageSupport_AgentUnsupported
	}
	b.SetShared(shared)
	b.SetIncomplete(all.incomplete)
	b.ReadNs = uint64(max(u.ReadNs, 0))
	b.Total, b.Subagents, b.Cost = wireTokens(all.total), wireTokens(all.subagents), all.cost

	keys := make([]model, 0, len(models))
	for k := range models {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(x, y model) int {
		sub := func(m model) int {
			if m.subagent {
				return 1
			}
			return 0
		}
		return cmp.Or(cmp.Compare(models[y].Output, models[x].Output), cmp.Compare(x.agent, y.agent), cmp.Compare(x.name, y.name), cmp.Compare(sub(x), sub(y)))
	})
	n := min(len(keys), usageMaxModels)
	b.ModelsOmitted = uint32(len(keys) - n)
	rows := make([]protocol.TranscriptUsageModel, 0, n)
	for _, k := range keys[:n] {
		var row protocol.TranscriptUsageModel
		row.SetAgent([]byte(k.agent))
		row.SetModel([]byte(k.name[:min(len(k.name), usageModelMax)]))
		row.SetSubagent(k.subagent)
		row.Counts = wireTokens(models[k])
		rows = append(rows, row)
	}
	b.SetModels(rows)
	m := min(len(sessions), usageMaxSessions)
	b.SessionsOmitted = uint32(len(sessions) - m)
	b.SetSessions(sessions[:m])
	return b, nil
}
