package integration

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/on-keyday/agent-harness/runner"
)

// singleAgentProfile builds a minimal runner.ProfileSet with one profile
// ("default") at the given bin path and no argv templates (the runner falls
// back to its built-in defaults). It is the integration-suite equivalent of
// the old runner.Config.AgentBin single-binary field, now that
// runner.Config carries a full ProfileSet (see runner/agent_profile.go).
//
// No build tag: several suite files (e.g. activity_event_e2e_test.go) run
// without -tags integration, so this helper must be visible to both the
// tagged and untagged files in this package.
func singleAgentProfile(bin string) runner.ProfileSet {
	p := runner.AgentProfile{Name: "default", Bin: bin}
	if runtime.GOOS == "windows" && strings.HasSuffix(bin, ".sh") {
		// Windows starts no script by its #! line; see internal/testsh.
		first := filepath.ToSlash(bin)
		p.Bin = "sh"
		if filepath.Base(bin) == "fake-claude-slow.sh" {
			// A cancel ends only the agent's own process on Windows. The
			// script's sleep would live on and hold the output pipes, and with
			// them the task, for its 60 s.
			exe, err := os.Executable()
			if err != nil {
				panic(err)
			}
			p.Bin, first = exe, slowAgent
		}
		p.OneshotArgv = []string{first, "{args}", "-p", "{prompt}"}
		p.ResumeOneshotArgv = []string{first, "{args}", "--continue", "-p", "{prompt}"}
		p.InteractiveArgv = []string{first, "{args}"}
	}
	ps, err := runner.NewProfileSet(p, nil)
	if err != nil {
		// Never fails for one profile with these templates.
		panic(err)
	}
	if runtime.GOOS == "windows" {
		// cmd/agent-runner's own startup step. Without it a bare name is looked
		// up in the task's worktree and not on PATH.
		ps.ResolveBinPaths()
	}
	return ps
}
