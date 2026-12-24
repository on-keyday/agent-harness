package main

import (
	"bytes"
	"flag"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

func resolveAgentsArgs(t *testing.T, args ...string) (*runner.AgentsState, *runner.AgentsWatcher, string, error) {
	t.Helper()
	c := newMainConfig()
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	c.bindFlags(fs)
	if err := fs.Parse(args); err != nil {
		t.Fatal(err)
	}
	explicit := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	var warn bytes.Buffer
	st, w, err := resolveAgents(c, explicit, func(protocol.RunnerAgents) error { return nil }, &warn)
	return st, w, warn.String(), err
}

func TestAgentsFileFlag(t *testing.T) {
	good := filepath.Join(t.TempDir(), "agents.json")
	if err := os.WriteFile(good, []byte(`{"agents":[{"bin":"/x/claude"},{"name":"box","bin":"/x/b-in-podman.sh"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	st, w, warn, err := resolveAgentsArgs(t, "--agents-file", good, "--agentskills-dir", "/s", "--agent-log-format", "x", "--transcript-helper", "/h")
	if err != nil || w == nil || strings.Join(st.Load().Names(), ",") != "claude,box" {
		t.Fatalf("err %v watcher %v", err, w)
	}
	// The warnings a start from flags prints.
	if !strings.Contains(warn, "box") || !strings.Contains(warn, "THIS HOST") {
		t.Fatalf("warnings %q", warn)
	}

	// Flags alone: as before, and nothing to watch.
	st, w, _, err = resolveAgentsArgs(t, "--agent-bin", "/x/codex", "--agent-profiles", `[{"name":"e","bin":"/x/e"}]`)
	if err != nil || w != nil || strings.Join(st.Load().Names(), ",") != "codex,e" {
		t.Fatalf("flags: err %v watcher %v", err, w)
	}
}

// Every flag that describes a profile is refused beside the file, one added
// later included.
func TestAgentsFileRefusesProfileFlags(t *testing.T) {
	good := filepath.Join(t.TempDir(), "agents.json")
	if err := os.WriteFile(good, []byte(`{"agents":[{"bin":"/x/claude"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	newMainConfig().bindFlags(fs)
	n := 0
	fs.VisitAll(func(f *flag.Flag) {
		if !strings.HasPrefix(f.Name, "agent") || agentsFileNotReplaced[f.Name] {
			return
		}
		n++
		if _, _, _, err := resolveAgentsArgs(t, "--agents-file", good, "--"+f.Name, "true"); err == nil || !strings.Contains(err.Error(), "--"+f.Name) {
			t.Errorf("--%s: err %v", f.Name, err)
		}
	})
	if n != 14 {
		t.Errorf("%d flags describe a profile; expected 14 — a new one needs a key in the agents file, or a line in agentsFileNotReplaced", n)
	}
}

// With no earlier set to keep, a file that cannot be used stops the start and
// says which file and why.
func TestAgentsFileUnusableAtStart(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte(`{"agents":[{"bin":"a","isolatd":true}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		filepath.Join(dir, "none.json"): "does not exist",
		bad:                             "isolatd",
		dir:                             "agents-file",
	} {
		if _, _, _, err := resolveAgentsArgs(t, "--agents-file", path); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), path) {
			t.Errorf("%s: err %v, want %q", path, err, want)
		}
	}
}

// What scripts/agents_file.py writes is what agent-runner reads, for every
// preset, each once as the default.
func TestAgentsFileFromThePresets(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3")
	}
	dir := t.TempDir()
	script := `
import os, sys
sys.path.insert(0, sys.argv[1])
import agent_presets, agents_file
from pathlib import Path
names = [n for n in agent_presets.KNOWN_AGENT_PRESETS if n != "sandbox"]
for n in names:
    rest = [m for m in names if m != n]
    agents_file.write(Path(sys.argv[2]) / (n + ".json"), agents_file.build({"agents": ",".join([n] + rest), "agent_args": "--x"}, os.environ.get("PATH", "")))
print(len(names))
`
	out, err := exec.Command(py, "-c", script, filepath.Join("..", "..", "scripts"), dir).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(files) < 10 {
		t.Fatalf("%d files, wrote %s", len(files), out)
	}
	for _, f := range files {
		data, _ := os.ReadFile(f)
		ps, err := runner.ParseAgentsFile(data)
		if err != nil {
			t.Errorf("%s: %v", filepath.Base(f), err)
			continue
		}
		if len(ps.Names()) != len(files) {
			t.Errorf("%s: %d agents, want %d", filepath.Base(f), len(ps.Names()), len(files))
		}
		if bad := ps.UndeclaredSandboxWrappers(); len(bad) > 0 {
			t.Errorf("%s: not isolated: %v", filepath.Base(f), bad)
		}
	}
}
