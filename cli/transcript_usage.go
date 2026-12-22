package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// The tokens a task used (`transcript usage`, issue 4da8d0ab): the runner's
// transcript helper sums the counts the agents write to their transcripts.
// docs/superpowers/specs/2026-12-23-task-token-usage-design.md.

// transcriptUsageVerb names `transcript usage` in its errors.
const transcriptUsageVerb = "usage"

// TranscriptUsage asks the task's runner for the tokens the task used: every
// session in its own worktree, or session alone. The note is otherRunnerNote
// when another runner answered, and the stores that could not be read.
func (c *Client) TranscriptUsage(ctx context.Context, taskIDHex, session string) (protocol.TranscriptUsageBody, string, error) {
	if err := CheckTranscriptNames(session, ""); err != nil {
		return protocol.TranscriptUsageBody{}, "", err
	}
	tid, err := parseTaskIDHex(taskIDHex)
	if err != nil {
		return protocol.TranscriptUsageBody{}, "", err
	}
	body := protocol.TranscriptUsageRequest{TaskId: tid}
	body.SetSession([]byte(session))
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_TranscriptUsage}}
	req.SetTranscriptUsage(body)
	res, note, err := c.transcriptRoundTrip(ctx, transcriptUsageVerb, req, io.Discard)
	if err != nil {
		return protocol.TranscriptUsageBody{}, "", err
	}
	b := res.Usage()
	if b == nil {
		return protocol.TranscriptUsageBody{}, note, fmt.Errorf("transcript %s: an answer without its usage", transcriptUsageVerb)
	}
	return *b, joinNotes(note, string(res.Message)), nil
}

// CompactTokens is a token count in at most five characters: exact below a
// thousand, else three digits with k, M, G or T (SI, not binary).
func CompactTokens(n uint64) string {
	if n < 1000 {
		return fmt.Sprint(n)
	}
	v, units := float64(n), "kMGT"
	for i := range units {
		if v /= 1000; v < 999.5 || i == len(units)-1 {
			prec := 0
			if v < 9.995 {
				prec = 2
			} else if v < 99.95 {
				prec = 1
			}
			return fmt.Sprintf("%.*f%c", prec, v, units[i])
		}
	}
	return "" // not reached
}

// SumTokens is every token of c: the four counts do not overlap.
func SumTokens(c protocol.TokenCounts) uint64 {
	return c.InputTokens + c.OutputTokens + c.CacheReadTokens + c.CacheCreationTokens
}

// CostText is a cost an agent reported, "" when it reported none.
func CostText(c protocol.ReportedCost) string {
	if !c.Present() {
		return ""
	}
	s := fmt.Sprintf("$%.2f", float64(c.MicroUsd)/1e6)
	if c.MicroUsd > 0 && c.MicroUsd < 10_000 {
		s = fmt.Sprintf("$%.4f", float64(c.MicroUsd)/1e6)
	}
	if c.Partial() {
		s += "+"
	}
	return s
}

// usageCostLine says the reported cost in full. A total covering a part is
// what the agent left out, not an estimate of the harness's.
func usageCostLine(c protocol.ReportedCost) string {
	switch {
	case !c.Present():
		return "cost: not reported by the agent"
	case c.Partial():
		return "cost: " + CostText(c) + "  (as the agent reported it, for a part of these tokens)"
	}
	return "cost: " + CostText(c) + "  (as the agent reported it)"
}

// RenderTranscriptUsage writes a usage answer as every surface shows it.
func RenderTranscriptUsage(w io.Writer, b protocol.TranscriptUsageBody, note string) {
	defer func() {
		if note != "" {
			fmt.Fprintln(w, "note: "+TerminalSafe(note))
		}
	}()
	n := len(b.Sessions) + int(b.SessionsOmitted)
	what := fmt.Sprintf("%d sessions", n)
	if n == 1 {
		what = "1 session"
	}
	if b.Shared() {
		what += " (the directory is shared with other work: only the session last written, or the one named, is read)"
	}
	fmt.Fprintln(w, what)
	if b.Support == protocol.UsageSupport_AgentUnsupported {
		var agents []string
		for _, s := range b.Sessions {
			if a := TerminalSafe(string(s.Agent)); len(agents) == 0 || agents[len(agents)-1] != a {
				agents = append(agents, a)
			}
		}
		fmt.Fprintf(w, "not measured: %s records no token counts\n", strings.Join(agents, ", "))
		return
	}

	type line struct {
		name string
		c    protocol.TokenCounts
	}
	var models, sessions []line
	for _, m := range b.Models {
		name := string(m.Model)
		if name == "" {
			name = "(model not named)"
		}
		if m.Subagent() {
			name += " (subagent)"
		}
		models = append(models, line{string(m.Agent) + " " + name, m.Counts})
	}
	unmeasured := map[int]bool{}
	for i, s := range b.Sessions {
		name := string(s.Agent) + " " + string(s.Session)
		if c := CostText(s.Cost); c != "" {
			name += " " + c
		}
		unmeasured[i] = s.Support == protocol.UsageSupport_AgentUnsupported
		sessions = append(sessions, line{name, s.Counts})
	}
	width := len("of it by subagents")
	for _, l := range append(append([]line{}, models...), sessions...) {
		width = max(width, len(TerminalSafe(l.name)))
	}
	row := func(l line) {
		fmt.Fprintf(w, "  %-*s %6d %7s %7s %7s %7s %7s\n", width, TerminalSafe(l.name), l.c.Requests, CompactTokens(SumTokens(l.c)),
			CompactTokens(l.c.InputTokens), CompactTokens(l.c.OutputTokens), CompactTokens(l.c.CacheReadTokens), CompactTokens(l.c.CacheCreationTokens))
	}
	fmt.Fprintf(w, "  %-*s %6s %7s %7s %7s %7s %7s\n", width, "", "calls", "tokens", "input", "output", "cache-r", "cache-w")
	row(line{"total", b.Total})
	row(line{"of it by subagents", b.Subagents})
	if b.Incomplete() {
		fmt.Fprintln(w, "incomplete: a session or a store is not in this total")
	}
	fmt.Fprintln(w, usageCostLine(b.Cost))
	fmt.Fprintln(w, "by model:")
	for _, l := range models {
		row(l)
	}
	if b.ModelsOmitted > 0 {
		fmt.Fprintf(w, "  (%d more, each with less output)\n", b.ModelsOmitted)
	}
	fmt.Fprintln(w, "by session, the last first:")
	for i, l := range sessions {
		if unmeasured[i] {
			fmt.Fprintf(w, "  %-*s not measured: this agent records no token counts\n", width, TerminalSafe(l.name))
			continue
		}
		row(l)
	}
	if b.SessionsOmitted > 0 {
		fmt.Fprintf(w, "  (%d more sessions, in the total)\n", b.SessionsOmitted)
	}
}

// TokenCountsJSON is one row's exact counts. The four *_tokens do not
// overlap; total_tokens is their sum.
type TokenCountsJSON struct {
	Requests            uint64 `json:"requests"`
	InputTokens         uint64 `json:"input_tokens"`
	OutputTokens        uint64 `json:"output_tokens"`
	CacheReadTokens     uint64 `json:"cache_read_tokens"`
	CacheCreationTokens uint64 `json:"cache_creation_tokens"`
	TotalTokens         uint64 `json:"total_tokens"`
}

func tokenCountsJSON(c protocol.TokenCounts) TokenCountsJSON {
	return TokenCountsJSON{c.Requests, c.InputTokens, c.OutputTokens, c.CacheReadTokens, c.CacheCreationTokens, SumTokens(c)}
}

// ReportedCostJSON is a cost an agent reported; null where it reported none.
type ReportedCostJSON struct {
	MicroUSD uint64 `json:"micro_usd"`
	Partial  bool   `json:"partial"`
}

func reportedCostJSON(c protocol.ReportedCost) *ReportedCostJSON {
	if !c.Present() {
		return nil
	}
	return &ReportedCostJSON{MicroUSD: c.MicroUsd, Partial: c.Partial()}
}

// TranscriptUsageJSON is `transcript usage --json`. measured false: total and
// subagents are null, not zeros.
type TranscriptUsageJSON struct {
	Measured        bool                         `json:"measured"`
	Incomplete      bool                         `json:"incomplete"`
	Shared          bool                         `json:"shared"`
	ReadNs          uint64                       `json:"read_ns"`
	Total           *TokenCountsJSON             `json:"total"`
	Subagents       *TokenCountsJSON             `json:"subagents"`
	Cost            *ReportedCostJSON            `json:"cost"`
	Models          []TranscriptUsageModelJSON   `json:"models"`
	ModelsOmitted   uint32                       `json:"models_omitted"`
	Sessions        []TranscriptUsageSessionJSON `json:"sessions"`
	SessionsOmitted uint32                       `json:"sessions_omitted"`
	Note            string                       `json:"note"`
}

type TranscriptUsageModelJSON struct {
	Agent    string `json:"agent"`
	Model    string `json:"model"`
	Subagent bool   `json:"subagent"`
	TokenCountsJSON
}

type TranscriptUsageSessionJSON struct {
	Agent   string            `json:"agent"`
	Session string            `json:"session"`
	Counts  *TokenCountsJSON  `json:"counts"`
	Cost    *ReportedCostJSON `json:"cost"`
}

// TranscriptUsageAsJSON is b as `transcript usage --json` writes it.
func TranscriptUsageAsJSON(b protocol.TranscriptUsageBody, note string) TranscriptUsageJSON {
	j := TranscriptUsageJSON{
		Measured: b.Support == protocol.UsageSupport_Measured, Incomplete: b.Incomplete(), Shared: b.Shared(), ReadNs: b.ReadNs,
		Cost: reportedCostJSON(b.Cost), ModelsOmitted: b.ModelsOmitted, SessionsOmitted: b.SessionsOmitted, Note: note,
		Models: []TranscriptUsageModelJSON{}, Sessions: []TranscriptUsageSessionJSON{},
	}
	if j.Measured {
		total, sub := tokenCountsJSON(b.Total), tokenCountsJSON(b.Subagents)
		j.Total, j.Subagents = &total, &sub
	}
	for _, m := range b.Models {
		j.Models = append(j.Models, TranscriptUsageModelJSON{string(m.Agent), string(m.Model), m.Subagent(), tokenCountsJSON(m.Counts)})
	}
	for _, s := range b.Sessions {
		row := TranscriptUsageSessionJSON{Agent: string(s.Agent), Session: string(s.Session), Cost: reportedCostJSON(s.Cost)}
		if s.Support == protocol.UsageSupport_Measured {
			c := tokenCountsJSON(s.Counts)
			row.Counts = &c
		}
		j.Sessions = append(j.Sessions, row)
	}
	return j
}

// TranscriptUsageWith prints `transcript usage` on c.
func TranscriptUsageWith(ctx context.Context, c *Client, taskIDHex, session string, asJSON bool, out io.Writer) error {
	b, note, err := c.TranscriptUsage(ctx, taskIDHex, session)
	if err != nil {
		return err
	}
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(TranscriptUsageAsJSON(b, note))
	}
	RenderTranscriptUsage(out, b, note)
	return nil
}

// TranscriptUsage is `transcript usage` for the CLI, on a fresh connection.
func TranscriptUsage(ctx context.Context, peerCID objproto.ConnectionID, taskIDHex, session string, asJSON bool, out io.Writer) error {
	return transcriptDial(ctx, peerCID, func(c *Client) error {
		return TranscriptUsageWith(ctx, c, taskIDHex, session, asJSON, out)
	})
}

// UsageText is a task's usage as the task details show it: read once when
// the details open and again when they are refreshed, never polled.
type UsageText struct {
	Text string
	At   time.Time // when it was fetched (this client's clock)
}

// TranscriptUsageText reads a task's usage for its details.
func TranscriptUsageText(ctx context.Context, c *Client, taskIDHex string) (UsageText, error) {
	b, note, err := c.TranscriptUsage(ctx, taskIDHex, "")
	ut := UsageText{At: time.Now()}
	if err != nil {
		return ut, err
	}
	var sb strings.Builder
	RenderTranscriptUsage(&sb, b, note)
	ut.Text = strings.TrimRight(sb.String(), "\n")
	return ut, nil
}

// UsageHeader is the label line every task-details surface puts above the
// text.
func (t UsageText) UsageHeader() string {
	return "tokens (fetched " + t.At.Local().Format("15:04:05") + ", transcript usage)"
}
