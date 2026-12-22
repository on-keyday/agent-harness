package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func TestCompactTokens(t *testing.T) {
	for n, want := range map[uint64]string{
		0: "0", 7: "7", 999: "999", 1000: "1.00k", 9_994: "9.99k", 9_996: "10.0k", 12_345: "12.3k", 99_960: "100k",
		999_499: "999k", 999_600: "1.00M", 3_000_000_000: "3.00G", 12_000_000_000_000_000: "12000T",
	} {
		if got := CompactTokens(n); got != want {
			t.Errorf("CompactTokens(%d) = %q, want %q", n, got, want)
		}
	}
}

func usageFixture() protocol.TranscriptUsageBody {
	counts := func(n uint64) protocol.TokenCounts {
		return protocol.TokenCounts{Requests: n, InputTokens: n * 10, OutputTokens: n * 100, CacheReadTokens: n * 1000, CacheCreationTokens: n * 10000}
	}
	cost := func(micro uint64, partial bool) (c protocol.ReportedCost) {
		c.SetPresent(true)
		c.SetPartial(partial)
		c.MicroUsd = micro
		return c
	}
	b := protocol.TranscriptUsageBody{ReadNs: 5, Total: counts(3), Subagents: counts(1), Cost: cost(1_234_567, true), ModelsOmitted: 2, SessionsOmitted: 4}
	b.SetIncomplete(true)
	var own, sub protocol.TranscriptUsageModel
	own.SetAgent([]byte("claude"))
	own.SetModel([]byte("m\x1b[31m1"))
	own.Counts = counts(2)
	sub.SetAgent([]byte("agy"))
	sub.SetSubagent(true)
	sub.Counts = counts(1)
	b.SetModels([]protocol.TranscriptUsageModel{own, sub})
	var s1, s2 protocol.TranscriptUsageSession
	s1.SetAgent([]byte("claude"))
	s1.SetSession([]byte("s1"))
	s1.Counts, s1.Cost = counts(3), cost(1_234_567, false)
	s2.SetAgent([]byte("kiro"))
	s2.SetSession([]byte("k1"))
	s2.Support = protocol.UsageSupport_AgentUnsupported
	b.SetSessions([]protocol.TranscriptUsageSession{s1, s2})
	return b
}

func TestRenderTranscriptUsage(t *testing.T) {
	var sb strings.Builder
	RenderTranscriptUsage(&sb, usageFixture(), "unavailable: x")
	want := `6 sessions
                                  calls  tokens   input  output cache-r cache-w
  total                               3   33.3k      30     300   3.00k   30.0k
  of it by subagents                  1   11.1k      10     100   1.00k   10.0k
incomplete: a session or a store is not in this total
cost: $1.23+  (as the agent reported it, for a part of these tokens)
by model:
  claude m[31m1                       2   22.2k      20     200   2.00k   20.0k
  agy (model not named) (subagent)      1   11.1k      10     100   1.00k   10.0k
  (2 more, each with less output)
by session, the last first:
  claude s1 $1.23                     3   33.3k      30     300   3.00k   30.0k
  kiro k1                          not measured: this agent records no token counts
  (4 more sessions, in the total)
note: unavailable: x
`
	if got := sb.String(); squeeze(got) != squeeze(want) {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// squeeze makes the columns' width not the subject of the comparison.
func squeeze(s string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		out = append(out, strings.Join(strings.Fields(l), " "))
	}
	return strings.Join(out, "\n")
}

// Not measured is said as that on every form: no zeros, no cost.
func TestTranscriptUsageNotMeasured(t *testing.T) {
	b := usageFixture()
	b.SetSessions(b.Sessions[1:])
	b.SessionsOmitted, b.Support = 0, protocol.UsageSupport_AgentUnsupported
	b.Total, b.Subagents, b.Cost = protocol.TokenCounts{}, protocol.TokenCounts{}, protocol.ReportedCost{}
	b.SetModels(nil)
	var sb strings.Builder
	RenderTranscriptUsage(&sb, b, "")
	if got := sb.String(); got != "1 session\nnot measured: kiro records no token counts\n" {
		t.Errorf("text %q", got)
	}
	raw, err := json.Marshal(TranscriptUsageAsJSON(b, ""))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"measured":false`, `"total":null`, `"subagents":null`, `"cost":null`, `"models":[]`, `"counts":null`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("JSON lacks %s: %s", want, raw)
		}
	}
}

func TestTranscriptUsageJSON(t *testing.T) {
	raw, err := json.Marshal(TranscriptUsageAsJSON(usageFixture(), "n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"measured":true,"incomplete":true,"shared":false,"read_ns":5`,
		`"total":{"requests":3,"input_tokens":30,"output_tokens":300,"cache_read_tokens":3000,"cache_creation_tokens":30000,"total_tokens":33330}`,
		`"cost":{"micro_usd":1234567,"partial":true}`,
		`"model":"","subagent":true,"requests":1`,
		`"sessions_omitted":4,"note":"n"`,
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("JSON lacks %s:\n%s", want, raw)
		}
	}
}

// A cost of zero is one the agent reported; none is not a cost.
func TestCostText(t *testing.T) {
	var c protocol.ReportedCost
	if got := CostText(c); got != "" {
		t.Errorf("not reported: %q", got)
	}
	c.SetPresent(true)
	for micro, want := range map[uint64]string{0: "$0.00", 4_200: "$0.0042", 12_345_678: "$12.35"} {
		if c.MicroUsd = micro; CostText(c) != want {
			t.Errorf("%d: %q, want %q", micro, CostText(c), want)
		}
	}
}
