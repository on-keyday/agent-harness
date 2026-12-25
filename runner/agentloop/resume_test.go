//go:build linux

package agentloop

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/streamagent"
	"github.com/on-keyday/agent-harness/runner/transcript"
	"github.com/on-keyday/agent-harness/runner/transcriptproto"
)

func (s *session) records() []string {
	logs, _ := filepath.Glob(filepath.Join(s.home, "state/harness/harness-agent/*.jsonl"))
	return logs
}

// end waits for Run to return, not only for the exit line, which comes before
// the record is let go: after an ordinary end the harness resumes nothing before
// the process is gone. TestResumeWaitsForTheOneBeforeToLeave has the other ends.
func (s *session) end() *streamagent.Exit {
	s.t.Helper()
	must(s.t, s.in.Finish(streamagent.Finish{}))
	x := s.exit()
	<-s.done
	return x
}

const waitingNote = "waiting up to"

// untilWaiting returns once s waits for the one before it to leave.
func (s *session) untilWaiting() {
	s.t.Helper()
	timeout := time.After(30 * time.Second)
	for !strings.Contains(s.errOut.String(), waitingNote) {
		select {
		case <-s.done:
			s.t.Fatalf("it ended without waiting: %v", s.err)
		case <-timeout:
			s.t.Fatal("it never waited")
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func contents(t *testing.T, body []byte) (roles []string, all string) {
	for _, m := range messagesOf(t, body) {
		roles = append(roles, m.Role)
		all += string(m.Content) + "\n"
	}
	return roles, all
}

func TestResume(t *testing.T) {
	files := map[string]string{"shot.png": string(png), "AGENTS.md": "house rules"}
	f := newFakeProvider(t, callTools(tcall{"read", obj{"path": "shot.png"}}), say("first answer"))
	s := startSession(t, f, sessionOpts{prompt: "first question", files: files})
	s.turnEnd()
	s.end()
	before := messagesOf(t, f.requests()[1])

	f = newFakeProvider(t, say("second answer"))
	s = startSession(t, f, sessionOpts{resume: s, prompt: "second question"})
	if e := s.turnEnd(); e.IsError {
		t.Fatalf("%+v %s", e, dump(s.seen))
	}
	if x := s.end(); x.Code != 0 {
		t.Fatalf("%+v", x)
	}
	body := f.requests()[0]
	checkShape(t, body)
	got := messagesOf(t, body)
	// What went before is sent as it was: text, calls, reasoning and image.
	for i, m := range before {
		a, _ := json.Marshal(m)
		b, _ := json.Marshal(got[i])
		if string(a) != string(b) {
			t.Errorf("message %d was %s, is %s", i, a, b)
		}
	}
	tail := got[len(before):]
	if len(tail) != 3 || !strings.Contains(string(tail[0].Content), "first answer") || !strings.Contains(string(tail[1].Content), "was resumed") || string(tail[2].Content) != `"second question"` {
		t.Errorf("tail %+v", tail)
	}
	// The operator sees the earlier conversation, marked, before the new turn,
	// and not what the repository put in.
	var replayed string
	live := false
	for _, m := range s.seen {
		if m.Event == nil {
			continue
		}
		if m.Event.Replay {
			if live {
				t.Error("a replayed event after a live one")
			}
			replayed += string(m.Event.Kind) + " " + m.Event.Tool + m.Event.Text + "\n"
		} else {
			live = true
		}
	}
	for _, w := range []string{"user_text first question", "tool_start read", "tool_end read", "text first answer", "── resumed ──"} {
		if !strings.Contains(replayed, w) {
			t.Errorf("no %q in the replay:\n%s", w, replayed)
		}
	}
	if strings.Contains(replayed, "house rules") {
		t.Errorf("replayed: %s", replayed)
	}
	if n := len(s.records()); n != 1 {
		t.Errorf("%d records", n)
	}
	// And once more, from a record that was resumed.
	f = newFakeProvider(t, say("third"))
	s = startSession(t, f, sessionOpts{resume: s, prompt: "third question"})
	s.turnEnd()
	if _, all := contents(t, f.requests()[0]); !strings.Contains(all, "first question") || !strings.Contains(all, "second answer") || strings.Count(all, "house rules") != 1 {
		t.Errorf("third: %s", all)
	}
	// The first resume's note is the loop's, not shown as what a user said.
	shown := s.text(streamagent.EventUserText)
	if !strings.Contains(shown, "second question") || strings.Contains(shown, "was resumed") {
		t.Errorf("shown as the user's: %s", shown)
	}
}

// A loop that was killed leaves a call without its answer and half a line.
func TestResumeAfterAKill(t *testing.T) {
	f := newFakeProvider(t, callTools(tcall{"shell", obj{"command": "true"}}, tcall{"shell", obj{"command": "echo two"}}), say("done"))
	s := startSession(t, f, sessionOpts{prompt: "go"})
	s.turnEnd()
	s.end()
	path := s.records()[0]
	b, err := os.ReadFile(path)
	must(t, err)
	i := strings.LastIndex(string(b), `"role":"tool"`) // the second answer
	must(t, os.WriteFile(path, b[:i], 0o600))

	for _, q := range []string{"again", "and again"} { // the cut line stays in the record
		f = newFakeProvider(t, say("ok"))
		s = startSession(t, f, sessionOpts{resume: s, prompt: q})
		if e := s.turnEnd(); e.IsError {
			t.Fatalf("%+v %s", e, dump(s.seen))
		}
		s.end()
		ms := messagesOf(t, f.requests()[0])
		_, all := contents(t, f.requests()[0])
		var ids []string
		for i, m := range ms {
			if len(m.ToolCalls) == 2 {
				ids = []string{ms[i+1].ToolCallID, ms[i+2].ToolCallID}
			}
		}
		if len(ids) != 2 || ids[0] != "c0" || ids[1] != "c1" || strings.Count(all, noResultNote) != 1 || !strings.Contains(all, q) {
			t.Errorf("answers %v in %s", ids, all)
		}
		if !strings.Contains(s.text(streamagent.EventError), "1 lines of the conversation's record") {
			t.Errorf("not said: %s", s.text(streamagent.EventError))
		}
	}
}

func TestResumeCountsWhatWasSpent(t *testing.T) {
	f := newFakeProvider(t, say("one")) // $0.01
	s := startSession(t, f, sessionOpts{prompt: "go"})
	s.turnEnd()
	s.end()
	for _, c := range []struct {
		ceiling float64
		asked   int
	}{{0.01, 0}, {0.02, 1}} {
		f = newFakeProvider(t, say("two"))
		s = startSession(t, f, sessionOpts{resume: s, prompt: "go", config: obj{"max_session_cost_usd": c.ceiling}})
		if e := s.turnEnd(); e.IsError != (c.asked == 0) || len(f.requests()) != c.asked {
			t.Errorf("under $%v: %+v, %d requests", c.ceiling, e, len(f.requests()))
		}
		s.end()
	}
}

func TestResumeUnderAnotherModel(t *testing.T) {
	f := newFakeProvider(t, callTools(tcall{"shell", obj{"command": "true"}}), say("ok"))
	s := startSession(t, f, sessionOpts{prompt: "go"})
	s.turnEnd()
	s.end()
	for _, c := range []struct {
		model string
		keeps bool
	}{{"vendor/model", true}, {"vendor/other", false}} {
		f = newFakeProvider(t, say("ok"))
		s = startSession(t, f, sessionOpts{resume: s, prompt: "go", config: obj{"model": c.model}})
		s.turnEnd()
		s.end()
		if b := string(f.requests()[0]); strings.Contains(b, `"reasoning_details"`) != c.keeps || !strings.Contains(b, "The model behind you is "+c.model+".") || strings.Count(b, "The model behind you") != 1 {
			t.Errorf("%s: %s", c.model, b)
		}
	}
}

func TestResumeKeepsRefusedImagesOut(t *testing.T) {
	f := newFakeProvider(t, callTools(tcall{"read", obj{"path": "shot.png"}}), fail(400, `{"error":{"code":400,"message":"bad image"}}`), say("went on"))
	s := startSession(t, f, sessionOpts{prompt: "go", files: map[string]string{"shot.png": string(png)}})
	s.turnEnd()
	s.end()
	f = newFakeProvider(t, say("ok"))
	s = startSession(t, f, sessionOpts{resume: s, prompt: "go"})
	s.turnEnd()
	if b := string(f.requests()[0]); strings.Contains(b, "data:image/") || !strings.Contains(b, "left out") {
		t.Errorf("%s", b)
	}
}

// A task can be resumed while the process before it is still ending.
func TestResumeWaitsForTheOneBeforeToLeave(t *testing.T) {
	f := newFakeProvider(t, say("first answer"))
	before := startSession(t, f, sessionOpts{child: "lingers", prompt: "first question"})
	before.turnEnd()
	must(t, before.in.Finish(streamagent.Finish{}))

	f = newFakeProvider(t, say("second answer"))
	s := startSession(t, f, sessionOpts{resume: before, prompt: "second question", wait: time.Minute})
	s.untilWaiting()
	must(t, os.WriteFile(filepath.Join(before.dir, "leave"), nil, 0o600))
	if e := s.turnEnd(); e.IsError {
		t.Fatalf("%+v %s", e, dump(s.seen))
	}
	if _, all := contents(t, f.requests()[0]); !strings.Contains(all, "first answer") || !strings.Contains(all, "second question") {
		t.Errorf("sent %s", all)
	}
	if x := before.exit(); x.Code != 0 {
		t.Errorf("the one before: %+v", x)
	}
	if n := len(s.records()); n != 1 {
		t.Errorf("%d records", n)
	}
}

func TestResumeStoppedWhileItWaits(t *testing.T) {
	f := newFakeProvider(t, say("one"))
	live := startSession(t, f, sessionOpts{prompt: "go"})
	live.turnEnd()
	s := startSession(t, f, sessionOpts{resume: live, prompt: "go", wait: time.Hour})
	s.untilWaiting()
	s.cancel()
	if x := s.exit(); x.Code != 1 || !strings.Contains(x.Err, "context canceled") {
		t.Errorf("%+v", x)
	}
}

func TestResumeRefusals(t *testing.T) {
	refused := func(s *session, f *fakeProvider, want string) {
		t.Helper()
		if x := s.exit(); x.Code != 1 || !strings.Contains(x.Err, want) || len(f.requests()) != 0 {
			t.Errorf("exit %+v, want %q", x, want)
		}
	}
	f := newFakeProvider(t, say("one"))
	live := startSession(t, f, sessionOpts{prompt: "remember this"})
	live.turnEnd()

	// While it runs, nobody else writes to it; the wait ends in the refusal.
	f2 := newFakeProvider(t, say("never"))
	second := startSession(t, f2, sessionOpts{resume: live, prompt: "go", wait: 300 * time.Millisecond})
	refused(second, f2, "still in this conversation")
	if !strings.Contains(second.errOut.String(), waitingNote) {
		t.Error("refused without a wait")
	}
	live.end()

	// Another task's conversation is not this one's.
	path := live.records()[0]
	other := filepath.Join(filepath.Dir(path), strings.Replace(filepath.Base(path), "00112233-", "0011223344-", 1))
	must(t, os.Rename(path, other))
	refused(startSession(t, f2, sessionOpts{resume: live, prompt: "go"}), f2, "no conversation of this task")
	must(t, os.Rename(other, path))

	// A later start that ended before anything was said is passed over.
	empty := filepath.Join(filepath.Dir(path), "00112233-99990101T000000Z-1.jsonl")
	must(t, os.WriteFile(empty, []byte(`{"kind":"session","session":{"dir":"/","model":"vendor/model"}}`+"\n"), 0o600))
	f = newFakeProvider(t, say("two"))
	s := startSession(t, f, sessionOpts{resume: live, prompt: "go"})
	s.turnEnd()
	if !strings.Contains(string(f.requests()[0]), "remember this") {
		t.Errorf("%s", f.requests()[0])
	}
}

// What the loop writes is what `transcript` reads.
func TestTheTranscriptStoreReadsTheRecord(t *testing.T) {
	files := map[string]string{"shot.png": string(png), "AGENTS.md": "house rules"}
	f := newFakeProvider(t, callTools(tcall{"read", obj{"path": "shot.png"}}), say("first answer"))
	s := startSession(t, f, sessionOpts{prompt: "first question", files: files})
	s.turnEnd()
	s.end()
	f = newFakeProvider(t, say("second answer"))
	s = startSession(t, f, sessionOpts{resume: s, prompt: "second question"})
	s.turnEnd()
	// The replay shows no note as the user's either.
	if shown := s.text(streamagent.EventUserText); strings.Contains(shown, "The images the tools") {
		t.Errorf("shown as the user's: %s", shown)
	}
	s.end()

	stores := []transcriptproto.Store{{Kind: "harness-agent"}}
	st, err := transcript.New("harness-agent", os.Getenv, "")
	must(t, err)
	ss, err := st.Sessions(s.dir)
	must(t, err)
	if len(ss) != 1 {
		t.Fatalf("%d sessions", len(ss))
	}
	var got []string
	must(t, st.EachMessage(s.dir, ss[0].ID, func(m transcript.Message) {
		if m.Time.IsZero() {
			t.Errorf("no time on %+v", m)
		}
		if m.Text != "" {
			got = append(got, m.Role+" "+m.Name)
		}
	}))
	if want := "user |thinking |tool_use read|tool_result read|assistant |user |assistant "; strings.Join(got, "|") != want {
		t.Errorf("got  %s\nwant %s", strings.Join(got, "|"), want)
	}
	req, _ := json.Marshal(transcriptproto.Request{V: transcriptproto.Version, Op: transcriptproto.OpUsage, Dir: s.dir, Stores: stores})
	var out bytes.Buffer
	must(t, transcript.Serve(bytes.NewReader(append(req, '\n')), &out, os.Getenv))
	var resp transcriptproto.Response
	must(t, json.Unmarshal(out.Bytes(), &resp))
	u := resp.Usage
	if u == nil || len(u.Sessions) != 1 || len(u.Sessions[0].Rows) != 1 {
		t.Fatalf("usage %s", out.Bytes())
	}
	r := u.Sessions[0].Rows[0]
	if r.Model != "vendor/model" || r.Requests != 3 || r.Input != 3*60 || r.CacheRead != 3*40 || r.Output != 30 || u.Sessions[0].CostMicroUSD == nil {
		t.Errorf("%+v", u.Sessions[0])
	}
}
