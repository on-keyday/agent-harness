package verb

import (
	"strings"
	"testing"
)

// --render draws an attached session through a local terminal model
// (docs/superpowers/specs/2026-12-19-rendered-attach-design.md): on `session
// attach`, and on a `session new` that attaches.
func TestRenderFlagParses(t *testing.T) {
	const id = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	for _, tc := range []struct {
		line string
		want bool
	}{
		{"session attach --render " + id, true},
		{"session attach " + id, false},
	} {
		act, _, err := ParseCLICommand(strings.Fields(tc.line), nil)
		if err != nil {
			t.Fatalf("%s: %v", tc.line, err)
		}
		if a, ok := act.(SessionAction); !ok || a.Render != tc.want {
			t.Fatalf("%s: %+v, want Render %v", tc.line, act, tc.want)
		}
	}
	for _, tc := range []struct {
		line string
		want bool
	}{
		{"session new --render --repo /r", true},
		{"session new --repo /r", false},
	} {
		act, _, err := ParseCLICommand(strings.Fields(tc.line), nil)
		if err != nil {
			t.Fatalf("%s: %v", tc.line, err)
		}
		if a, ok := act.(SpawnAction); !ok || a.Render != tc.want {
			t.Fatalf("%s: %+v, want Render %v", tc.line, act, tc.want)
		}
	}
}

// Where nothing is attached there is no terminal to draw: refused, never
// silently ignored (plan Review Focus 5).
func TestSessionNewRenderNeedsAnAttachedTerminal(t *testing.T) {
	for _, extra := range []string{
		"-d",
		"--background --agent a --prompt p --deadline 1h",
		"--stream --detach",
		"--oneshot --prompt p",
	} {
		line := "session new --repo /r --render " + extra
		_, _, err := ParseCLICommand(strings.Fields(line), nil)
		if err == nil || !strings.Contains(err.Error(), "attached terminal session") {
			t.Errorf("%s: err %v, want a refusal naming an attached terminal session", line, err)
		}
	}
}
