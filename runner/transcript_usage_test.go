package runner

import (
	"fmt"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/runner/transcriptproto"
)

func usageReply(id string, n int) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":"2026-12-23T00:00:02Z","message":{"id":"%s","model":"m1","role":"assistant","content":[],"usage":{"input_tokens":%d,"output_tokens":%d,"cache_read_input_tokens":%d,"cache_creation_input_tokens":%d}}}`, id, n, n, n, n) + "\n"
}

const usageUser = `{"type":"user","timestamp":"2026-12-23T00:00:0%dZ","message":{"role":"user","content":"hi"}}` + "\n"

// Asked with no session, a task's own worktree answers for every session in
// it, a directory shared with other work only for the newest; one session
// when it is named; an unknown one is no_such_session.
func TestTranscriptUsageThroughTheHelper(t *testing.T) {
	f := newTranscriptFixture(t)
	f.claudeSession(t, f.worktree(), "s1", fmt.Sprintf(usageUser, 0)+usageReply("r1", 1))
	f.claudeSession(t, f.worktree(), "s2", fmt.Sprintf(usageUser, 5)+usageReply("r2", 10))
	ask := func(session string) *protocol.TranscriptUsageBody {
		t.Helper()
		res, rest := f.answer(t, f.req(protocol.TranscriptOp_Usage, session, ""))
		if res.Status != protocol.TranscriptStatus_Ok || res.Usage() == nil || len(rest) != 0 {
			t.Fatalf("status %v %q, %d bytes after", res.Status, res.Message, len(rest))
		}
		enc, err := res.Append(nil)
		if err != nil {
			t.Fatal(err)
		}
		var back protocol.TranscriptResult
		if err := back.DecodeExact(enc); err != nil || back.Usage() == nil {
			t.Fatalf("decoded %+v, %v", back, err)
		}
		return back.Usage()
	}
	b := ask("")
	if b.Support != protocol.UsageSupport_Measured || b.Shared() || b.Incomplete() || b.Cost.Present() || b.Total.Requests != 2 || b.Total.InputTokens != 11 ||
		len(b.Sessions) != 2 || string(b.Sessions[0].Session) != "s2" || len(b.Models) != 1 || string(b.Models[0].Model) != "m1" || b.Models[0].Counts.OutputTokens != 11 {
		t.Fatalf("own worktree: %+v", b)
	}
	if b := ask("s1"); b.Total.Requests != 1 || b.Total.CacheReadTokens != 1 || len(b.Sessions) != 1 {
		t.Fatalf("s1: %+v", b)
	}
	if res, _ := f.answer(t, f.req(protocol.TranscriptOp_Usage, "no-such", "")); res.Status != protocol.TranscriptStatus_NoSuchSession || res.Usage() == nil {
		t.Fatalf("unknown session: %v %q", res.Status, res.Message)
	}

	f.claudeSession(t, f.repo, "o1", fmt.Sprintf(usageUser, 0)+usageReply("q1", 1))
	r := f.req(protocol.TranscriptOp_Usage, "", "")
	r.SetModePresent(true)
	r.SetNoWorktree(true)
	res, _ := f.answer(t, r)
	if u := res.Usage(); res.Status != protocol.TranscriptStatus_Ok || !u.Shared() || len(u.Sessions) != 1 || u.Total.Requests != 1 {
		t.Fatalf("shared directory: %v %q %+v", res.Status, res.Message, u)
	}
}

func TestTranscriptUsageFromAnOldHelper(t *testing.T) {
	f := newTranscriptFixture(t)
	f.s.TranscriptHelper = fakeHelper(t, `echo '{"v":1,"status":"bad_request","message":"unknown op \"usage\""}'`+"\n")
	res, _ := f.answer(t, f.req(protocol.TranscriptOp_Usage, "", ""))
	if res.Status != protocol.TranscriptStatus_StoreError || !strings.Contains(string(res.Message), "predates `transcript usage`") || res.Usage() == nil {
		t.Fatalf("status %v %q", res.Status, res.Message)
	}
}

// The totals cover the rows left out; a cost missing for one session makes
// the sum partial; an agent that counts nothing is not zeros.
func TestTranscriptUsageBody(t *testing.T) {
	micro := func(v int64) *int64 { return &v }
	var ss []transcriptproto.UsageSession
	for i := range 70 {
		ss = append(ss, transcriptproto.UsageSession{Agent: "claude", ID: fmt.Sprint("s", i), CostMicroUSD: micro(10), Rows: []transcriptproto.UsageRow{
			{Model: fmt.Sprint("m", i), UsageTokens: transcriptproto.UsageTokens{Requests: 1, Output: uint64(i)}},
			{Model: "sub", Subagent: true, UsageTokens: transcriptproto.UsageTokens{Requests: 1, Output: 100}}}})
	}
	body := func(u *transcriptproto.Usage) protocol.TranscriptUsageBody {
		t.Helper()
		b, err := transcriptUsageBody(transcriptproto.Response{Usage: u}, false)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	b := body(&transcriptproto.Usage{Sessions: ss})
	if len(b.Sessions) != 64 || b.SessionsOmitted != 6 || string(b.Sessions[0].Session) != "s69" || len(b.Models) != 64 || b.ModelsOmitted != 7 ||
		string(b.Models[0].Model) != "sub" || !b.Models[0].Subagent() || b.Models[0].Counts.OutputTokens != 7000 ||
		b.Total.Requests != 140 || b.Total.OutputTokens != 69*70/2+7000 || b.Subagents.OutputTokens != 7000 ||
		!b.Cost.Present() || b.Cost.Partial() || b.Cost.MicroUsd != 700 || b.Incomplete() {
		t.Errorf("70 sessions: %+v", b)
	}
	kiro := transcriptproto.UsageSession{Agent: "kiro", ID: "k", Unsupported: true}
	noCost := transcriptproto.UsageSession{Agent: "codex", ID: "c", Rows: []transcriptproto.UsageRow{{UsageTokens: transcriptproto.UsageTokens{Requests: 1}}}}
	b = body(&transcriptproto.Usage{Sessions: []transcriptproto.UsageSession{ss[0], noCost, kiro}})
	if b.Support != protocol.UsageSupport_Measured || !b.Incomplete() || !b.Cost.Partial() || b.Sessions[0].Support != protocol.UsageSupport_AgentUnsupported {
		t.Errorf("mixed: %+v", b)
	}
	for what, u := range map[string]*transcriptproto.Usage{"an unmeasured session": {Sessions: []transcriptproto.UsageSession{ss[0], kiro}},
		"a session that did not read": {Sessions: ss[:1], Incomplete: true}} {
		if b := body(u); !b.Incomplete() || !b.Cost.Present() || !b.Cost.Partial() {
			t.Errorf("beside %s the cost reads as whole: %+v", what, b.Cost)
		}
	}
	long := transcriptproto.UsageSession{Agent: "codex", ID: strings.Repeat("x", 70_000), Rows: noCost.Rows}
	if b := body(&transcriptproto.Usage{Sessions: []transcriptproto.UsageSession{long, noCost}}); b.Total.Requests != 2 || len(b.Sessions[1].Session) != usageNameMax {
		t.Errorf("an overlong id: %+v", b.Total)
	}
	b = body(&transcriptproto.Usage{Sessions: []transcriptproto.UsageSession{kiro}})
	if b.Support != protocol.UsageSupport_AgentUnsupported || b.Cost.Present() || len(b.Sessions) != 1 {
		t.Errorf("kiro alone: %+v", b)
	}
	if _, err := transcriptUsageBody(transcriptproto.Response{}, false); err == nil {
		t.Error("a usage answer without its usage passed")
	}
}
