package runner

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestProfileSetResolve(t *testing.T) {
	def := AgentProfile{Name: "claude", Bin: "claude"}
	ps, err := NewProfileSet(def, []AgentProfile{{Name: "codex", Bin: "codex"}})
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := ps.Resolve(""); p.Name != "claude" {
		t.Fatalf("empty→default got %q", p.Name)
	}
	if p, _ := ps.Resolve("codex"); p.Bin != "codex" {
		t.Fatalf("got %q", p.Bin)
	}
	if _, err := ps.Resolve("gemini"); err == nil {
		t.Fatal("unknown must error")
	}
}

func TestProfileSetDupName(t *testing.T) {
	_, err := NewProfileSet(AgentProfile{Name: "claude"}, []AgentProfile{{Name: "claude"}})
	if err == nil {
		t.Fatal("dup name must error")
	}
}

func TestProfileSetDupNameAcrossExeSuffix(t *testing.T) {
	_, err := NewProfileSet(AgentProfile{Name: "claude"}, []AgentProfile{{Name: "claude.exe"}})
	if err == nil {
		t.Fatal("claude + claude.exe denote the same profile; dup must error")
	}
}

func TestProfileSetResolveAcrossExeSuffix(t *testing.T) {
	ps, err := NewProfileSet(AgentProfile{Name: "claude.exe", Bin: "C:/bin/claude.exe"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := ps.Resolve("claude")
	if err != nil {
		t.Fatalf("Resolve(claude) against profile claude.exe: %v", err)
	}
	if p.Bin != "C:/bin/claude.exe" {
		t.Fatalf("got Bin %q", p.Bin)
	}
}

func TestParseAgentProfilesJSON(t *testing.T) {
	ps, err := ParseAgentProfilesJSON(`[{"name":"codex","bin":"codex","oneshotArgv":["exec","{args}","{prompt}"],"resumeOneshotArgv":["exec","resume","--last","{args}","{prompt}"]}]`)
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 1 || ps[0].Name != "codex" {
		t.Fatalf("got %+v", ps)
	}
}

func TestParseAgentProfilesJSONAcceptsLogFormat(t *testing.T) {
	// Ignored since A3, but an --agent-profiles replayed from an older argv
	// still carries it, and the runner must still start (spec A-D32).
	got, err := ParseAgentProfilesJSON(`[{"name":"codex","bin":"codex","logFormat":"codex-jsonl"},{"name":"weird","bin":"weird","logFormat":"nonsense"}]`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(got) != 2 || got[0].Name != "codex" || got[1].Name != "weird" {
		t.Fatalf("got %+v, want the codex and weird profiles", got)
	}
}

func TestParseAgentProfilesJSONCarriesStreamAdapter(t *testing.T) {
	// The key is accepted by the parser AND named in --agent-profiles' help
	// text; it shipped in the parser first and the help text listed every
	// other key, so a caller reading the flag had no way to learn it exists.
	got, err := ParseAgentProfilesJSON(`[{"name":"claude","bin":"claude","streamAdapter":"/opt/harness-stream-adapter"}]`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(got) != 1 || got[0].StreamAdapter != "/opt/harness-stream-adapter" {
		t.Fatalf("got %+v, want one profile carrying the adapter path", got)
	}
	if !got[0].ServesStream() {
		t.Error("ServesStream() = false for a profile with an adapter")
	}
}

// TestExtraProfileAgentArgsReachEveryLaunch feeds the --agent-profiles JSON
// shape scripts/agent_presets.py emits for a sandbox-* twin: its
// act-without-asking flag rides `agentArgs`, because runner --agent-args
// reaches the default profile only. The flag must land in the argv of every
// launch mode, ahead of the per-task extras.
func TestExtraProfileAgentArgsReachEveryLaunch(t *testing.T) {
	extra, err := ParseAgentProfilesJSON(`[{"name":"sandbox-codex","bin":"codex-in-podman.sh",` +
		`"agentArgs":["--dangerously-bypass-approvals-and-sandbox"],` +
		`"oneshotArgv":["exec","--json","{args}","{prompt}"],` +
		`"resumeOneshotArgv":["exec","--json","resume","--last","{args}","{prompt}"],` +
		`"interactiveArgv":["--no-daemon","{args}","{prompt}"],` +
		`"resumeInteractiveArgv":["resume","--last","--no-daemon","{args}","{prompt}"]}]`)
	if err != nil {
		t.Fatal(err)
	}
	ps, err := NewProfileSet(AgentProfile{Name: "claude", Bin: "claude"}, extra)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		oneshot, resume bool
		want            string
	}{
		{true, false, "exec --json --dangerously-bypass-approvals-and-sandbox --task-flag do it"},
		{true, true, "exec --json resume --last --dangerously-bypass-approvals-and-sandbox --task-flag do it"},
		{false, false, "--no-daemon --dangerously-bypass-approvals-and-sandbox --task-flag do it"},
		{false, true, "resume --last --no-daemon --dangerously-bypass-approvals-and-sandbox --task-flag do it"},
	} {
		_, argv, _, err := resolveExec(ps, "sandbox-codex", c.oneshot, c.resume, []string{"--task-flag"}, "do it")
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(argv, " "); got != c.want {
			t.Errorf("oneshot=%v resume=%v: argv %q, want %q", c.oneshot, c.resume, got, c.want)
		}
	}
	// The default profile's empty baseline must not borrow the extra's flag.
	_, argv, _, _ := resolveExec(ps, "", false, false, nil, "")
	if strings.Contains(strings.Join(argv, " "), "dangerously") {
		t.Errorf("default profile argv %v carries the sandbox flag", argv)
	}
}

// exeSuffix is what makes a file an executable to exec.LookPath on Windows,
// which reads the extension and not the mode.
var exeSuffix = map[string]string{"windows": ".exe"}[runtime.GOOS]

func TestUnresolvableStreamAdapters(t *testing.T) {
	binDir := t.TempDir()
	adapter := filepath.Join(binDir, "fake-stream-adapter"+exeSuffix)
	if err := os.WriteFile(adapter, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	ps, err := NewProfileSet(
		AgentProfile{Name: "claude", Bin: "claude", StreamAdapter: adapter},
		[]AgentProfile{
			// No adapter at all: this profile refuses event-stream tasks by
			// design, which is not a misconfiguration and must not warn.
			{Name: "codex", Bin: "codex"},
			{Name: "stale", Bin: "stale", StreamAdapter: filepath.Join(binDir, "not-built-yet")},
		},
	)
	if err != nil {
		t.Fatalf("NewProfileSet: %v", err)
	}

	got := ps.UnresolvableStreamAdapters()
	if len(got) != 1 || !strings.Contains(got[0], "stale") {
		t.Fatalf("got %v, want exactly one warning, for the \"stale\" profile", got)
	}

	// Reporting only: the path is not rewritten, because it is re-read per
	// task so an adapter built after startup still works.
	p, _ := ps.Resolve("stale")
	if p.StreamAdapter != filepath.Join(binDir, "not-built-yet") {
		t.Errorf("StreamAdapter = %q, want kept verbatim", p.StreamAdapter)
	}
}

func TestResolveBinPaths(t *testing.T) {
	binDir := t.TempDir()
	fake := filepath.Join(binDir, "fakeagent"+exeSuffix)
	if err := os.WriteFile(fake, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	ps, err := NewProfileSet(
		AgentProfile{Name: "fakeagent", Bin: "fakeagent"},
		[]AgentProfile{
			{Name: "missing", Bin: "no-such-agent-bin-xyz"},
			{Name: "abs", Bin: fake},
		},
	)
	if err != nil {
		t.Fatalf("NewProfileSet: %v", err)
	}

	warns := ps.ResolveBinPaths()
	if len(warns) != 1 || !strings.Contains(warns[0], "missing") {
		t.Fatalf("warnings = %v, want exactly one for profile \"missing\"", warns)
	}

	p, _ := ps.Resolve("fakeagent")
	if p.Bin != fake {
		t.Errorf("bare name: Bin = %q, want %q", p.Bin, fake)
	}
	if !filepath.IsAbs(p.Bin) {
		t.Errorf("bare name: Bin %q not absolute", p.Bin)
	}
	if p, _ = ps.Resolve("missing"); p.Bin != "no-such-agent-bin-xyz" {
		t.Errorf("unresolvable Bin changed to %q, want kept as-is", p.Bin)
	}
	if p, _ = ps.Resolve("abs"); p.Bin != fake {
		t.Errorf("absolute Bin changed to %q, want unchanged %q", p.Bin, fake)
	}
}

func TestResolveBinPathsRelativeWithSeparator(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "fakeagent"+exeSuffix)
	if err := os.WriteFile(fake, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)

	ps, err := NewProfileSet(AgentProfile{Name: "rel", Bin: "./fakeagent"}, nil)
	if err != nil {
		t.Fatalf("NewProfileSet: %v", err)
	}
	if warns := ps.ResolveBinPaths(); len(warns) != 0 {
		t.Fatalf("warnings = %v, want none", warns)
	}
	p, _ := ps.Resolve("rel")
	if !filepath.IsAbs(p.Bin) {
		t.Errorf("relative Bin = %q, want absolute (a worktree-relative Dir join must not reinterpret it)", p.Bin)
	}
	if got, err := filepath.EvalSymlinks(p.Bin); err != nil || got != mustEvalSymlinks(t, fake) {
		t.Errorf("relative Bin resolved to %q (%v), want %q", p.Bin, err, fake)
	}
}

func mustEvalSymlinks(t *testing.T, p string) string {
	t.Helper()
	out, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// An entry on a profile that does not say it is isolated is refused at
// startup: it would never run, and the likeliest cause is the declaration
// left out, which would put exec_run on the host (exec-place spec P2).
func TestProfileSetRefusesAnExecEntryWithoutIsolation(t *testing.T) {
	if _, err := NewProfileSet(AgentProfile{Name: "a", Bin: "a", ExecEntry: []string{"/opt/enter"}}, nil); err == nil || !strings.Contains(err.Error(), "not isolated") {
		t.Errorf("an entry on a profile that is not isolated: %v", err)
	}
	if _, err := NewProfileSet(AgentProfile{Name: "a", Bin: "a"}, []AgentProfile{{Name: "b", Bin: "b", Isolated: true, ExecEntry: []string{""}}}); err == nil || !strings.Contains(err.Error(), "no program") {
		t.Errorf("an entry naming no program: %v", err)
	}
	// The positive control: both declarations together are accepted.
	if _, err := NewProfileSet(AgentProfile{Name: "a", Bin: "a", Isolated: true, ExecEntry: []string{"/opt/enter", "--"}}, nil); err != nil {
		t.Errorf("an isolated profile with an entry: %v", err)
	}
}

func TestParseAgentProfilesJSONCarriesIsolation(t *testing.T) {
	ps, err := ParseAgentProfilesJSON(`[{"name":"boxed","bin":"launch","isolated":true,"execEntry":["/opt/enter","--"]},{"name":"plain","bin":"plain"}]`)
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 2 || !ps[0].Isolated || len(ps[0].ExecEntry) != 2 || ps[0].ExecEntry[0] != "/opt/enter" {
		t.Fatalf("isolated profile: %+v", ps)
	}
	if ps[1].Isolated || len(ps[1].ExecEntry) != 0 {
		t.Fatalf("a profile that says nothing is not isolated: %+v", ps[1])
	}
}

func TestStreamOnlyNeedsAnAdapter(t *testing.T) {
	extra, err := ParseAgentProfilesJSON(`[{"name":"s","bin":"s","streamAdapter":"/a","streamOnly":true}]`)
	if err != nil {
		t.Fatal(err)
	}
	ps, err := NewProfileSet(AgentProfile{Name: "claude", Bin: "claude"}, extra)
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := ps.Resolve("s"); !p.StreamOnly {
		t.Error("streamOnly was not carried")
	}
	if p, _ := ps.Resolve(""); p.StreamOnly {
		t.Error("the default profile is stream-only without the declaration")
	}
	if _, err := NewProfileSet(AgentProfile{Name: "s", Bin: "s", StreamOnly: true}, nil); err == nil {
		t.Error("streamOnly without a streamAdapter was accepted")
	}
}
