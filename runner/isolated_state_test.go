package runner

import "testing"

// RunnerHello.isolated_state: set when any profile hands its agent wrapper
// --isolated-state, so the server never answers a read about a host-state
// task from this slot, nor the reverse.
func TestHelloIsolatedState(t *testing.T) {
	cases := []struct {
		name  string
		def   []string
		extra []string
		want  bool
	}{
		{name: "no profile isolates", def: []string{"--dangerously-skip-permissions"}, want: false},
		{name: "the default profile", def: []string{"--runtime=runsc", "--isolated-state"}, want: true},
		{name: "a later form with a value", def: []string{"--isolated-state=vol"}, want: true},
		{name: "an extra profile", def: nil, extra: []string{"--isolated-state"}, want: true},
		{name: "after -- it is the agent's own argument", def: []string{"--", "--isolated-state"}, want: false},
		{name: "a lookalike", def: []string{"--isolated-statefoo"}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var extra []AgentProfile
			if tc.extra != nil {
				extra = []AgentProfile{{Name: "sandbox-claude", Bin: "claude-in-podman.sh", AgentArgs: tc.extra}}
			}
			ps, err := NewProfileSet(AgentProfile{Name: "claude", Bin: "claude", AgentArgs: tc.def}, extra)
			if err != nil {
				t.Fatal(err)
			}
			hh := buildRunnerHello(Config{MaxTasks: 1, Profiles: ps})
			if got := hh.IsolatedState(); got != tc.want {
				t.Fatalf("isolated_state %t, want %t", got, tc.want)
			}
		})
	}
}
