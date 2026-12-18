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
		return `"timestamp":"` + t0.Add(time.Duration(s)*time.Second).Format(time.RFC3339Nano) + `","cwd":"` + dir + `"`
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
	ts := `"timestamp":"2026-12-19T00:00:00Z","cwd":"` + dir + `"`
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
		return `"timestamp":"` + t0.Add(time.Duration(s)*time.Second).Format(time.RFC3339Nano) + `","cwd":"` + dir + `"`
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
