package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"sort"
	"strings"

	"github.com/on-keyday/agent-harness/runner"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// agentsFileNotReplaced are the --agent* flags an agents file stands beside.
// Every other one describes a profile, and a flag added later does too until
// it is listed here.
var agentsFileNotReplaced = map[string]bool{
	"agents-file":      true,
	"agent-log-format": true, // ignored by every start (A-D32)
	"agentskills-dir":  true, // what tasks are given, not a profile
}

// resolveAgents is the runner's agent profiles: the --agents-file's, with the
// watcher that rereads it, or the --agent-* flags' and no watcher. Bins are
// resolved, with a line to warn for each that is not. explicit holds the flags
// set on the command line.
//
// A file that cannot be used stops the start: there is no earlier set to keep,
// and any other choice would serve agents nobody asked for.
func resolveAgents(c *mainConfig, explicit map[string]bool, send func(protocol.RunnerAgents) error, warn io.Writer) (*runner.AgentsState, *runner.AgentsWatcher, error) {
	if c.AgentsFile == "" {
		profiles, err := c.buildProfiles(warn)
		if err != nil {
			return nil, nil, err
		}
		if bad := profiles.ResolveBinPaths(); len(bad) > 0 {
			fmt.Fprintf(warn, "agent-runner: agent bin not resolvable now (kept verbatim; spawn will fail unless it appears on PATH) for %v\n", bad)
		}
		return runner.NewAgentsState(profiles), nil, nil
	}
	var conflicts []string
	for name := range explicit {
		if strings.HasPrefix(name, "agent") && !agentsFileNotReplaced[name] {
			conflicts = append(conflicts, "--"+name)
		}
	}
	if len(conflicts) > 0 {
		sort.Strings(conflicts)
		return nil, nil, fmt.Errorf("%s and --agents-file contradict each other: the file describes every agent profile", strings.Join(conflicts, ", "))
	}
	w := runner.NewAgentsWatcher(c.AgentsFile, send, slog.Default())
	err := w.Load()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, fmt.Errorf("--agents-file %s does not exist; `scripts/runner.sh up --agents NAME,…` writes one", c.AgentsFile)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("--agents-file %s: %w", c.AgentsFile, err)
	}
	warnProfiles(warn, w.State.Load())
	return w.State, w, nil
}
