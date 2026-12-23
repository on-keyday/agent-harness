package transcript

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/claudedir"
	"github.com/on-keyday/agent-harness/runner/transcriptproto"
)

// A claude session laid out on a known clock: two calls side by side, one
// alone, a wait for a human, a call with no result, and a subagent's
// (sidechain) entry that must not count.
//
//	 0 user            100 user (a human typed after 70 s)
//	 2 assistant text  104 tool_use t4 Bash "sleep 99" (no result)
//	 3 tool_use t1 Bash "cd /x && git status"   120 user (interrupted)
//	 3 tool_use t2 Bash "make test"
//	10 result t1   20 result t2
//	25 tool_use t3 Read   26 result t3
//	30 assistant text   50 sidechain assistant (ignored)
//
// tool: [3,20] + [25,26] + [104,120] = 34 s. model: [0,3] + [20,25] +
// [26,30] + [100,104] = 16 s. gap: 120 - 34 - 16 = 70 s (30 to 100).
func TestTimingSplitsAClaudeSession(t *testing.T) {
	dir := t.TempDir()
	root := t.TempDir()
	t0 := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	at := func(s int) string {
		return `"timestamp":"` + t0.Add(time.Duration(s)*time.Second).Format(time.RFC3339Nano) + `","cwd":"` + inJSON(dir) + `"`
	}
	use := func(s int, id, name, input string) string {
		return `{"type":"assistant",` + at(s) + `,"message":{"role":"assistant","content":[{"type":"tool_use","id":"` + id + `","name":"` + name + `","input":` + input + `}]}}`
	}
	result := func(s int, id string) string {
		return `{"type":"user",` + at(s) + `,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"` + id + `","content":"out"}]}}`
	}
	text := func(s int, typ, body string) string {
		return `{"type":"` + typ + `",` + at(s) + `,"message":{"role":"` + typ + `","content":"` + body + `"}}`
	}
	lines := []string{
		text(0, "user", "go"),
		`{"type":"assistant",` + at(2) + `,"message":{"role":"assistant","content":[{"type":"text","text":"ok"}]}}`,
		use(3, "t1", "Bash", `{"command":"cd /x && git status","description":"d"}`),
		use(3, "t2", "Bash", `{"command":"make test"}`),
		result(10, "t1"),
		result(20, "t2"),
		use(25, "t3", "Read", `{"file_path":"/a"}`),
		result(26, "t3"),
		`{"type":"assistant",` + at(30) + `,"message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}`,
		`{"type":"assistant",` + at(50) + `,"isSidechain":true,"message":{"role":"assistant","content":[{"type":"text","text":"sub"}]}}`,
		text(100, "user", "more"),
		use(104, "t4", "Bash", `{"command":"sleep 99"}`),
		text(120, "user", "[Request interrupted by user]"),
	}
	write(t, filepath.Join(root, "projects", claudedir.ProjectDirName(dir), "s1.jsonl"), strings.Join(lines, "\n")+"\n")
	read := t0.Add(200 * time.Second)
	timingNow = func() time.Time { return read }
	t.Cleanup(func() { timingNow = time.Now })

	resp, rest := serve(t, transcriptproto.Request{Op: transcriptproto.OpTiming, Dir: dir, Top: 2,
		Stores: []transcriptproto.Store{{Kind: "claude"}}}, map[string]string{"CLAUDE_CONFIG_DIR": root})
	if len(rest) != 0 {
		t.Fatalf("%d bytes after a timing answer", len(rest))
	}
	if resp.Status != transcriptproto.StatusOK || resp.Agent != "claude" || resp.Session != "s1" || resp.Timing == nil {
		t.Fatalf("%+v", resp)
	}
	tm := resp.Timing
	s := int64(time.Second)
	want := transcriptproto.Timing{
		FirstNs: t0.UnixNano(), LastNs: t0.UnixNano() + 120*s, ReadNs: read.UnixNano(),
		ToolNs: 34 * s, ModelNs: 16 * s, GapNs: 70 * s, Calls: 4, OpenCalls: 1,
	}
	got := *tm
	got.Tools, got.Top = nil, nil
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("timing\n got %+v\nwant %+v", got, want)
	}
	if g := fmt.Sprint(tm.Tools); g != fmt.Sprint([]transcriptproto.TimingTool{
		{Name: "Bash make", Count: 1, TotalNs: 17 * s},
		{Name: "Bash sleep", Count: 1, TotalNs: 16 * s},
		{Name: "Bash git", Count: 1, TotalNs: 7 * s},
		{Name: "Read", Count: 1, TotalNs: 1 * s},
	}) {
		t.Fatalf("tools %s", g)
	}
	if g := fmt.Sprint(tm.Top); g != fmt.Sprint([]transcriptproto.TimingCall{
		{Name: "Bash", StartNs: t0.UnixNano() + 3*s, DurationNs: 17 * s, Args: "make test", ArgsSize: 9},
		{Name: "Bash", StartNs: t0.UnixNano() + 104*s, DurationNs: 16 * s, Open: true, Args: "sleep 99", ArgsSize: 8},
	}) {
		t.Fatalf("top %s", g)
	}

	// Named explicitly, the same session answers the same; top 0 lists none.
	resp, _ = serve(t, transcriptproto.Request{Op: transcriptproto.OpTiming, Dir: dir, Session: "s1",
		Stores: []transcriptproto.Store{{Kind: "claude"}}}, map[string]string{"CLAUDE_CONFIG_DIR": root})
	if resp.Status != transcriptproto.StatusOK || resp.Timing.ToolNs != 34*s || len(resp.Timing.Top) != 0 {
		t.Fatalf("named session, no top: %+v", resp)
	}
	if r, _ := serve(t, transcriptproto.Request{Op: transcriptproto.OpTiming, Dir: dir, Session: "nope",
		Stores: []transcriptproto.Store{{Kind: "claude"}}}, map[string]string{"CLAUDE_CONFIG_DIR": root}); r.Status != transcriptproto.StatusNoSuchSession {
		t.Fatalf("an unknown session: %+v", r)
	}
}

// Every kind answers timing: the measured kinds pair their fixture's one
// call with its result (a reader that drops the id leaves the call out, or
// open), and every other kind says it is not measured -- never a zero that
// reads as "no time spent".
func TestEveryKindAnswersTiming(t *testing.T) {
	for _, kind := range Kinds {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			vars, bins, id := conversationFixtures[kind](t, dir)
			resp, _ := serve(t, transcriptproto.Request{Op: transcriptproto.OpTiming, Dir: dir, Top: 5,
				Stores: []transcriptproto.Store{{Kind: kind, Bins: bins}}}, vars)
			if resp.Status != transcriptproto.StatusOK || resp.Timing == nil || resp.Agent != kind || resp.Session != id {
				t.Fatalf("%+v", resp)
			}
			tm := resp.Timing
			if !timingKinds[kind] {
				if !tm.Unsupported || tm.Calls != 0 || len(tm.Top) != 0 {
					t.Fatalf("an unmeasured kind: %+v", tm)
				}
				return
			}
			if tm.Unsupported || tm.Calls != 1 || tm.OpenCalls != 0 || len(tm.Top) != 1 || tm.Top[0].Open {
				t.Fatalf("the fixture's call is not paired with its result: %+v", tm)
			}
			if tm.FirstNs == 0 || tm.LastNs < tm.FirstNs {
				t.Fatalf("no span: %+v", tm)
			}
			if g := tm.Tools; len(g) != 1 || g[0].Name != "bash ls" || tm.Top[0].Args != "ls" {
				t.Fatalf("the shell call's row: %+v / %+v", g, tm.Top)
			}
		})
	}
}

// A call's arguments are cut at the helper's cap, not inside a character,
// and the call says how long they were.
func TestTimingCutsLongArguments(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	ts := `"timestamp":"2026-12-19T00:00:00Z","cwd":"` + inJSON(dir) + `"`
	long := strings.Repeat("é", transcriptproto.TimingArgsMaxBytes) // 2 bytes each
	lines := []string{
		`{"type":"user",` + ts + `,"message":{"role":"user","content":"go"}}`,
		`{"type":"assistant",` + ts + `,"message":{"role":"assistant","content":[{"type":"tool_use","id":"a","name":"Bash","input":{"command":"echo ` + long + `"}}]}}`,
	}
	write(t, filepath.Join(root, "projects", claudedir.ProjectDirName(dir), "s1.jsonl"), strings.Join(lines, "\n")+"\n")
	resp, _ := serve(t, transcriptproto.Request{Op: transcriptproto.OpTiming, Dir: dir, Top: 1,
		Stores: []transcriptproto.Store{{Kind: "claude"}}}, map[string]string{"CLAUDE_CONFIG_DIR": root})
	if resp.Timing == nil || len(resp.Timing.Top) != 1 {
		t.Fatalf("%+v", resp)
	}
	c := resp.Timing.Top[0]
	if len(c.Args) > transcriptproto.TimingArgsMaxBytes || c.ArgsSize != len("echo ")+2*transcriptproto.TimingArgsMaxBytes || !strings.HasPrefix(c.Args, "echo é") ||
		strings.ContainsRune(c.Args, '\uFFFD') || !c.Open {
		t.Fatalf("cut call %d bytes of %d, open %v: %q", len(c.Args), c.ArgsSize, c.Open, c.Args[:20])
	}
}

func TestCommandWord(t *testing.T) {
	for _, c := range []struct{ cmd, want string }{
		{"git status", "git"},
		{"cd /repo && git log --oneline", "git"},
		{"cd /repo; cd sub && make test 2>&1 | tail", "make"},
		{"FOO=1 BAR=\"a b\" go test ./...", "go"},
		{`F=".claude/a b.md .claude/c.md" && git update-index $F`, "git"},
		{"env -u X -i go vet ./x", "go"},
		{"for f in a b; do git show $f; done", "git"},
		{"if grep -q x f; then make; fi", "grep"},
		{"while true; do sleep 1; done", "true"},
		{"# a comment\nmake build", "make"},
		{"time -p make", "make"},
		{"timeout 600 go test ./...", "go"},
		{"timeout -k 5 30s git fetch", "git"},
		{"nice -n 5 make", "make"},
		{"sudo systemctl restart y", "systemctl"},
		{"time make protoregen", "make"},
		{"/usr/bin/python3 - <<'EOF'\nimport json\nEOF", "python3"},
		{"scripts/remote-test.sh --host h ./...", "remote-test.sh"},
		{`echo "a && b" | wc -l`, "echo"},
		{"cd /only", "cd"},
		{"(cd x && npm test)", "npm"},
		{"", ""},
	} {
		if got := commandWord(c.cmd); got != c.want {
			t.Errorf("commandWord(%q) = %q, want %q", c.cmd, got, c.want)
		}
	}
	for _, c := range []struct{ input, group, args string }{
		{`{"command":"git push"}`, "Bash git", "git push"},
		{`{"cmd":"ls -la"}`, "Bash ls", "ls -la"},
		{`{"command":["bash","-lc","make build"]}`, "Bash make", "make build"},
		{`{"command":["rg","x"]}`, "Bash rg", "rg x"},
		{`{"CommandLine":"cd /r && git status","WaitMsBeforeAsync":10000}`, "Bash git", "cd /r && git status"},
		{`{"file_path":"/a"}`, "Bash", `{"file_path":"/a"}`},
		{`not json`, "Bash", `not json`},
	} {
		if g, a := callGroup("Bash", c.input); g != c.group || a != c.args {
			t.Errorf("callGroup(%q) = %q, %q; want %q, %q", c.input, g, a, c.group, c.args)
		}
	}
}

// A call cut off by the end of a run stops at the next user turn (a resumed
// run's prompt), not at the session's last entry: otherwise one cut call
// swallows every later run. It stays marked open.
func TestTimingOpenCallStopsAtTheNextUserTurn(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	t0 := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	at := func(s int) string {
		return `"timestamp":"` + t0.Add(time.Duration(s)*time.Second).Format(time.RFC3339Nano) + `","cwd":"` + inJSON(dir) + `"`
	}
	lines := []string{
		`{"type":"user",` + at(0) + `,"message":{"role":"user","content":"go"}}`,
		`{"type":"assistant",` + at(4) + `,"message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"sleep 9999"}}]}}`,
		// The run was killed; the resumed run's prompt comes 996 s later.
		`{"type":"user",` + at(1000) + `,"message":{"role":"user","content":"resume"}}`,
		`{"type":"assistant",` + at(1010) + `,"message":{"role":"assistant","content":[{"type":"text","text":"ok"}]}}`,
	}
	write(t, filepath.Join(root, "projects", claudedir.ProjectDirName(dir), "s1.jsonl"), strings.Join(lines, "\n")+"\n")
	resp, _ := serve(t, transcriptproto.Request{Op: transcriptproto.OpTiming, Dir: dir, Top: 1,
		Stores: []transcriptproto.Store{{Kind: "claude"}}}, map[string]string{"CLAUDE_CONFIG_DIR": root})
	tm := resp.Timing
	s := int64(time.Second)
	if tm == nil || tm.ToolNs != 996*s || tm.ModelNs != 14*s || tm.GapNs != 0 || tm.OpenCalls != 1 ||
		len(tm.Top) != 1 || !tm.Top[0].Open || tm.Top[0].DurationNs != 996*s {
		t.Fatalf("%+v", tm)
	}
}

// A row's name is one bounded line, whatever a quoted program name holds.
func TestTimingNamesAreOneBoundedLine(t *testing.T) {
	g, _ := callGroup("Bash", `{"command":"\"a b\nc `+strings.Repeat("x", 70000)+`\" arg"}`)
	if strings.ContainsAny(g, "\n") || len(g) > timingNameMax {
		t.Fatalf("group %d bytes: %q", len(g), g[:40])
	}
}

func TestSpanArithmetic(t *testing.T) {
	m := mergeSpans([]span{{5, 9}, {0, 3}, {2, 4}, {8, 12}, {20, 20}, {30, 25}})
	if fmt.Sprint(m) != "[{0 4} {5 12}]" || spanSum(m) != 11 {
		t.Fatalf("merge %v", m)
	}
	if o := spanOverlap(m, []span{{3, 6}, {10, 30}}); o != 1+1+2 {
		t.Fatalf("overlap %d", o)
	}
}

// kiro, opencode and agy on one clock, each in the shape its real sessions
// have (read 2026-12-19; see each reader): every store keeps several times
// and only one of them is where its call or answer ended.
//
//	 0 user               20 user
//	 2 the model calls sleep 7 (its output ended; agy's result step is
//	   created at 1, before that)   22 the model calls x, which never ends
//	 9 the call ended
//	11 the model's text
//
// tool [2,9] = 7 s; model [0,2] + [9,11] + [20,22] = 6 s; gap [11,20] = 9 s.
// A reader that stamps an answer when it started, or a result when its call
// started, measures something else.
func TestTimingReadsEachStoresEndTimes(t *testing.T) {
	t0 := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	ms := func(s float64) int64 { return t0.Add(time.Duration(s * float64(time.Second))).UnixMilli() }
	ns := func(s float64) int64 { return t0.Add(time.Duration(s * float64(time.Second))).UnixNano() }
	stores := map[string]func(t *testing.T, dir string) (map[string]string, []string, string){
		"kiro": func(t *testing.T, dir string) (map[string]string, []string, string) {
			p := func(s float64, x string) string {
				return `{"id":"i","timestamp":"` + t0.Add(time.Duration(s*float64(time.Second))).Format("2006-01-02T15:04:05.000Z") + `","payload":` + x + `}`
			}
			return kiroSession(t, dir, []string{
				p(0, `{"type":"user","content":"go"}`),
				p(1, `{"type":"assistant","content":"r","operationType":"Reasoning"}`),
				p(2, `{"type":"tool_call","toolCallId":"c","toolName":"bash","status":"pending","args":{"command":"sleep 7"}}`),
				p(9, `{"type":"tool_result","toolCallId":"c","status":"completed","content":"ok"}`),
				p(11, `{"type":"assistant","content":"done","operationType":"Say"}`),
				p(11.1, `{"type":"turn_end"}`),
				p(20, `{"type":"user","content":"more"}`),
				p(22, `{"type":"tool_call","toolCallId":"d","toolName":"x","status":"pending","args":{}}`),
			}), nil, "k1"
		},
		"harness-agent": func(t *testing.T, dir string) (map[string]string, []string, string) {
			call := func(id, name, args string) string {
				return `{"role":"assistant","content":"","tool_calls":[{"id":"` + id + `","function":{"name":"` + name + `","arguments":"` + args + `"}}]}`
			}
			vars := haSession(t, dir, []string{
				haLine(0, "message", `{"role":"user","content":"go"}`),
				haLine(2, "message", call("c", "shell", `{\"command\":\"sleep 7\"}`)),
				haLine(9, "message", `{"role":"tool","content":"ok","tool_call_id":"c"}`),
				haLine(11, "message", `{"role":"assistant","content":"done"}`),
				haLine(20, "message", `{"role":"user","content":"more"}`),
				haLine(22, "message", call("d", "x", "{}")),
			})
			return vars, nil, "h1"
		},
		"opencode": func(t *testing.T, dir string) (map[string]string, []string, string) {
			export := fmt.Sprintf(`{"info":{"id":"ses_o"},"messages":[
			 {"type":"user","text":"go","time":{"created":%d}},
			 {"type":"assistant","time":{"created":%d,"firstToken":%d,"streamed":%d,"completed":%d},"content":[
			  {"type":"reasoning","text":"r","time":{"created":%d,"completed":%d}},
			  {"type":"tool","id":"call_1","name":"bash","time":{"created":%d,"ran":%d,"completed":%d},"state":{"status":"completed","input":{"command":"sleep 7"},"content":"ok"}}]},
			 {"type":"assistant","time":{"created":%d,"streamed":%d,"completed":%d},"content":[{"type":"text","text":"done"}]},
			 {"type":"idle","time":{"created":%d}},
			 {"type":"user","text":"more","time":{"created":%d}},
			 {"type":"assistant","time":{"created":%d},"content":[
			  {"type":"tool","id":"call_1","name":"x","time":{"created":%d},"state":{"status":"running","input":{}}}]}]}`,
				// The second call reuses the first's provider id: paired by
				// that id, it would be a duplicate and not counted.
				ms(0), ms(0.1), ms(0.5), ms(2), ms(9.1), ms(0.5), ms(1.5), ms(2), ms(2.01), ms(9),
				ms(9.1), ms(11), ms(11.1), ms(11.2), ms(20), ms(20.1), ms(22))
			return nil, opencodeExporting(t, dir, export), "ses_o"
		},
		"agy": func(t *testing.T, dir string) (map[string]string, []string, string) {
			return agyConversation(t, dir, []agyTestStep{
				{14, cat(pbVarintField(1, 14), agyMeta(ns(0), 0), pbMsg(19, pbStr(2, "go")))},
				{15, cat(pbVarintField(1, 15), agyMeta(ns(0.2), ns(2)), pbMsg(20, pbStr(3, "r"),
					pbMsg(7, pbStr(1, "call_7"), pbStr(2, "bash"), pbStr(3, `{"command":"sleep 7"}`))))},
				{132, cat(pbVarintField(1, 132), agyMeta(ns(1), ns(9), pbMsg(4, pbStr(1, "call_7"), pbStr(2, "bash"))),
					pbMsg(140, pbMsg(2, pbStr(1, "ok"))))},
				{15, cat(pbVarintField(1, 15), agyMeta(ns(9.1), ns(11)), pbMsg(20, pbStr(1, "done")))},
				{14, cat(pbVarintField(1, 14), agyMeta(ns(20), 0), pbMsg(19, pbStr(2, "more")))},
				{15, cat(pbVarintField(1, 15), agyMeta(ns(20.1), ns(22)), pbMsg(20,
					pbMsg(7, pbStr(1, "call_8"), pbStr(2, "x"), pbStr(3, `{}`))))},
				// Its call did not end: no 5.8.
				{132, cat(pbVarintField(1, 132), agyMeta(ns(21), 0, pbMsg(4, pbStr(1, "call_8"), pbStr(2, "x"))))},
			}), nil, "G"
		},
	}
	s := int64(time.Second)
	for kind, fx := range stores {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			vars, bins, id := fx(t, dir)
			resp, _ := serve(t, transcriptproto.Request{Op: transcriptproto.OpTiming, Dir: dir, Session: id, Top: 2,
				Stores: []transcriptproto.Store{{Kind: kind, Bins: bins}}}, vars)
			tm := resp.Timing
			if resp.Status != transcriptproto.StatusOK || tm == nil {
				t.Fatalf("%+v", resp)
			}
			got := fmt.Sprintf("first %d last %d tool %d model %d gap %d calls %d open %d",
				tm.FirstNs-t0.UnixNano(), tm.LastNs-t0.UnixNano(), tm.ToolNs, tm.ModelNs, tm.GapNs, tm.Calls, tm.OpenCalls)
			want := fmt.Sprintf("first %d last %d tool %d model %d gap %d calls %d open %d", 0, 22*s, 7*s, 6*s, 9*s, 2, 1)
			if got != want {
				t.Fatalf("\n got %s\nwant %s", got, want)
			}
			if len(tm.Top) != 2 || tm.Top[0].DurationNs != 7*s || tm.Top[0].Args != "sleep 7" || tm.Top[0].Open || !tm.Top[1].Open {
				t.Fatalf("top %+v", tm.Top)
			}
		})
	}
}

// harness-agent runs one answer's calls in turn: the second one's time starts
// when the first ended, not when the model asked for both.
func TestTimingOfCallsRunInTurn(t *testing.T) {
	dir := t.TempDir()
	vars := haSession(t, dir, []string{
		haLine(0, "message", `{"role":"user","content":"go"}`),
		haLine(1, "message", `{"role":"assistant","content":"","tool_calls":[{"id":"a","function":{"name":"read","arguments":"{}"}},{"id":"b","function":{"name":"edit","arguments":"{}"}}]}`),
		haLine(9, "message", `{"role":"tool","content":"1","tool_call_id":"a"}`),
		haLine(11, "message", `{"role":"tool","content":"2","tool_call_id":"b"}`),
		haLine(14, "message", `{"role":"assistant","content":"done"}`),
	})
	resp, _ := serve(t, transcriptproto.Request{Op: transcriptproto.OpTiming, Dir: dir, Top: 5, Stores: []transcriptproto.Store{{Kind: "harness-agent"}}}, vars)
	s := int64(time.Second)
	tm := resp.Timing
	if tm == nil || tm.ToolNs != 10*s || tm.ModelNs != 4*s || tm.GapNs != 0 || tm.OpenCalls != 0 || len(tm.Top) != 2 ||
		tm.Top[0].DurationNs != 8*s || tm.Top[1].DurationNs != 2*s {
		t.Fatalf("%+v", tm)
	}
}

// A store timing does not measure says so instead of answering zeros. Every
// store is measured today, so one is taken out to keep the answer proven for
// the next store added.
func TestTimingUnmeasuredStoreSaysSo(t *testing.T) {
	delete(timingKinds, "kiro")
	t.Cleanup(func() { timingKinds["kiro"] = true })
	dir := t.TempDir()
	vars, bins, id := conversationFixtures["kiro"](t, dir)
	resp, _ := serve(t, transcriptproto.Request{Op: transcriptproto.OpTiming, Dir: dir, Top: 5,
		Stores: []transcriptproto.Store{{Kind: "kiro", Bins: bins}}}, vars)
	tm := resp.Timing
	if resp.Status != transcriptproto.StatusOK || resp.Agent != "kiro" || resp.Session != id || tm == nil ||
		!tm.Unsupported || tm.Calls != 0 || tm.FirstNs != 0 || len(tm.Top) != 0 {
		t.Fatalf("%+v / %+v", resp, tm)
	}
}

// opencode keeps no time on a text part, and an older answer has no
// time.streamed, only time.completed, which comes after the answer's calls
// ran: text written before a call is stamped when the call was made, so the
// entries stay in order.
func TestOpencodeTextBeforeACallStaysBeforeIt(t *testing.T) {
	exp := `{"messages":[
	 {"type":"user","text":"go","time":{"created":1000}},
	 {"type":"assistant","time":{"created":1100,"completed":9100},"content":[
	  {"type":"text","text":"A"},
	  {"type":"tool","name":"bash","time":{"created":2000,"completed":9000},"state":{"input":{"command":"ls"},"output":"ok"}},
	  {"type":"text","text":"B"}]}]}`
	var got []string
	if err := opencodeMessages(strings.NewReader(exp), func(m Message) {
		got = append(got, fmt.Sprintf("%s@%d", m.Role, m.Time.UnixMilli()))
	}); err != nil {
		t.Fatal(err)
	}
	if g := strings.Join(got, " "); g != "user@1000 assistant@2000 tool_use@2000 tool_result@9000 assistant@9100" {
		t.Fatalf("%s", g)
	}
}
