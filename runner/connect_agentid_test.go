package runner

import "testing"

func TestAgentBinBase(t *testing.T) {
	cases := map[string]string{
		"claude":          "claude",
		"/usr/bin/gemini": "gemini",
		"./codex":         "codex",
		"bash":            "bash",
		"":                "", // empty stays empty (not ".")
	}
	for in, want := range cases {
		if got := agentBinBase(in); got != want {
			t.Errorf("agentBinBase(%q)=%q want %q", in, got, want)
		}
	}
}

func TestSkillsInjected(t *testing.T) {
	// The --roots rule per root: injected unless no-worktree without
	// force-inject; the hello says "every root injects".
	if !skillsInjected(RootsFromFlags([]string{"/r"}, false, false)) {
		t.Error("worktree mode should inject")
	}
	if skillsInjected(RootsFromFlags([]string{"/r"}, true, false)) {
		t.Error("no-worktree without force should NOT inject")
	}
	if !skillsInjected(RootsFromFlags([]string{"/r"}, true, true)) {
		t.Error("no-worktree with force should inject")
	}
}
