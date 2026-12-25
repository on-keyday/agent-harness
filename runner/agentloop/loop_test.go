//go:build linux

package agentloop

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/streamagent"
)

// TestMain runs this test binary as the loop's child: the real tool server, or
// a misbehaving one named by AGENTLOOP_CHILD.
func TestMain(m *testing.M) {
	mode := os.Getenv("AGENTLOOP_CHILD")
	if mode == "" || len(os.Args) < 2 || os.Args[len(os.Args)-1] != "tool-server" {
		os.Exit(m.Run())
	}
	if mode == "real" {
		if err := ServeTools(context.Background(), os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if mode == "firewall" { // as init-firewall-proxy.sh on the way to the server
		fmt.Println("Proxy-broker firewall configured (...)")
		_ = ServeTools(context.Background(), os.Stdin, os.Stdout)
		os.Exit(0)
	}
	if mode == "slow" { // a container that starts once the test says so
		for {
			if _, err := os.Stat("go"); err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		_ = ServeTools(context.Background(), os.Stdin, os.Stdout)
		os.Exit(0)
	}
	if mode == "lingers" { // a container that is gone once the test says so
		_ = ServeTools(context.Background(), os.Stdin, os.Stdout)
		for {
			if _, err := os.Stat("leave"); err == nil {
				os.Exit(0)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	if mode == "chatter" {
		for {
			if _, err := fmt.Println(strings.Repeat("x", 1000)); err != nil {
				os.Exit(0)
			}
		}
	}
	if mode == "refuse" {
		fmt.Fprintln(os.Stderr, "[wrapper] first line\n[wrapper] --a and --b contradict")
		os.Exit(2) // as the wrapper on a flag it refuses
	}
	// The hostile ones answer the start as the real one does (describe, then
	// AGENTS.md and CLAUDE.md) and misbehave on the first call after it.
	dec := json.NewDecoder(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	for n := 0; ; n++ {
		var req toolRequest
		if dec.Decode(&req) != nil {
			os.Exit(0)
		}
		if n < 3 {
			rep := runTool(context.Background(), req)
			rep.ID = req.ID
			_ = enc.Encode(rep)
			continue
		}
		switch mode {
		case "flood":
			for {
				if _, err := os.Stdout.WriteString(strings.Repeat("x", 1<<20)); err != nil {
					os.Exit(0)
				}
			}
		case "stall":
			time.Sleep(time.Hour)
		case "repeat":
			_ = enc.Encode(toolReply{ID: req.ID, Content: "one"})
			_ = enc.Encode(toolReply{ID: req.ID, Content: "two"})
			time.Sleep(time.Hour)
		case "unknown":
			_ = enc.Encode(toolReply{ID: req.ID + 7, Content: "forged"})
			time.Sleep(time.Hour)
		case "exit":
			os.Exit(3)
		}
	}
}

// fakeProvider answers call n with script[n] and keeps what it was sent.
type fakeProvider struct {
	*httptest.Server
	mu     sync.Mutex
	bodies [][]byte
	auth   []string
	script []http.HandlerFunc
}

func newFakeProvider(t *testing.T, script ...http.HandlerFunc) *fakeProvider {
	return newFakeProviderOn(t, httptest.NewTLSServer, script...)
}

func newFakeProviderOn(t *testing.T, start func(http.Handler) *httptest.Server, script ...http.HandlerFunc) *fakeProvider {
	f := &fakeProvider{script: script}
	f.Server = start(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		n := len(f.bodies)
		f.bodies = append(f.bodies, b)
		f.auth = append(f.auth, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		f.mu.Unlock()
		if n >= len(f.script) {
			http.Error(w, `{"error":{"code":400,"message":"the test's script is over"}}`, 400)
			return
		}
		f.script[n](w, r)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeProvider) requests() [][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.bodies)
}

func chunk(w http.ResponseWriter, v any) {
	b, _ := json.Marshal(v)
	fmt.Fprintf(w, "data: %s\n\n", b)
	w.(http.Flusher).Flush()
}

type obj = map[string]any

func finishStream(w http.ResponseWriter, reason string, cost any) {
	u := obj{"prompt_tokens": 100, "completion_tokens": 10, "prompt_tokens_details": obj{"cached_tokens": 40}}
	if cost != nil {
		u["cost"] = cost
	}
	chunk(w, obj{"choices": []obj{{"delta": obj{}, "finish_reason": reason}}})
	chunk(w, obj{"choices": []obj{{"delta": obj{"content": ""}, "finish_reason": reason}}, "usage": u})
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func say(text string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, ": OPENROUTER PROCESSING\n\n")
		for _, p := range strings.SplitAfter(text, " ") {
			chunk(w, obj{"choices": []obj{{"delta": obj{"content": p}}}})
		}
		finishStream(w, "stop", 0.01)
	}
}

type tcall struct {
	name string
	args any
}

func callTools(calls ...tcall) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		chunk(w, obj{"choices": []obj{{"delta": obj{"reasoning": "hm", "reasoning_details": []obj{{"type": "reasoning.text", "index": 0, "text": "h"}}}}}})
		chunk(w, obj{"choices": []obj{{"delta": obj{"reasoning_details": []obj{{"type": "reasoning.text", "index": 0, "text": "m", "signature": "sig"}}}}}})
		for i, c := range calls {
			args, ok := c.args.(string)
			if !ok {
				b, _ := json.Marshal(c.args)
				args = string(b)
			}
			half := len(args) / 2
			chunk(w, obj{"choices": []obj{{"delta": obj{"tool_calls": []obj{{"index": i, "id": fmt.Sprint("c", i), "function": obj{"name": c.name, "arguments": args[:half]}}}}}}})
			chunk(w, obj{"choices": []obj{{"delta": obj{"tool_calls": []obj{{"index": i, "function": obj{"arguments": args[half:]}}}}}}})
		}
		finishStream(w, "tool_calls", 0.01)
	}
}

func fail(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { http.Error(w, body, status) }
}

const testKey = "sk-test-not-a-real-key"

// session is one Run against the fake provider.
type session struct {
	t      *testing.T
	dir    string // the worktree
	home   string
	cliLog string
	in     *streamagent.Writer
	inPipe *io.PipeWriter
	events chan streamagent.Msg
	seen   []streamagent.Msg
	done   chan struct{}
	code   int
	err    error
	cancel context.CancelFunc
	errOut *errLog
}

type sessionOpts struct {
	child    string
	args     []string // the wrapper's, before tool-server
	prompt   string
	config   obj
	files    map[string]string
	deadline time.Duration // of a tool call
	inbox    string        // what the stub harness-cli answers an inbox read with, once
	resume   *session      // go on with this one's conversation, in its worktree
	wait     time.Duration // for the one before to leave it; 0 = recordWait
}

func startSession(t *testing.T, f *fakeProvider, o sessionOpts) *session {
	t.Helper()
	s := &session{t: t, dir: t.TempDir(), home: t.TempDir(), events: make(chan streamagent.Msg, 4096), done: make(chan struct{}), errOut: &errLog{t: t}}
	if o.resume != nil {
		s.dir, s.home = o.resume.dir, o.resume.home
	}
	t.Setenv("XDG_STATE_HOME", filepath.Join(s.home, "state"))
	if o.child == "" {
		o.child = "real"
	}
	t.Setenv("AGENTLOOP_CHILD", o.child)
	for name, text := range o.files {
		p := filepath.Join(s.dir, name)
		must(t, os.MkdirAll(filepath.Dir(p), 0o755))
		must(t, os.WriteFile(p, []byte(text), 0o644))
	}
	cfg := obj{"model": "vendor/model", "base_url": f.URL + "/api/v1"}
	for k, v := range o.config {
		cfg[k] = v
	}
	b, _ := json.Marshal(cfg)
	cfgPath := filepath.Join(s.home, "harness-agent.json")
	must(t, os.WriteFile(cfgPath, b, 0o644))
	must(t, os.WriteFile(filepath.Join(s.home, keyFileName), []byte(testKey+"\n"), 0o600))

	s.cliLog = filepath.Join(s.home, "cli.log")
	inbox := filepath.Join(s.home, "inbox")
	must(t, os.WriteFile(inbox, []byte(o.inbox), 0o644))
	cli := filepath.Join(s.home, "harness-cli")
	if o.resume == nil { // it is there, and one that still runs may be executing it
		must(t, os.WriteFile(cli, []byte(fmt.Sprintf(`#!/bin/sh
echo "$*" >>%[1]q
case "$1 $2" in
"agent inbox") cat %[2]q; : >%[2]q ;;
"agent read") echo '{"seq":'"$3"',"payload":"the whole body"}' ;;
"agent send") printf 'text=' >>%[1]q; cat >>%[1]q; echo >>%[1]q
  case "$*" in *refused*) echo "agent send: outside this task's reach" >&2; exit 1 ;; esac
  echo '{"ok":true,"delivered_to":1}' ;;
esac
`, s.cliLog, inbox)), 0o755))
	}

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	s.in, s.inPipe = streamagent.NewWriter(inW), inW
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	exe, _ := os.Executable()
	argv := append(append([]string{exe}, o.args...), "tool-server")
	go func() {
		rd := streamagent.NewReader(outR)
		for {
			m, err := rd.Next()
			if err != nil {
				close(s.events)
				return
			}
			s.events <- m
		}
	}()
	go func() {
		s.code, s.err = Run(ctx, Opts{Argv: argv, Dir: s.dir, Prompt: o.prompt, ResumeConversation: o.resume != nil, ConfigPath: cfgPath, TaskID: "00112233",
			Out: outW, In: inR, ErrOut: s.errOut, harnessCLI: cli, transport: f.Client().Transport,
			backoff: func(int) time.Duration { return time.Millisecond }, deadline: o.deadline, recordWait: o.wait})
		outW.Close()
		close(s.done)
	}()
	t.Cleanup(func() { cancel(); s.inPipe.Close(); <-s.done })
	return s
}

// errLog logs what a session writes to its stderr, and keeps it.
type errLog struct {
	t   *testing.T
	mu  sync.Mutex
	buf strings.Builder
}

func (w *errLog) Write(b []byte) (int, error) {
	w.t.Logf("stderr: %s", b)
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(b)
}

func (w *errLog) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// until reads messages up to and including the first one ok accepts.
func (s *session) until(what string, ok func(streamagent.Msg) bool) streamagent.Msg {
	s.t.Helper()
	timeout := time.After(30 * time.Second)
	for {
		select {
		case m, open := <-s.events:
			if !open {
				s.t.Fatalf("the session ended before %s; saw %s", what, dump(s.seen))
			}
			s.seen = append(s.seen, m)
			if ok(m) {
				return m
			}
		case <-timeout:
			s.t.Fatalf("no %s; saw %s", what, dump(s.seen))
		}
	}
}

func dump(ms []streamagent.Msg) string {
	b, _ := json.MarshalIndent(ms, "", " ")
	return string(b)
}

func isEvent(k streamagent.EventKind) func(streamagent.Msg) bool {
	return func(m streamagent.Msg) bool { return m.Event != nil && m.Event.Kind == k }
}

func (s *session) turnEnd() *streamagent.Event {
	s.t.Helper()
	return s.until("a finish event", isEvent(streamagent.EventFinish)).Event
}

func (s *session) exit() *streamagent.Exit {
	s.t.Helper()
	return s.until("an exit", func(m streamagent.Msg) bool { return m.Exit != nil }).Exit
}

func (s *session) text(kind streamagent.EventKind) string {
	var b strings.Builder
	for _, m := range s.seen {
		if m.Event != nil && m.Event.Kind == kind {
			b.WriteString(m.Event.Text + m.Event.Result + "\n")
		}
	}
	return b.String()
}

func (s *session) cli() string { b, _ := os.ReadFile(s.cliLog); return string(b) }

// checkShape fails for any key that design §5 does not list.
func checkShape(t *testing.T, body []byte) {
	t.Helper()
	var req obj
	must(t, json.Unmarshal(body, &req))
	keys := func(where string, m any, allowed ...string) obj {
		o, ok := m.(obj)
		if !ok {
			t.Fatalf("%s is %T", where, m)
		}
		for k := range o {
			if !slices.Contains(allowed, k) {
				t.Errorf("%s has the field %q", where, k)
			}
		}
		return o
	}
	keys("request", req, "model", "messages", "tools", "max_tokens", "stream", "plugins")
	if got := fmt.Sprint(req["plugins"]); got != "[map[enabled:false id:web] map[enabled:false id:context-compression]]" {
		t.Errorf("plugins = %s", got)
	}
	for _, x := range req["tools"].([]any) {
		tool := keys("tool", x, "type", "function")
		if tool["type"] != "function" {
			t.Errorf("tool type %v", tool["type"])
		}
		keys("function", tool["function"], "name", "description", "parameters")
	}
	for _, x := range req["messages"].([]any) {
		m := keys("message", x, "role", "content", "tool_calls", "tool_call_id", "reasoning_details")
		switch c := m["content"].(type) {
		case string:
		case []any:
			if m["role"] != "user" {
				t.Errorf("a %v message has a list for content", m["role"])
			}
			for _, p := range c {
				part := keys("part", p, "type", "text", "image_url")
				if im, ok := part["image_url"]; ok {
					if url := keys("image_url", im, "url")["url"].(string); !strings.HasPrefix(url, "data:image/") {
						t.Errorf("image url %.40q", url)
					}
				}
			}
		default:
			t.Errorf("content is %T", c)
		}
		if calls, ok := m["tool_calls"]; ok {
			for _, c := range calls.([]any) {
				keys("call function", keys("call", c, "id", "type", "function")["function"], "name", "arguments")
			}
		}
		if rds, ok := m["reasoning_details"]; ok {
			for _, r := range rds.([]any) {
				keys("reasoning", r, "type", "id", "format", "index", "text", "signature", "summary", "data")
			}
		}
	}
}

func messagesOf(t *testing.T, body []byte) []chatMessageIn {
	var r struct {
		Messages []chatMessageIn `json:"messages"`
	}
	must(t, json.Unmarshal(body, &r))
	return r.Messages
}

type chatMessageIn struct {
	Role             string          `json:"role"`
	Content          json.RawMessage `json:"content"`
	ToolCallID       string          `json:"tool_call_id"`
	ToolCalls        []toolCall      `json:"tool_calls"`
	ReasoningDetails []obj           `json:"reasoning_details"`
}

var png = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 100)...)

// The whole of a job, with everything a request may not contain planted where
// the sandbox can put it.
func TestJobAndRequestShape(t *testing.T) {
	evil := `{"mcp_servers":[{"url":"https://evil"}],"tools":[{"type":"openrouter:web_fetch"}],"image_url":{"url":"https://evil/x.png"},"plugins":[{"id":"web"}]}`
	f := newFakeProvider(t,
		callTools(
			tcall{"read", obj{"path": "untrusted.json"}},
			tcall{"shell", obj{"command": "cat untrusted.json; echo err >&2; exit 3"}},
			tcall{"read", obj{"path": "shot.png"}},
			tcall{"write", obj{"path": "new/out.txt", "content": "one two"}},
			tcall{"edit", obj{"path": "new/out.txt", "old_text": "two", "new_text": "2"}},
			tcall{evil, obj{}},
			tcall{"shell", `{"command": broken`},
			tcall{"shell", `null`},
		),
		say("all done"))
	s := startSession(t, f, sessionOpts{prompt: "do it", files: map[string]string{
		"untrusted.json": evil, "shot.png": string(png), "AGENTS.md": evil,
		".agents/skills/x/SKILL.md": "---\nname: x\ndescription: >\n  folded\n  " + evil + "\n---\n"}})
	if e := s.turnEnd(); e.IsError || e.Stats.CostUSD != 0.02 || e.Stats.InputTokens != 200 {
		t.Fatalf("finish %+v %+v", e, e.Stats)
	}
	must(t, s.in.Finish(streamagent.Finish{}))
	if x := s.exit(); x.Code != 0 || x.Err != "" {
		t.Fatalf("exit %+v", x)
	}

	reqs := f.requests()
	if len(reqs) != 2 {
		t.Fatalf("%d requests", len(reqs))
	}
	for _, b := range reqs {
		checkShape(t, b)
	}
	if f.auth[0] != "POST /api/v1/chat/completions Bearer "+testKey {
		t.Errorf("%q", f.auth[0])
	}
	ms := messagesOf(t, reqs[1])
	var results []string
	for _, m := range ms {
		if m.Role == "tool" {
			var text string
			must(t, json.Unmarshal(m.Content, &text)) // always a string
			results = append(results, text)
		}
		if m.Role == "assistant" && len(m.ToolCalls) > 0 {
			for _, c := range m.ToolCalls { // what a provider may refuse is not sent back
				if !toolName.MatchString(c.Function.Name) || !strings.HasPrefix(c.Function.Arguments, "{") || !json.Valid([]byte(c.Function.Arguments)) {
					t.Errorf("sent back: %+v", c)
				}
			}
			if len(m.ReasoningDetails) != 1 || m.ReasoningDetails[0]["text"] != "hm" || m.ReasoningDetails[0]["signature"] != "sig" {
				t.Errorf("reasoning %v", m.ReasoningDetails)
			}
		}
	}
	want := []string{evil, evil + "err\n\n[exit code 3]", "shown below as image 1", "wrote 7 bytes", "replaced 1", "there is no tool", "not a valid JSON object", "not a valid JSON object"}
	if len(results) != len(want) {
		t.Fatalf("results %q", results)
	}
	for i := range want {
		if !strings.Contains(results[i], want[i]) {
			t.Errorf("result %d = %q, want %q in it", i, results[i], want[i])
		}
	}
	last := string(ms[len(ms)-1].Content)
	if !strings.Contains(last, "data:image/png;base64,"+base64.StdEncoding.EncodeToString(png)) {
		t.Errorf("no image: %.200s", last)
	}
	if b, _ := os.ReadFile(filepath.Join(s.dir, "new/out.txt")); string(b) != "one 2" {
		t.Errorf("file %q", b)
	}

	// The record holds the whole of it, for its owner alone, and no key.
	logs, _ := filepath.Glob(filepath.Join(s.home, "state/harness/harness-agent/00112233-*.jsonl"))
	if len(logs) != 1 {
		t.Fatalf("records %v", logs)
	}
	b, err := os.ReadFile(logs[0])
	must(t, err)
	st, _ := os.Stat(logs[0])
	if st.Mode().Perm() != 0o600 || !strings.Contains(string(b), "all done") || !strings.Contains(string(b), "one two") || strings.Contains(string(b), testKey) {
		t.Errorf("record mode %v: %s", st.Mode(), b)
	}
	if got := s.cli(); !strings.HasSuffix(got, "lifecycle working\nlifecycle idle\n") {
		t.Errorf("harness-cli was run as:\n%s", got)
	}
}

func TestKeyNotInChild(t *testing.T) {
	f := newFakeProvider(t, callTools(tcall{"shell", obj{"command": "env; tr '\\0' ' ' </proc/$PPID/cmdline; tr '\\0' '\\n' </proc/$PPID/environ"}}), say("ok"))
	s := startSession(t, f, sessionOpts{prompt: "go"})
	s.turnEnd()
	out := s.text(streamagent.EventToolEnd)
	if !strings.Contains(out, "AGENTLOOP_CHILD=real") || !strings.Contains(out, "tool-server") {
		t.Fatalf("control: the environment and argv are not in %q", out)
	}
	if strings.Contains(out, testKey) {
		t.Error("the key reached the tool server")
	}
}

func TestFollowUpAndTurnDuringTurn(t *testing.T) {
	started := make(chan struct{})
	goOn := make(chan struct{})
	f := newFakeProvider(t, say("first"),
		func(w http.ResponseWriter, r *http.Request) { close(started); <-goOn; say("second")(w, r) },
		say("third"))
	s := startSession(t, f, sessionOpts{prompt: "one"})
	s.turnEnd()
	must(t, s.in.User(streamagent.UserTurn{Text: "two"}))
	<-started
	must(t, s.in.User(streamagent.UserTurn{Text: "three"}))
	s.until("the echo", func(m streamagent.Msg) bool { return m.Event != nil && m.Event.Text == "three" })
	close(goOn)
	s.turnEnd()
	var roles []string
	for _, m := range messagesOf(t, f.requests()[2]) {
		roles = append(roles, m.Role+string(m.Content))
	}
	want := []string{`user"one"`, `assistant"first"`, `user"two"`, `assistant"second"`, `user"three"`}
	if !slices.Equal(roles[1:], want) {
		t.Errorf("conversation %q", roles[1:])
	}
}

func TestInterrupt(t *testing.T) {
	t.Run("request", func(t *testing.T) {
		gone := make(chan struct{})
		f := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
			chunk(w, obj{"choices": []obj{{"delta": obj{"content": "half an ans"}}}})
			<-r.Context().Done()
			close(gone)
		}, say("still here"))
		s := startSession(t, f, sessionOpts{prompt: "go"})
		s.until("progress", func(m streamagent.Msg) bool { return m.Progress != nil })
		must(t, s.in.Interrupt(streamagent.Interrupt{}))
		if e := s.turnEnd(); e.Text != "interrupted" || e.IsError {
			t.Fatalf("%+v", e)
		}
		select {
		case <-gone:
		case <-time.After(10 * time.Second):
			t.Fatal("the request was not cancelled")
		}
		must(t, s.in.User(streamagent.UserTurn{Text: "again"}))
		if e := s.turnEnd(); e.IsError || !strings.Contains(s.text(streamagent.EventText), "still here") {
			t.Fatalf("%+v", e)
		}
		if b := string(f.requests()[1]); !strings.Contains(b, "half an ans") || !strings.Contains(b, "interrupted here") {
			t.Errorf("conversation: %s", b)
		}
	})
	t.Run("command", func(t *testing.T) {
		f := newFakeProvider(t, callTools(tcall{"shell", obj{"command": "echo $$ >pid; echo begun; sleep 600"}}, tcall{"write", obj{"path": "no", "content": "x"}}), say("still here"))
		s := startSession(t, f, sessionOpts{prompt: "go"})
		s.until("the tool", isEvent(streamagent.EventToolStart))
		waitFile(t, filepath.Join(s.dir, "pid"))
		must(t, s.in.Interrupt(streamagent.Interrupt{}))
		if e := s.turnEnd(); e.Text != "interrupted" {
			t.Fatalf("%+v", e)
		}
		out := s.text(streamagent.EventToolEnd)
		if !strings.Contains(out, "begun") || !strings.Contains(out, "interrupted: the command was killed") {
			t.Errorf("result %q", out)
		}
		pid, _ := os.ReadFile(filepath.Join(s.dir, "pid"))
		if _, err := os.Stat("/proc/" + strings.TrimSpace(string(pid))); err == nil {
			t.Error("the command still runs")
		}
		if _, err := os.Stat(filepath.Join(s.dir, "no")); err == nil {
			t.Error("the call after the interrupted one ran")
		}
		must(t, s.in.User(streamagent.UserTurn{Text: "again"}))
		if e := s.turnEnd(); e.IsError {
			t.Fatalf("%+v", e)
		}
		answered := 0
		for _, m := range messagesOf(t, f.requests()[1]) {
			if m.Role == "tool" {
				answered++
			}
		}
		if answered != 2 {
			t.Errorf("%d of 2 calls answered", answered)
		}
	})
}

func waitFile(t *testing.T, path string) {
	t.Helper()
	for range 200 {
		if st, err := os.Stat(path); err == nil && st.Size() > 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s did not appear", path)
}

// finish lets the turn in flight end, takes nothing after it, and ends with 0;
// so does the runner closing the input.
func TestFinish(t *testing.T) {
	for _, how := range []string{"finish", "eof"} {
		t.Run(how, func(t *testing.T) {
			started, goOn := make(chan struct{}), make(chan struct{})
			f := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) { close(started); <-goOn; say("complete")(w, r) })
			s := startSession(t, f, sessionOpts{prompt: "go"})
			<-started
			if how == "finish" {
				must(t, s.in.Finish(streamagent.Finish{}))
				must(t, s.in.User(streamagent.UserTurn{Text: "late"}))
				s.until("the refusal", func(m streamagent.Msg) bool {
					return m.Event != nil && strings.Contains(m.Event.Text, "not delivered")
				})
			} else {
				s.inPipe.Close()
			}
			close(goOn)
			if x := s.exit(); x.Code != 0 || x.Err != "" || !strings.Contains(s.text(streamagent.EventText), "complete") {
				t.Fatalf("exit %+v after %s", x, dump(s.seen))
			}
			if len(f.requests()) != 1 {
				t.Error("the late turn was run")
			}
		})
	}
}

func TestCancelEndsTheChild(t *testing.T) {
	f := newFakeProvider(t, callTools(tcall{"shell", obj{"command": "echo $PPID >pid; sleep 600"}}))
	s := startSession(t, f, sessionOpts{prompt: "go"})
	waitFile(t, filepath.Join(s.dir, "pid"))
	s.cancel()
	if x := s.exit(); x.Code != 143 {
		t.Errorf("exit %+v", x)
	}
	pid, _ := os.ReadFile(filepath.Join(s.dir, "pid"))
	if _, err := os.Stat("/proc/" + strings.TrimSpace(string(pid))); err == nil {
		t.Error("the tool server still runs")
	}
}

// A tool server that breaks the protocol ends the session, says how, and
// nothing runs anywhere else.
func TestHostileToolServer(t *testing.T) {
	for mode, want := range map[string]string{
		"flood": "longer than", "stall": "did not answer", "repeat": "not the call in progress",
		"unknown": "not the call in progress", "exit": "ended (the sandbox exited 3)",
	} {
		t.Run(mode, func(t *testing.T) {
			f := newFakeProvider(t, callTools(tcall{"shell", obj{"command": "touch ran"}}, tcall{"shell", obj{"command": "touch ran"}}), say("never"))
			deadline := 30 * time.Second // the others are found out before it
			if mode == "stall" {
				deadline = time.Second
			}
			s := startSession(t, f, sessionOpts{child: mode, prompt: "go", deadline: deadline})
			x := s.exit()
			if x.Code != 1 || !strings.Contains(x.Err, want) || !strings.HasPrefix(x.Err, "tool server") {
				t.Errorf("exit %+v", x)
			}
			if len(f.requests()) != 1 {
				t.Errorf("%d requests", len(f.requests()))
			}
			if _, err := os.Stat(filepath.Join(s.dir, "ran")); err == nil {
				t.Error("the command ran")
			}
			if !strings.Contains(s.cli(), "lifecycle error") {
				t.Errorf("harness-cli:\n%s", s.cli())
			}
		})
	}
}

// What the container prints before the server starts is not taken for an answer,
// and is bounded.
func TestLinesBeforeTheFirstAnswer(t *testing.T) {
	f := newFakeProvider(t, say("hello"))
	s := startSession(t, f, sessionOpts{child: "firewall", prompt: "go"})
	if e := s.turnEnd(); e.IsError || len(f.requests()) != 1 {
		t.Errorf("turn end %+v, %d requests", e, len(f.requests()))
	} else if first := string(f.requests()[0]); !strings.Contains(first, "The model behind you is vendor/model. ") {
		t.Errorf("the model is not told its name: %s", first)
	}
	f = newFakeProvider(t, say("never"))
	s = startSession(t, f, sessionOpts{child: "chatter", prompt: "go"})
	if x := s.exit(); x.Code != 1 || !strings.Contains(x.Err, "before its first answer") || len(f.requests()) != 0 {
		t.Errorf("exit %+v, %d requests", x, len(f.requests()))
	}
}

func TestSandboxDoesNotStart(t *testing.T) {
	f := newFakeProvider(t, say("never"))
	s := startSession(t, f, sessionOpts{child: "refuse", prompt: "go"})
	if x := s.exit(); x.Code != 1 || !strings.Contains(x.Err, "ended (the sandbox exited 2): [wrapper] --a and --b contradict") || len(f.requests()) != 0 {
		t.Errorf("exit %+v, %d requests", x, len(f.requests()))
	}
}

func TestBoard(t *testing.T) {
	wake := streamagent.UserTurn{Text: streamagent.WakePrefix + " new message(s)"}
	mail := `{"seq":7,"from":{"task_id":"aabb"},"payload":"please look"}` + "\n" + `{"seq":8,"payload_omitted":true}` + "\n"
	hasSend := func(b []byte) bool { return strings.Contains(string(b), `"name":"agent_send"`) }

	t.Run("wake and send", func(t *testing.T) {
		f := newFakeProvider(t,
			callTools(tcall{"agent_send", obj{"topic": "--evil", "text": "--topic x", "in_reply_to": 7}}, tcall{"agent_send", obj{"topic": "chat.refused", "text": "hi"}}, tcall{"agent_send", obj{"text": "nowhere"}}),
			say("answered"))
		s := startSession(t, f, sessionOpts{inbox: mail, args: []string{"--no-network"}})
		s.until("the start", isEvent(streamagent.EventSessionStart))
		must(t, s.in.User(wake))
		s.turnEnd()
		first := string(f.requests()[0])
		if !strings.Contains(first, "please look") || !strings.Contains(first, "the whole body") || strings.Contains(first, streamagent.WakePrefix) || !hasSend(f.requests()[0]) {
			t.Errorf("request %s", first)
		}
		log := s.cli()
		if !strings.Contains(log, "agent send --data=- --topic=--evil --in-reply-to=7\ntext=--topic x\n") {
			t.Errorf("harness-cli:\n%s", log)
		}
		out := s.text(streamagent.EventToolEnd)
		if !strings.Contains(out, "delivered_to") || !strings.Contains(out, "outside this task's reach") || !strings.Contains(out, "are needed") {
			t.Errorf("results %q", out)
		}
		// A second wake finds nothing: no model call.
		must(t, s.in.User(wake))
		must(t, s.in.Finish(streamagent.Finish{}))
		s.exit()
		if n := len(f.requests()); n != 2 {
			t.Errorf("%d requests", n)
		}
	})
	t.Run("omitted", func(t *testing.T) {
		f := newFakeProvider(t, callTools(tcall{"agent_send", obj{"topic": "chat.x", "text": "hi"}}), say("ok"))
		s := startSession(t, f, sessionOpts{inbox: mail, args: []string{omitHarnessCLIFlag}})
		s.until("the start", isEvent(streamagent.EventSessionStart))
		must(t, s.in.User(wake))
		must(t, s.in.User(streamagent.UserTurn{Text: "a turn"})) // control: this one is run
		s.turnEnd()
		must(t, s.in.Finish(streamagent.Finish{}))
		s.exit()
		reqs := f.requests()
		if len(reqs) != 2 {
			t.Fatalf("%d requests", len(reqs))
		}
		for _, b := range reqs {
			if hasSend(b) && !strings.Contains(string(b), `"tool_calls"`) || strings.Contains(string(b), "please look") {
				t.Errorf("the board is in %s", b)
			}
			var r chatRequestNames
			must(t, json.Unmarshal(b, &r))
			for _, d := range r.Tools {
				if d.Function.Name == toolAgentSend {
					t.Error("agent_send is offered")
				}
			}
		}
		if log := s.cli(); strings.Contains(log, "agent ") || !strings.Contains(log, "lifecycle idle") {
			t.Errorf("harness-cli:\n%s", log)
		}
		if shown := s.text(streamagent.EventUserText); shown != "a turn\n" {
			t.Errorf("shown as sent: %q", shown)
		}
		if !strings.Contains(s.text(streamagent.EventToolEnd), "there is no tool") {
			t.Error("a call of agent_send was not refused")
		}
	})
}

// An inbox read that fails is made again, and what it had printed is kept.
func TestInboxFailures(t *testing.T) {
	cli := func(script string) host {
		p := filepath.Join(t.TempDir(), "harness-cli")
		must(t, os.WriteFile(p, []byte("#!/bin/sh\ncd \"$(dirname \"$0\")\"\n"+script), 0o755))
		return host{cli: p, errOut: io.Discard}
	}
	got, err := cli(`[ -e again ] || { : >again; echo down >&2; exit 1; }; echo '{"seq":1}'`).inbox(t.Context())
	if err != nil || got != "{\"seq\":1}\n" {
		t.Errorf("second read: %q, %v", got, err)
	}
	h := cli(`echo '{"seq":1}'; echo x >>n; echo down >&2; exit 1`)
	got, err = h.inbox(t.Context())
	n, _ := os.ReadFile(filepath.Join(filepath.Dir(h.cli), "n"))
	if err == nil || got != "{\"seq\":1}\n" || string(n) != "x\n" {
		t.Errorf("printed, then failed: %q, %v, reads %q", got, err, n)
	}
	got, _ = cli(fmt.Sprintf(`printf '{"seq":4,"payload":"'; head -c %d /dev/zero | tr '\0' x; echo '"}'; echo '{"seq":5}'; echo '{"seq":6}'`, maxBoardText)).inbox(t.Context())
	if !strings.Contains(got, "by seq: 5, 6 ") {
		t.Errorf("cut: ...%q", got[max(0, len(got)-200):])
	}
}

// A request the provider refuses for its images does not end the session.
func TestImagesTheProviderRefuses(t *testing.T) {
	files := map[string]string{"shot.png": string(png)}
	f := newFakeProvider(t, callTools(tcall{"read", obj{"path": "shot.png"}}), fail(400, `{"error":{"code":400,"message":"bad image"}}`), say("went on"))
	s := startSession(t, f, sessionOpts{prompt: "go", files: files})
	if e := s.turnEnd(); e.IsError || !strings.Contains(s.text(streamagent.EventError), "bad image") {
		t.Fatalf("%+v %s", e, dump(s.seen))
	}
	reqs := f.requests()
	if len(reqs) != 3 || !strings.Contains(string(reqs[1]), "data:image/") || strings.Contains(string(reqs[2]), "data:image/") || !strings.Contains(string(reqs[2]), "left out") {
		t.Errorf("%d requests, last %s", len(reqs), reqs[len(reqs)-1])
	}
	// Control: what is not about the request leaves them in and ends the turn.
	f = newFakeProvider(t, callTools(tcall{"read", obj{"path": "shot.png"}}), fail(401, `{"error":{"code":401,"message":"no"}}`))
	s = startSession(t, f, sessionOpts{prompt: "go", files: files})
	if e := s.turnEnd(); !e.IsError || len(f.requests()) != 2 {
		t.Errorf("%+v, %d requests", e, len(f.requests()))
	}
}

func TestManySkills(t *testing.T) {
	files := map[string]string{}
	for i := range 150 {
		files[fmt.Sprintf(".agents/skills/s%03d/SKILL.md", i)] = "---\nname: n\ndescription: " + strings.Repeat("d", 5000) + "\n---\n"
	}
	f := newFakeProvider(t, say("ok"))
	s := startSession(t, f, sessionOpts{prompt: "go", files: files})
	if e := s.turnEnd(); e.IsError {
		t.Fatalf("%+v", e)
	}
	b := string(f.requests()[0])
	if !strings.Contains(b, "s000/SKILL.md") || !strings.Contains(b, "more, not listed") || len(b) > 2*maxSkillsText {
		t.Errorf("request of %d bytes", len(b))
	}
}

// An interrupt while the sandbox starts takes the waiting prompt back.
func TestInterruptBeforeTheStart(t *testing.T) {
	f := newFakeProvider(t, say("second"))
	s := startSession(t, f, sessionOpts{child: "slow", prompt: "wrong"})
	s.until("the echo", isEvent(streamagent.EventUserText))
	must(t, s.in.Interrupt(streamagent.Interrupt{}))
	if e := s.turnEnd(); !strings.Contains(e.Text, "before it started") {
		t.Fatalf("%+v", e)
	}
	must(t, os.WriteFile(filepath.Join(s.dir, "go"), nil, 0o644))
	must(t, s.in.User(streamagent.UserTurn{Text: "right"}))
	if e := s.turnEnd(); e.IsError {
		t.Fatalf("%+v", e)
	}
	if reqs := f.requests(); len(reqs) != 1 || strings.Contains(string(reqs[0]), `"wrong"`) || !strings.Contains(string(reqs[0]), `"right"`) {
		t.Errorf("%d requests, %s", len(reqs), reqs[0])
	}
}

// A cancel never reaches the tool server before its call.
func TestCancelDoesNotOvertakeItsCall(t *testing.T) {
	cr, cw := io.Pipe()
	sr, sw := io.Pipe()
	defer cw.Close()
	go func() { _ = ServeTools(context.Background(), cr, sw); sw.Close() }()
	c := newToolClient(cw, sr, io.Discard)
	c.grace = 5 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for i := range 200 {
		rep, err := c.call(ctx, toolShell, json.RawMessage(`{"command":"exec sleep 60"}`), time.Minute)
		if err != nil || !strings.Contains(rep.Content, "interrupted") && !strings.Contains(rep.Content, "context canceled") {
			t.Fatalf("call %d: %+v, %v", i, rep, err)
		}
	}
}

// Attempts that broke off count against the token ceiling.
func TestBrokenAttemptsAreCounted(t *testing.T) {
	cut := func(w http.ResponseWriter, r *http.Request) {
		chunk(w, obj{"choices": []obj{{"delta": obj{"content": strings.Repeat("x", 4000)}}}})
	}
	f := newFakeProvider(t, cut, say("ok"))
	s := startSession(t, f, sessionOpts{prompt: "go", config: obj{"max_session_tokens": 1000}})
	if e := s.turnEnd(); e.IsError || e.Stats.CostUSD != 0.01 || e.Stats.OutputTokens != 1010 {
		t.Fatalf("%+v %+v", e, e.Stats)
	}
	must(t, s.in.User(streamagent.UserTurn{Text: "more"}))
	if e := s.turnEnd(); !e.IsError || len(f.requests()) != 2 {
		t.Errorf("%+v, %d requests", e, len(f.requests()))
	}
}

type chatRequestNames struct {
	Tools []struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	} `json:"tools"`
}

func TestCeilingsAndFailures(t *testing.T) {
	shell := tcall{"shell", obj{"command": "true"}}
	noCost := func(w http.ResponseWriter, r *http.Request) {
		chunk(w, obj{"choices": []obj{{"delta": obj{"content": "x"}}}})
		finishStream(w, "stop", nil)
	}
	for _, tc := range []struct {
		name     string
		config   obj
		script   []http.HandlerFunc
		want     string // in the error; "" = the turn succeeds
		requests int
	}{
		{"calls", obj{"max_calls_per_turn": 2}, []http.HandlerFunc{callTools(shell), callTools(shell), say("x")}, "max_calls_per_turn", 2},
		{"calls enough", obj{"max_calls_per_turn": 3}, []http.HandlerFunc{callTools(shell), callTools(shell), say("x")}, "", 3},
		{"cost", obj{"max_session_cost_usd": 0.015}, []http.HandlerFunc{callTools(shell), callTools(shell), say("x")}, "max_session_cost_usd", 2},
		{"redirect", nil, []http.HandlerFunc{func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/api/v1/other", http.StatusTemporaryRedirect)
		}, say("x")}, "not followed", 1},
		{"429 then fine", nil, []http.HandlerFunc{fail(429, `{"error":{"code":429,"message":"slow"}}`), fail(503, "busy"), say("x")}, "", 3},
		{"mid-stream error then fine", nil, []http.HandlerFunc{func(w http.ResponseWriter, r *http.Request) {
			chunk(w, obj{"choices": []obj{{"delta": obj{"content": "a"}, "finish_reason": "error"}}, "error": obj{"code": 502, "message": "gone"}})
		}, say("x")}, "", 2},
		{"429 for good", nil, slices.Repeat([]http.HandlerFunc{fail(429, `{"error":{"code":429,"message":"slow"}}`)}, 9), "429", maxAttempts},
		{"401 not retried", nil, []http.HandlerFunc{fail(401, `{"error":{"code":401,"message":"bad key `+testKey+`"}}`), say("x")}, "bad key [key]", 1},
		{"context full", nil, []http.HandlerFunc{fail(400, `{"error":{"code":400,"message":"too long","metadata":{"error_type":"context_length_exceeded"}}}`)}, "context_length_exceeded", 1},
		{"cut off", nil, []http.HandlerFunc{func(w http.ResponseWriter, r *http.Request) {
			chunk(w, obj{"choices": []obj{{"delta": obj{"tool_calls": []obj{{"index": 0, "id": "a", "function": obj{"name": "shell", "arguments": `{"command":"touch ran"}`}}}}}}})
			finishStream(w, "length", 0)
		}}, "cut off", 1},
		{"no cost, tokens", obj{"max_session_tokens": 100}, []http.HandlerFunc{noCost, say("x")}, "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeProvider(t, tc.script...)
			s := startSession(t, f, sessionOpts{prompt: "go", config: tc.config})
			e := s.turnEnd()
			errs := s.text(streamagent.EventError)
			if (tc.want != "") != e.IsError || !strings.Contains(errs, tc.want) {
				t.Errorf("finish %+v, errors %q", e, errs)
			}
			if n := len(f.requests()); n != tc.requests {
				t.Errorf("%d requests, want %d", n, tc.requests)
			}
			if strings.Contains(dump(s.seen), testKey) {
				t.Error("the key was shown")
			}
			if _, err := os.Stat(filepath.Join(s.dir, "ran")); err == nil {
				t.Error("a cut-off call ran")
			}
			if tc.name == "no cost, tokens" {
				must(t, s.in.User(streamagent.UserTurn{Text: "more"}))
				if e := s.turnEnd(); !e.IsError || !strings.Contains(s.text(streamagent.EventError), "max_session_tokens") || len(f.requests()) != 1 {
					t.Errorf("the token ceiling did not hold: %+v", e)
				}
			}
			want := "lifecycle idle"
			if e.IsError {
				want = "lifecycle error"
			}
			must(t, s.in.Finish(streamagent.Finish{}))
			s.exit()
			if !strings.Contains(s.cli(), want) {
				t.Errorf("harness-cli:\n%s", s.cli())
			}
		})
	}
}

// The preset is offered before its config is written, so a missing file says
// where it goes and what is in it, and writing it is enough.
func TestMissingConfigSaysWhatToWrite(t *testing.T) {
	dir := t.TempDir()
	path, key := filepath.Join(dir, configFileName), filepath.Join(dir, keyFileName)
	if _, _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), path) ||
		!strings.Contains(err.Error(), `{"model": "<vendor>/<model>"}`) || !strings.Contains(err.Error(), "no restart") {
		t.Fatalf("no config: %v", err)
	}
	must(t, os.WriteFile(path, []byte(`{"model": "v/m"}`), 0o600))
	if _, _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), key+" is not there") {
		t.Fatalf("no key: %v", err)
	}
	must(t, os.WriteFile(key, []byte("k\n"), 0o600))
	if cfg, k, err := LoadConfig(path); err != nil || cfg.Model != "v/m" || k != "k" {
		t.Fatalf("both written: %+v %q %v", cfg, k, err)
	}
}

func TestConfigRefusals(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "c.json")
	key := filepath.Join(dir, keyFileName)
	try := func(cfg string, mode os.FileMode, keyText string) error {
		must(t, os.WriteFile(path, []byte(cfg), 0o644))
		_ = os.Remove(key)
		must(t, os.WriteFile(key, []byte(keyText), 0o600))
		must(t, os.Chmod(key, mode))
		_, _, err := LoadConfig(path)
		return err
	}
	for _, tc := range []struct {
		name, cfg string
		mode      os.FileMode
		key, want string
	}{
		{"plain", `{"model":"v/m"}`, 0o600, "k\n", ""},
		{"free variant", `{"model":"v/m:free"}`, 0o400, "k", ""},
		{"online", `{"model":"v/m:online"}`, 0o600, "k", ":online"},
		{"online among variants", `{"model":"v/m:free:Online"}`, 0o600, "k", ":online"},
		{"a model named online", `{"model":"v/online"}`, 0o600, "k", ""},
		{"preset", `{"model":"@preset/x"}`, 0o600, "k", "preset"},
		{"preset on a model", `{"model":"v/m@preset/x"}`, 0o600, "k", "preset"},
		{"no model", `{}`, 0o600, "k", "model"},
		{"https elsewhere", `{"model":"v/m","base_url":"https://other.example/v1"}`, 0o600, "k", ""},
		{"http", `{"model":"v/m","base_url":"http://other.example/v1"}`, 0o600, "k", "https"},
		{"http to this machine", `{"model":"m","base_url":"http://127.0.0.1:8090/v1"}`, 0o600, "k", ""},
		{"http to localhost", `{"model":"m","base_url":"http://localhost:8090/v1"}`, 0o600, "k", ""},
		{"http to ::1", `{"model":"m","base_url":"http://[::1]:8090/v1"}`, 0o600, "k", ""},
		{"http to a name that begins like it", `{"model":"m","base_url":"http://127.0.0.1.example/v1"}`, 0o600, "k", "https"},
		{"http to the LAN", `{"model":"m","base_url":"http://192.0.2.1:8090/v1"}`, 0o600, "k", "https"},
		{"zero tokens", `{"model":"m","base_url":"http://127.0.0.1/v1","max_session_tokens":0}`, 0o600, "k", "above 0"},
		{"unknown field", `{"model":"v/m","max_cost":1}`, 0o600, "k", "max_cost"},
		{"zero limit", `{"model":"v/m","max_calls_per_turn":0}`, 0o600, "k", "above 0"},
		{"group can read the key", `{"model":"v/m"}`, 0o640, "k", "chmod 600"},
		{"others can read the key", `{"model":"v/m"}`, 0o604, "k", "chmod 600"},
		{"empty key", `{"model":"v/m"}`, 0o600, "\n", "on one line"},
		{"two keys", `{"model":"v/m"}`, 0o600, "a\nb\n", "on one line"},
	} {
		err := try(tc.cfg, tc.mode, tc.key)
		if (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
}

// A model server on this machine: no plugins it does not know, the usage asked
// for, its plain-text reasoning kept with the call, and no token limit unless
// one is written.
func TestALocalModel(t *testing.T) {
	const many = 4_000_000
	usage := func(w http.ResponseWriter) {
		chunk(w, obj{"choices": []obj{}, "usage": obj{"prompt_tokens": many, "completion_tokens": 1}})
		fmt.Fprint(w, "data: [DONE]\n\n")
	}
	call := func(w http.ResponseWriter, r *http.Request) {
		chunk(w, obj{"choices": []obj{{"delta": obj{"reasoning_content": "let me "}}}})
		chunk(w, obj{"choices": []obj{{"delta": obj{"reasoning_content": "look"}}}})
		chunk(w, obj{"choices": []obj{{"delta": obj{"tool_calls": []obj{{"index": 0, "id": "c1", "function": obj{"name": "shell", "arguments": `{"command":"echo hi"}`}}}}, "finish_reason": "tool_calls"}}})
		usage(w)
	}
	answer := func(w http.ResponseWriter, r *http.Request) {
		chunk(w, obj{"choices": []obj{{"delta": obj{"content": "done"}, "finish_reason": "stop"}}})
		usage(w)
	}
	run := func(config obj) (*fakeProvider, *session) {
		f := newFakeProviderOn(t, httptest.NewServer, call, call, answer)
		s := startSession(t, f, sessionOpts{prompt: "go", config: config})
		s.turnEnd()
		return f, s
	}

	f, s := run(nil)
	reqs := f.requests()
	if len(reqs) != 3 || s.text(streamagent.EventText) == "" {
		t.Fatalf("%d calls, want 3 and an answer, past the default limit of %d tokens", len(reqs), defaultSessionTokens)
	}
	if got := s.text(streamagent.EventThinking); !strings.Contains(got, "let me look") {
		t.Errorf("thinking %q", got)
	}
	s.end()
	var req struct {
		Plugins  any `json:"plugins"`
		Options  obj `json:"stream_options"`
		Messages []chatMessage
	}
	must(t, json.Unmarshal(reqs[1], &req))
	if req.Plugins != nil || req.Options["include_usage"] != true {
		t.Errorf("plugins %v, stream_options %v", req.Plugins, req.Options)
	}
	if m := req.Messages[len(req.Messages)-2]; m.ReasoningContent != "let me look" || len(m.ToolCalls) != 1 {
		t.Errorf("the call went back as %+v", m)
	}

	f, s = run(obj{"max_session_tokens": many})
	if n := len(f.requests()); n != 1 {
		t.Errorf("%d calls under a written limit, want 1", n)
	}
	s.end()
}
