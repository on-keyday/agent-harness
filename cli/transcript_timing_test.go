package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func timingFixture() protocol.TranscriptTimingBody {
	s := uint64(time.Second)
	first := uint64(time.Date(2026, 12, 19, 1, 0, 0, 0, time.Local).UnixNano())
	var b protocol.TranscriptTimingBody
	b.SetAgent([]byte("claude"))
	b.SetSession([]byte("s1"))
	b.FirstNs, b.LastNs, b.ReadNs = first, first+120*s, first+125*s
	b.ToolNs, b.ModelNs, b.GapNs = 34*s, 16*s, 70*s
	b.Calls, b.OpenCalls, b.ToolsOmitted = 4, 1, 2
	var git, mk protocol.TranscriptTimingTool
	mk.SetName([]byte("Bash make"))
	mk.Count, mk.TotalNs = 1, 17*s
	git.SetName([]byte("Bash git\x1b[2J"))
	git.Count, git.TotalNs = 3, 7*s
	b.SetTools([]protocol.TranscriptTimingTool{mk, git})
	var c protocol.TranscriptTimingCall
	c.SetName([]byte("Bash"))
	c.StartNs, c.DurationNs = first+104*s, 16*s
	c.SetOpen(true)
	c.SetArgs([]byte("sleep 99\nsecond line\n3\n4\n5\n6"))
	c.ArgsSize = 900
	b.SetTop([]protocol.TranscriptTimingCall{c})
	return b
}

// The text every surface shows: the split with its shares of the span, the
// per-tool rows, the omitted count, the longest call with its start, open
// and cut marks and every line of what it was given, control characters
// dropped.
func TestRenderTranscriptTiming(t *testing.T) {
	var sb strings.Builder
	RenderTranscriptTiming(&sb, timingFixture(), "answered by another runner")
	out := sb.String()
	for _, want := range []string{
		"session claude s1\n",
		"span 2m0s, 2026-12-19 01:00:00 to 2026-12-19 01:02:00 (last entry 5.0s before the read)\n",
		"  tool      34.0s  28%  (4 calls, 1 without a result, counted to the last entry)\n",
		"  model     16.0s  13%",
		"  gap       1m10s  58%",
		"  Bash make       1    17.0s\n",
		"  Bash git[2J     3     7.0s\n",
		"  (2 more tools, each shorter)\n",
		"   1.    16.0s  Bash  2026-12-19 01:01:44  no result  (cut: 28B of 900B)\n      sleep 99\n      second line\n      3\n      4\n      … 2 more lines (`transcript time --json` has them)\n",
		"note: answered by another runner\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.ContainsRune(out, 0x1b) {
		t.Errorf("an escape reached the output")
	}
}

// An agent the helper does not measure says so, names the agent and prints
// no split: zeros would read as "no time spent".
func TestRenderTranscriptTimingUnsupported(t *testing.T) {
	var b protocol.TranscriptTimingBody
	b.SetAgent([]byte("kiro"))
	b.SetSession([]byte("k1"))
	b.Support = protocol.TranscriptTimingSupport_AgentUnsupported
	var sb strings.Builder
	RenderTranscriptTiming(&sb, b, "")
	out := sb.String()
	if !strings.Contains(out, "not measured: the runner's transcript helper does not read kiro's store for times") || strings.Contains(out, "tool ") {
		t.Fatalf("%s", out)
	}
	// A measured session with no open call still says so.
	m := timingFixture()
	m.OpenCalls = 0
	sb.Reset()
	RenderTranscriptTiming(&sb, m, "")
	if !strings.Contains(sb.String(), "(4 calls, 0 without a result)\n") {
		t.Fatalf("zero open calls hidden:\n%s", sb.String())
	}
	j := TranscriptTimingAsJSON(b, "")
	if j.Measured || j.Agent != "kiro" || j.Tools == nil || j.Top == nil {
		t.Fatalf("%+v", j)
	}
}

// A measured session with no timed entry says so, rather than a span from
// 1970.
func TestRenderTranscriptTimingNoTimes(t *testing.T) {
	var b protocol.TranscriptTimingBody
	b.SetAgent([]byte("claude"))
	b.SetSession([]byte("s0"))
	b.ReadNs = uint64(time.Now().UnixNano())
	var sb strings.Builder
	RenderTranscriptTiming(&sb, b, "")
	if out := sb.String(); !strings.Contains(out, "no entry of this session has a time") || strings.Contains(out, "before the read") {
		t.Fatalf("%s", out)
	}
}

// --json keeps every number exact and every list present.
func TestTranscriptTimingJSON(t *testing.T) {
	raw, err := json.Marshal(TranscriptTimingAsJSON(timingFixture(), ""))
	if err != nil {
		t.Fatal(err)
	}
	var back map[string]any
	_ = json.Unmarshal(raw, &back)
	for _, k := range []string{"agent", "session", "measured", "first_ns", "last_ns", "read_ns", "tool_ns", "model_ns", "gap_ns", "calls", "open_calls", "tools", "tools_omitted", "top", "note"} {
		if _, ok := back[k]; !ok {
			t.Errorf("no %q in %s", k, raw)
		}
	}
	j := TranscriptTimingAsJSON(timingFixture(), "")
	if !j.Measured || j.ToolNs != 34*uint64(time.Second) || len(j.Top) != 1 || !j.Top[0].Open || j.Top[0].ArgsSize != 900 {
		t.Fatalf("%+v", j)
	}
}
