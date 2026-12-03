package verb

import (
	"strings"
	"testing"
	"time"
)

func TestSessionNewBackgroundFlagsParse(t *testing.T) {
	act, _, err := ParseCLICommand(strings.Fields("session new --repo /r --background --agent claude --prompt triage --deadline 1h --turn-end lifecycle --quiet 2m --blocked 3m --queue-timeout 4m"), nil)
	if err != nil {
		t.Fatal(err)
	}
	a, ok := act.(SpawnAction)
	if !ok {
		t.Fatalf("action %T", act)
	}
	if !a.Background || a.Prompt != "triage" || a.Deadline != time.Hour || a.TurnEnd != "lifecycle" ||
		a.QuietFor != 2*time.Minute || a.BlockedFor != 3*time.Minute || a.QueueTimeout != 4*time.Minute {
		t.Fatalf("parsed %+v", a)
	}
	if a.Rows != 40 || a.Cols != 120 {
		t.Fatalf("default size %dx%d, want 40x120", a.Rows, a.Cols)
	}
	// --stream with --background needs no -d: background implies it.
	if _, _, err := ParseCLICommand(strings.Fields("session new --repo /r --stream --background --agent claude --prompt p --deadline 1h"), nil); err != nil {
		t.Fatalf("stream + background: %v", err)
	}
	if _, _, err := ParseCLICommand(strings.Fields("session new --repo /r --stream"), nil); err == nil {
		t.Fatal("stream without detach or background accepted")
	}
	if _, _, err := ParseCLICommand(strings.Fields("session new --repo /r --background --foreground"), nil); err == nil {
		t.Fatal("both run modes accepted")
	}
	if _, _, err := ParseCLICommand(strings.Fields("session new --repo /r --background --turn-end sometimes"), nil); err == nil {
		t.Fatal("an undefined --turn-end accepted")
	}
}

func TestSessionModeVerbParses(t *testing.T) {
	id := strings.Repeat("ab", 16)
	act, _, err := ParseCLICommand(strings.Fields("session mode "+id+" background --deadline 30m --turn-end any"), nil)
	if err != nil {
		t.Fatal(err)
	}
	a, ok := act.(SessionAction)
	if !ok || a.Sub != "mode" || a.TaskID != id || a.Mode != "background" || a.Deadline != 30*time.Minute || a.TurnEnd != "any" {
		t.Fatalf("parsed %T %+v", act, act)
	}
	if bg, err := ParseRunModeWord("foreground"); err != nil || bg {
		t.Fatalf("foreground: %v %v", bg, err)
	}
	if _, err := ParseRunModeWord("sideways"); err == nil {
		t.Fatal("an undefined mode word accepted")
	}
}

// A3 (A-D29): --oneshot needs the prompt it runs, and is a PTY session, not an
// event stream; it takes either run mode.
func TestSessionNewOneshotFlag(t *testing.T) {
	act, _, err := ParseCLICommand(strings.Fields("session new --repo /r -d --oneshot --agent claude --prompt triage"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if a, ok := act.(SpawnAction); !ok || !a.Oneshot {
		t.Fatalf("parsed %+v", act)
	}
	if _, _, err := ParseCLICommand(strings.Fields("session new --repo /r --background --oneshot --agent claude --prompt p --deadline 1h"), nil); err != nil {
		t.Fatalf("background oneshot: %v", err)
	}
	if _, _, err := ParseCLICommand(strings.Fields("session new --repo /r -d --oneshot --agent claude"), nil); err == nil || !strings.Contains(err.Error(), "prompt") {
		t.Fatalf("--oneshot without --prompt: %v", err)
	}
	if _, _, err := ParseCLICommand(strings.Fields("session new --repo /r -d --oneshot --stream --agent claude --prompt p"), nil); err == nil {
		t.Fatal("--oneshot with --stream accepted")
	}
}

// A3 (A-D31): submit is gone from every surface; session new --oneshot
// replaces it.
func TestSubmitVerbIsGone(t *testing.T) {
	// An unknown verb is (nil, false, nil): not handled, not an error.
	if act, handled, err := ParseCLICommand(strings.Fields("submit --repo /r --task hi"), nil); handled || act != nil {
		t.Fatalf("submit still parses: %+v, %v", act, err)
	}
	for _, s := range Verbs {
		if len(s.Path) == 1 && s.Path[0] == "submit" {
			t.Fatal("a submit row is still declared")
		}
	}
}

// A-D33: --pty / --no-pty choose the PTY on either mode; neither leaves the
// mode's default to the server. They are two answers to one question, and a
// stream session has no PTY to ask for.
func TestSessionNewPtyFlags(t *testing.T) {
	for _, c := range []struct {
		line       string
		pty, noPTY bool
	}{
		{"session new --repo /r -d --no-pty --agent bash", false, true},
		{"session new --repo /r -d --oneshot --pty --agent bash --prompt p", true, false},
		{"session new --repo /r -d --agent bash", false, false},
		{"session new --resume 0123456789abcdef0123456789abcdef --exact -d --no-pty", false, true},
		{"session new --repo /r -d --stream --no-pty --agent claude", false, true},
	} {
		act, _, err := ParseCLICommand(strings.Fields(c.line), nil)
		if err != nil {
			t.Fatalf("%s: %v", c.line, err)
		}
		a, ok := act.(SpawnAction)
		if !ok || a.Pty != c.pty || a.NoPty != c.noPTY {
			t.Fatalf("%s: parsed %+v", c.line, act)
		}
	}
	for _, line := range []string{
		"session new --repo /r -d --pty --no-pty --agent bash",
		"session new --repo /r -d --stream --pty --agent claude",
	} {
		if _, _, err := ParseCLICommand(strings.Fields(line), nil); err == nil {
			t.Fatalf("%s: accepted", line)
		}
	}
}

// Roots-file spec D10: --worktree / --no-worktree and --inject / --no-inject
// are each two answers to one question; an exact resume takes the task's
// recorded mode.
func TestSessionNewLayoutFlags(t *testing.T) {
	act, _, err := ParseCLICommand(strings.Fields("session new --repo /r -d --no-worktree --inject --agent bash"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if a, ok := act.(SpawnAction); !ok || !a.NoWorktree || a.Worktree || !a.Inject || a.NoInject {
		t.Fatalf("parsed %+v", act)
	}
	for _, line := range []string{
		"session new --repo /r -d --worktree --no-worktree --agent bash",
		"session new --repo /r -d --inject --no-inject --agent bash",
		"session new --resume 0123456789abcdef0123456789abcdef --exact -d --no-worktree",
		"schedule new --cron @daily --repo /r --agent bash --prompt p --deadline 1h --worktree --no-worktree",
	} {
		if _, _, err := ParseCLICommand(strings.Fields(line), nil); err == nil {
			t.Fatalf("%s: accepted", line)
		}
	}
}
