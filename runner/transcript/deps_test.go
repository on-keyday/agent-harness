package transcript

import (
	"os/exec"
	"strings"
	"testing"
)

// agent-runner must not build the stores. They were moved into the helper so
// that a store's format can change without a runner restart; one import that
// brings this package back into agent-runner undoes that silently, since the
// runner would still work. scripts/land.py reads the same `go list -deps` to
// say which daemons a landing needs restarted. The helper must build it: it
// is the only reader left.
func TestAgentRunnerDoesNotBuildTheStores(t *testing.T) {
	const pkg = "github.com/on-keyday/agent-harness/runner/transcript"
	deps := func(cmd string) map[string]bool {
		out, err := exec.Command("go", "list", "-deps", cmd).CombinedOutput()
		if err != nil {
			t.Fatalf("go list %s: %v\n%s", cmd, err, out)
		}
		m := map[string]bool{}
		for _, p := range strings.Fields(string(out)) {
			m[p] = true
		}
		return m
	}
	if deps("../../cmd/agent-runner")[pkg] {
		t.Errorf("agent-runner builds %s: a change to any store would need a runner restart again; reach the stores through the helper (runner/transcriptproto)", pkg)
	}
	if !deps("../../cmd/harness-transcript")[pkg] {
		t.Errorf("harness-transcript does not build %s", pkg)
	}
}
