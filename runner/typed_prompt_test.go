package runner

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/termmode"
)

func TestParseInteractivePrompt(t *testing.T) {
	for in, want := range map[string]InteractivePrompt{"": InteractivePromptArgv, "argv": InteractivePromptArgv, "typed": InteractivePromptTyped} {
		got, err := ParseInteractivePrompt(in)
		if err != nil || got != want {
			t.Errorf("ParseInteractivePrompt(%q) = %v, %v; want %v", in, got, err, want)
		}
		if in != "" && got.String() != in {
			t.Errorf("%v.String() = %q, want %q", got, got.String(), in)
		}
	}
	if _, err := ParseInteractivePrompt("stdin"); err == nil {
		t.Error("an unknown spelling parsed")
	}
}

// typedKiro is the kiro preset's shape: no {prompt} in either interactive
// template, the prompt in both one-shot ones.
func typedKiro() AgentProfile {
	return AgentProfile{
		Name: "kiro", Bin: "kiro-cli",
		OneshotArgv:           []string{"chat", "--no-interactive", "{args}", "--", "{prompt}"},
		ResumeOneshotArgv:     []string{"chat", "--no-interactive", "--resume", "{args}", "--", "{prompt}"},
		InteractiveArgv:       []string{"chat", "{args}"},
		ResumeInteractiveArgv: []string{"chat", "--resume", "{args}"},
		InteractivePrompt:     InteractivePromptTyped,
	}
}

func TestTypedProfileRefusesPromptToken(t *testing.T) {
	for name, mut := range map[string]func(*AgentProfile){
		"fresh":  func(p *AgentProfile) { p.InteractiveArgv = []string{"chat", "{args}", "--", "{prompt}"} },
		"resume": func(p *AgentProfile) { p.ResumeInteractiveArgv = []string{"chat", "--resume", "--prompt={prompt}"} },
	} {
		p := typedKiro()
		mut(&p)
		if _, err := NewProfileSet(AgentProfile{Name: "claude", Bin: "claude"}, []AgentProfile{p}); err == nil {
			t.Errorf("%s: a typed profile with {prompt} in a template was accepted", name)
		}
	}
	if _, err := NewProfileSet(AgentProfile{Name: "claude", Bin: "claude"}, []AgentProfile{typedKiro()}); err != nil {
		t.Fatal(err)
	}
}

func TestParseAgentProfilesJSONCarriesInteractivePrompt(t *testing.T) {
	ps, err := ParseAgentProfilesJSON(`[{"name":"kiro","bin":"kiro-cli","interactivePrompt":"typed"},{"name":"codex","bin":"codex"}]`)
	if err != nil {
		t.Fatal(err)
	}
	if ps[0].InteractivePrompt != InteractivePromptTyped || ps[1].InteractivePrompt != InteractivePromptArgv {
		t.Errorf("got %v, %v", ps[0].InteractivePrompt, ps[1].InteractivePrompt)
	}
	if _, err := ParseAgentProfilesJSON(`[{"name":"kiro","bin":"kiro-cli","interactivePrompt":"stdin"}]`); err == nil {
		t.Error("an unknown interactivePrompt was accepted")
	}
}

func TestResolveExecTypedPrompt(t *testing.T) {
	ps, err := NewProfileSet(AgentProfile{Name: "claude", Bin: "claude",
		InteractiveArgv: []string{"{args}", "--", "{prompt}"}, ResumeInteractiveArgv: []string{"{args}", "--continue", "--", "{prompt}"}},
		[]AgentProfile{typedKiro()})
	if err != nil {
		t.Fatal(err)
	}
	const p = "line one\nline two"
	for _, c := range []struct {
		profile         string
		oneshot, resume bool
		argv, typed     string
	}{
		{"kiro", false, false, "chat", p},
		{"kiro", false, true, "chat --resume", p},
		// The one-shot templates carry the prompt in argv, typed or not.
		{"kiro", true, false, "chat --no-interactive -- " + p, ""},
		{"kiro", true, true, "chat --no-interactive --resume -- " + p, ""},
		// An argv profile is untouched.
		{"claude", false, false, "-- " + p, ""},
	} {
		_, argv, typed, err := resolveExec(ps, c.profile, c.oneshot, c.resume, nil, p)
		if err != nil {
			t.Fatalf("%+v: %v", c, err)
		}
		if got := strings.Join(argv, " "); got != c.argv || typed != c.typed {
			t.Errorf("%s oneshot=%v resume=%v: argv %q typed %q; want %q, %q", c.profile, c.oneshot, c.resume, got, typed, c.argv, c.typed)
		}
	}
	// No prompt: nothing to type.
	if _, argv, typed, _ := resolveExec(ps, "kiro", false, false, nil, ""); typed != "" || strings.Join(argv, " ") != "chat" {
		t.Errorf("no prompt: argv %v typed %q", argv, typed)
	}
	if _, _, _, err := resolveExec(ps, "kiro", false, false, nil, "a\x1b[201~b"); !errors.Is(err, errTypedPromptPasteEnd) {
		t.Errorf("a prompt holding ESC[201~: err %v, want errTypedPromptPasteEnd", err)
	}
}

func TestTypeInitialPromptWaitsForBracketedPaste(t *testing.T) {
	modes := termmode.New()
	cw := &captureWriter{}
	done := make(chan struct{})
	var form wakeForm
	var ready bool
	var err error
	go func() {
		form, ready, err = typeInitialPrompt(context.Background(), cw.write, modes, wakeInputFor("linux"), "fix it\nthen test")
		close(done)
	}()
	time.Sleep(5 * typedPromptPoll)
	if n := cw.writeCount(); n != 0 {
		t.Fatalf("typed %d writes before the agent turned bracketed paste on", n)
	}
	modes.Feed([]byte("\x1b[?2004h"))
	<-done
	if err != nil || !ready || form != wakePaste {
		t.Fatalf("form %v ready %v err %v", form, ready, err)
	}
	if got, want := cw.writeAt(0), "\x1b[200~fix it\nthen test\x1b[201~\r"; cw.writeCount() != 1 || got != want {
		t.Errorf("writes %d, first %q; want one %q", cw.writeCount(), got, want)
	}
}

func TestTypeInitialPromptNotReadyTypesNothing(t *testing.T) {
	old := typedPromptReadyTimeout
	typedPromptReadyTimeout = 3 * typedPromptPoll
	defer func() { typedPromptReadyTimeout = old }()
	cw := &captureWriter{}
	_, ready, err := typeInitialPrompt(context.Background(), cw.write, termmode.New(), wakeInputFor("linux"), "p")
	if ready || err != nil || cw.writeCount() != 0 {
		t.Errorf("ready %v err %v writes %d; want not ready, no error, nothing typed", ready, err, cw.writeCount())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ready, err := typeInitialPrompt(ctx, cw.write, termmode.New(), wakeInputFor("linux"), "p"); ready || !errors.Is(err, context.Canceled) || cw.writeCount() != 0 {
		t.Errorf("cancelled: ready %v err %v writes %d", ready, err, cw.writeCount())
	}
}
