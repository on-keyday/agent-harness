package cli

import (
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func TestAgentStr(t *testing.T) {
	cases := []struct {
		bin      string
		injected bool
		want     string
	}{
		{"claude", true, "agent=claude+skills"},
		{"gemini", false, "agent=gemini"},
		{"bash", false, "agent=bash"},
		{"", false, "agent=?"},
		{"", true, "agent=?+skills"},
	}
	for _, c := range cases {
		if got := agentStr(c.bin, c.injected); got != c.want {
			t.Errorf("agentStr(%q,%v)=%q want %q", c.bin, c.injected, got, c.want)
		}
	}
}

func profileNames(names ...string) []protocol.AgentProfileName {
	ps := make([]protocol.AgentProfileName, len(names))
	for i, n := range names {
		ps[i].SetName([]uint8(n))
	}
	return ps
}

func TestAgentProfilesStr(t *testing.T) {
	// No +skills on a runner row: whether a task gets the skills is its
	// root's setting, marked on each root (RootLabel).
	cases := []struct {
		profiles []protocol.AgentProfileName
		bin      string
		want     string
	}{
		// Multi-profile runner: full set, in advertised order.
		{profileNames("claude", "codex"), "claude", "agent=claude,codex"},
		// Single advertised profile still renders from the profile list.
		{profileNames("codex"), "codex", "agent=codex"},
		// Legacy runner (no advertised profiles) falls back to AgentBin.
		{nil, "claude", "agent=claude"},
		{nil, "", "agent=?"},
	}
	for _, c := range cases {
		if got := agentProfilesStr(c.profiles, c.bin); got != c.want {
			t.Errorf("agentProfilesStr(%v,%q)=%q want %q", c.profiles, c.bin, got, c.want)
		}
	}
}
