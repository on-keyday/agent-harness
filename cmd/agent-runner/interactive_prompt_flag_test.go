package main

import (
	"bytes"
	"flag"
	"testing"

	"github.com/on-keyday/agent-harness/runner"
)

// --agent-interactive-prompt reaches the DEFAULT profile, the one the
// single-agent flags build, and an unknown value stops the runner at startup
// rather than at the first interactive open.
func TestAgentInteractivePromptFlag(t *testing.T) {
	build := func(args ...string) (runner.ProfileSet, error) {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		cfg := newMainConfig()
		cfg.bindFlags(fs)
		if err := fs.Parse(append([]string{"--roots", "/tmp"}, args...)); err != nil {
			t.Fatalf("parse: %v", err)
		}
		var warn bytes.Buffer
		return cfg.buildProfiles(&warn)
	}
	ps, err := build("--agent-bin", "kiro-cli",
		"--agent-interactive-argv", "chat {args}", "--agent-resume-interactive-argv", "chat --resume {args}",
		"--agent-interactive-prompt", "typed")
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := ps.Resolve(""); p.InteractivePrompt != runner.InteractivePromptTyped {
		t.Errorf("default profile InteractivePrompt = %v, want typed", p.InteractivePrompt)
	}
	ps, err = build()
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := ps.Resolve(""); p.InteractivePrompt != runner.InteractivePromptArgv {
		t.Errorf("unset: InteractivePrompt = %v, want argv", p.InteractivePrompt)
	}
	if _, err := build("--agent-interactive-prompt", "stdin"); err == nil {
		t.Error("an unknown --agent-interactive-prompt was accepted")
	}
	// typed with {prompt} in a template is refused, not half-applied.
	if _, err := build("--agent-interactive-argv", "{args} -- {prompt}", "--agent-resume-interactive-argv", "{args}",
		"--agent-interactive-prompt", "typed"); err == nil {
		t.Error("typed with {prompt} in the interactive template was accepted")
	}
}
