package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/runner/transcript"
	"github.com/on-keyday/agent-harness/runner/transcriptproto"
)

// transcriptHelperSelf, set in a child's environment, makes this test binary
// the transcript helper: it runs exactly what cmd/harness-transcript runs
// (transcript.Serve on its stdio), so the runner's tests go through a real
// helper process — the pipe, the exit, the body that follows the line —
// without building one.
const transcriptHelperSelf = "HARNESS_TEST_TRANSCRIPT_HELPER"

func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == argvAgent {
		runArgvAgent(os.Args[2], os.Args[3:])
	}
	if os.Getenv(transcriptHelperSelf) == "1" {
		if err := transcript.Serve(os.Stdin, os.Stdout, os.Getenv); err != nil {
			fmt.Fprintf(os.Stderr, "harness-transcript: %v\n", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// selfHelper is this test binary as a transcript helper path.
func selfHelper(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

// fakeHelper installs a shell script as the transcript helper.
func fakeHelper(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake")
	}
	p := filepath.Join(t.TempDir(), "harness-transcript")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// A helper that cannot be found, that dies before answering, or that speaks
// another protocol version is a store_error that says which and why — never
// an empty list.
func TestTranscriptHelperFailuresAreStoreErrors(t *testing.T) {
	for _, tc := range []struct {
		name, helper string
		want         []string
	}{
		{"missing", "/nonexistent/harness-transcript", []string{"transcript helper not found", "make build"}},
		{"dies", fakeHelper(t, "echo 'boom: no such thing' >&2\nexit 3\n"), []string{"no answer", "exit status 3", "boom: no such thing"}},
		{"not json", fakeHelper(t, "echo hello\n"), []string{"not JSON"}},
		{"another version", fakeHelper(t, `echo '{"v":99,"status":"ok"}'`+"\n"), []string{"protocol version 99"}},
	} {
		f := newTranscriptFixture(t)
		f.s.TranscriptHelper = tc.helper
		res, rest := f.answer(t, f.req(protocol.TranscriptOp_Sessions, "", ""))
		if res.Status != protocol.TranscriptStatus_StoreError || len(rest) != 0 {
			t.Errorf("%s: status %v, %d bytes; want store_error", tc.name, res.Status, len(rest))
		}
		for _, w := range tc.want {
			if !strings.Contains(string(res.Message), w) {
				t.Errorf("%s: message %q lacks %q", tc.name, res.Message, w)
			}
		}
	}
}

// A status this runner does not know is the helper's fault, not the store's.
func TestTranscriptHelperUnknownStatusIsInternalError(t *testing.T) {
	f := newTranscriptFixture(t)
	f.s.TranscriptHelper = fakeHelper(t, `echo '{"v":1,"status":"sideways","message":"m"}'`+"\n")
	res, _ := f.answer(t, f.req(protocol.TranscriptOp_Files, "s1", ""))
	if res.Status != protocol.TranscriptStatus_InternalError || !strings.Contains(string(res.Message), "sideways") {
		t.Fatalf("status %v %q", res.Status, res.Message)
	}
}

// A get whose bytes end before the size the helper announced fails the
// transfer: the header already said ok, so a short stream is the only signal
// left, and the copy must not report success.
func TestTranscriptHelperShortBodyFailsTheTransfer(t *testing.T) {
	f := newTranscriptFixture(t)
	f.s.TranscriptHelper = fakeHelper(t, `printf '{"v":1,"status":"ok","size":10}\nabc'`+"\n")
	var buf bytes.Buffer
	err := f.s.writeTranscriptAnswer(context.Background(), f.req(protocol.TranscriptOp_Get, "s1", "f"), &buf)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("err %v, want io.ErrUnexpectedEOF", err)
	}
}

// Profiles that name only kinds the helper does not know answer as a runner
// with no store at all did when the stores were its own.
func TestTranscriptOnlyUnknownKindsNamesTheRestart(t *testing.T) {
	f := newTranscriptFixture(t)
	ps, err := NewProfileSet(AgentProfile{Name: "claude", Bin: "claude", TranscriptStore: "nope"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.s.Profiles = ps
	res, _ := f.answer(t, f.req(protocol.TranscriptOp_Sessions, "", ""))
	if res.Status != protocol.TranscriptStatus_StoreError || string(res.Message) != noTranscriptStoreMsg {
		t.Fatalf("status %v %q", res.Status, res.Message)
	}
}

// The startup check asks the helper which kinds it knows.
func TestTranscriptHelperKinds(t *testing.T) {
	t.Setenv(transcriptHelperSelf, "1") // the child inherits this process's environment
	got, err := TranscriptHelperKinds(context.Background(), selfHelper(t))
	if err != nil || strings.Join(got, ",") != strings.Join(transcript.Kinds, ",") {
		t.Fatalf("kinds %v err %v, want %v", got, err, transcript.Kinds)
	}
}

// An empty --transcript-helper is harness-transcript beside agent-runner.
func TestResolveTranscriptHelperDefaultIsBesideTheRunner(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(filepath.Dir(exe), TranscriptHelperName+exeSuffix)
	var le *exec.Error // compared by its field: the message quotes the path, doubling a Windows one's backslashes
	if _, err := ResolveTranscriptHelper(""); !errors.As(err, &le) || le.Name != want {
		t.Fatalf("err %v, want one naming %s (no helper sits beside the test binary)", err, want)
	}
	if got, err := ResolveTranscriptHelper(exe); err != nil || got != exe {
		t.Fatalf("configured: %q %v", got, err)
	}
}

// messagesReq is a messages request for the fixture's task.
func (f *transcriptFixture) messagesReq(session string, last uint16, roles ...protocol.TranscriptRole) *protocol.RunnerTranscriptRequest {
	r := f.req(protocol.TranscriptOp_Messages, session, "")
	var p protocol.TranscriptMessagesParams
	p.Last = last
	for _, role := range roles {
		for _, x := range transcriptRoles {
			if x.role == role {
				x.set(&p.Roles)
			}
		}
	}
	r.SetMessages(p)
	return r
}

// A messages request goes through the helper and comes back as the wire's
// messages body: the newest session when none is named, the roles asked for.
func TestTranscriptMessagesThroughTheHelper(t *testing.T) {
	f := newTranscriptFixture(t)
	f.claudeSession(t, f.worktree(), "s1",
		`{"type":"user","message":{"role":"user","content":"hi"}}`+"\n"+
			`{"type":"assistant","timestamp":"2026-11-14T00:00:05Z","message":{"role":"assistant","content":[{"type":"text","text":"HELLO"},{"type":"tool_use","name":"bash","input":{"command":"ls"}}]}}`+"\n")
	res, rest := f.answer(t, f.messagesReq("", 1, protocol.TranscriptRole_Assistant))
	b := res.Messages()
	if res.Status != protocol.TranscriptStatus_Ok || b == nil || len(rest) != 0 {
		t.Fatalf("status %v %q, %d bytes after", res.Status, res.Message, len(rest))
	}
	if string(b.Session) != "s1" || string(b.Agent) != "claude" || len(b.Messages) != 1 ||
		b.Messages[0].Role != protocol.TranscriptRole_Assistant || string(b.Messages[0].Text) != "HELLO" || b.Messages[0].TimeNs == 0 {
		t.Fatalf("body %+v", b)
	}
	res, _ = f.answer(t, f.messagesReq("s1", 10))
	var got []string
	for _, m := range res.Messages().Messages {
		got = append(got, m.Role.String()+":"+string(m.Name))
	}
	if strings.Join(got, ",") != "User:,Assistant:,ToolUse:bash" {
		t.Fatalf("every role: %v", got)
	}
}

// A helper built before the messages op answers it bad_request; the runner
// says the helper needs rebuilding, and no runner restart.
func TestTranscriptMessagesFromAnOldHelper(t *testing.T) {
	f := newTranscriptFixture(t)
	f.s.TranscriptHelper = fakeHelper(t, `echo '{"v":1,"status":"bad_request","message":"unknown op \"messages\""}'`+"\n")
	res, _ := f.answer(t, f.messagesReq("", 1, protocol.TranscriptRole_Assistant))
	if res.Status != protocol.TranscriptStatus_StoreError || !strings.Contains(string(res.Message), "predates") || res.Messages() == nil {
		t.Fatalf("status %v %q", res.Status, res.Message)
	}
}

// The runner's role table and the helper's roles are the same list in the
// same order: the wire enum, the names the helper speaks, and the bits.
func TestTranscriptRolesMatchTheHelper(t *testing.T) {
	if len(transcriptRoles) != len(transcript.Roles) {
		t.Fatalf("%d roles here, %d in the helper", len(transcriptRoles), len(transcript.Roles))
	}
	for i, r := range transcriptRoles {
		if r.name != transcript.Roles[i] || int(r.role) != i {
			t.Fatalf("role %d: %v %q, helper %q", i, r.role, r.name, transcript.Roles[i])
		}
		var bits protocol.TranscriptRoles
		r.set(&bits)
		for j, o := range transcriptRoles {
			if o.in(&bits) != (i == j) {
				t.Fatalf("setting %s's bit reads as %s: %v", r.name, o.name, o.in(&bits))
			}
		}
	}
}

// timingReq is a timing request for the fixture's task.
func (f *transcriptFixture) timingReq(session string, top uint16) *protocol.RunnerTranscriptRequest {
	r := f.req(protocol.TranscriptOp_Timing, session, "")
	r.SetTiming(protocol.TranscriptTimingParams{Top: top})
	return r
}

// A timing request goes through the helper and comes back as the wire's
// timing body: the newest session when none is named, the calls the helper
// measured with what they were given, and the top the caller asked for.
func TestTranscriptTimingThroughTheHelper(t *testing.T) {
	f := newTranscriptFixture(t)
	f.claudeSession(t, f.worktree(), "s1",
		`{"type":"user","timestamp":"2026-11-14T00:00:00Z","message":{"role":"user","content":"hi"}}`+"\n"+
			`{"type":"assistant","timestamp":"2026-11-14T00:00:02Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"u1","name":"Bash","input":{"command":"git fetch"}}]}}`+"\n"+
			`{"type":"user","timestamp":"2026-11-14T00:00:09Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"u1","content":"ok"}]}}`+"\n"+
			`{"type":"assistant","timestamp":"2026-11-14T00:00:10Z","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}`+"\n")
	res, rest := f.answer(t, f.timingReq("", 5))
	b := res.Timing()
	if res.Status != protocol.TranscriptStatus_Ok || b == nil || len(rest) != 0 {
		t.Fatalf("status %v %q, %d bytes after", res.Status, res.Message, len(rest))
	}
	sec := uint64(time.Second)
	if string(b.Session) != "s1" || string(b.Agent) != "claude" || b.Support != protocol.TranscriptTimingSupport_Measured ||
		b.ToolNs != 7*sec || b.ModelNs != 3*sec || b.GapNs != 0 || b.LastNs-b.FirstNs != 10*sec || b.Calls != 1 || b.ReadNs == 0 {
		t.Fatalf("body %+v", b)
	}
	if len(b.Tools) != 1 || string(b.Tools[0].Name) != "Bash git" || b.Tools[0].TotalNs != 7*sec ||
		len(b.Top) != 1 || string(b.Top[0].Args) != "git fetch" || b.Top[0].DurationNs != 7*sec || b.Top[0].Open() {
		t.Fatalf("rows %+v / %+v", b.Tools, b.Top)
	}
	// It encodes, and decodes back the same (the stream carries it).
	enc, err := res.Append(nil)
	if err != nil {
		t.Fatal(err)
	}
	var back protocol.TranscriptResult
	if err := back.DecodeExact(enc); err != nil || back.Timing() == nil || back.Timing().ToolNs != 7*sec {
		t.Fatalf("decoded %+v, %v", back, err)
	}
	if res, _ := f.answer(t, f.timingReq("s1", 0)); res.Timing() == nil || len(res.Timing().Top) != 0 || res.Timing().Calls != 1 {
		t.Fatalf("top 0: %+v", res)
	}
	// An unknown session is the helper's no_such_session, with the empty
	// timing arm, not an internal error (found live on a dummy harness).
	res, _ = f.answer(t, f.timingReq("no-such", 1))
	if res.Status != protocol.TranscriptStatus_NoSuchSession || res.Timing() == nil {
		t.Fatalf("unknown session: %v %q", res.Status, res.Message)
	}
}

// A helper built before the timing op answers it bad_request; the runner
// says the helper needs rebuilding, and no runner restart.
func TestTranscriptTimingFromAnOldHelper(t *testing.T) {
	f := newTranscriptFixture(t)
	f.s.TranscriptHelper = fakeHelper(t, `echo '{"v":1,"status":"bad_request","message":"unknown op \"timing\""}'`+"\n")
	res, _ := f.answer(t, f.timingReq("", 1))
	if res.Status != protocol.TranscriptStatus_StoreError || !strings.Contains(string(res.Message), "predates `transcript time`") || res.Timing() == nil {
		t.Fatalf("status %v %q", res.Status, res.Message)
	}
}

// The runner refuses a helper answer past the wire's bounds rather than
// cutting it, and passes an unmeasured agent through as such.
func TestTranscriptTimingBodyBounds(t *testing.T) {
	big := &transcriptproto.Timing{Tools: make([]transcriptproto.TimingTool, transcriptproto.TimingMaxTools+1)}
	if _, err := transcriptTimingBody(transcriptproto.Response{Timing: big}); err == nil {
		t.Fatal("65 tool rows passed")
	}
	if _, err := transcriptTimingBody(transcriptproto.Response{}); err == nil {
		t.Fatal("a timing answer without its timing passed")
	}
	b, err := transcriptTimingBody(transcriptproto.Response{Agent: "kiro", Session: "k", Timing: &transcriptproto.Timing{Unsupported: true, ReadNs: 5}})
	if err != nil || b.Support != protocol.TranscriptTimingSupport_AgentUnsupported || string(b.Agent) != "kiro" || b.ReadNs != 5 {
		t.Fatalf("%+v %v", b, err)
	}
	ok, err := transcriptTimingBody(transcriptproto.Response{Timing: &transcriptproto.Timing{Top: []transcriptproto.TimingCall{{Name: "x", Args: "a"}}}})
	if err != nil || len(ok.Top) != 1 {
		t.Fatalf("one call: %+v %v", ok, err)
	}
}
