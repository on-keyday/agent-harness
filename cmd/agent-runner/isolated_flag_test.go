package main

import (
	"bytes"
	"flag"
	"io"
	"reflect"
	"strings"
	"testing"
)

// --agent-isolated and --agent-exec-entry reach the DEFAULT profile, in the
// form the --agents preset expansion writes them: both as flag/value pairs.
func TestAgentIsolatedFlag(t *testing.T) {
	parse := func(args ...string) (*mainConfig, error) {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		cfg := newMainConfig()
		cfg.bindFlags(fs)
		return cfg, fs.Parse(append([]string{"--roots", "/tmp"}, args...))
	}
	cfg, err := parse("--agent-isolated", "true", "--agent-exec-entry", "/abs/enter.sh --", "--agent-forward-entry", "/abs/enter.sh -- helper forward-stdio", "--agent-bin", "bash")
	if err != nil {
		t.Fatal(err)
	}
	var warn bytes.Buffer
	ps, err := cfg.buildProfiles(&warn)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := ps.Resolve("")
	if !p.Isolated || !reflect.DeepEqual(p.ExecEntry, []string{"/abs/enter.sh", "--"}) {
		t.Errorf("default profile Isolated=%v ExecEntry=%q, want true and the entry", p.Isolated, p.ExecEntry)
	}
	if want := []string{"/abs/enter.sh", "--", "helper", "forward-stdio"}; !reflect.DeepEqual(p.ForwardEntry, want) {
		t.Errorf("default profile ForwardEntry=%q, want %q", p.ForwardEntry, want)
	}
	// The value is consumed: --agent-bin after it is still read as a flag.
	if cfg.AgentBin != "bash" {
		t.Errorf("AgentBin = %q: --agent-isolated did not take its value", cfg.AgentBin)
	}

	// Control: without the flag the default profile is not isolated.
	cfg, err = parse()
	if err != nil {
		t.Fatal(err)
	}
	ps, err = cfg.buildProfiles(&warn)
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := ps.Resolve(""); p.Isolated || len(p.ExecEntry) != 0 {
		t.Errorf("default profile Isolated=%v ExecEntry=%q without the flags", p.Isolated, p.ExecEntry)
	}

	// --agent-stream-only likewise, and needs an adapter.
	cfg, err = parse("--agent-stream-only", "true", "--agent-stream-adapter", "/abs/adapter", "--agent-bin", "bash")
	if err != nil {
		t.Fatal(err)
	}
	ps, err = cfg.buildProfiles(&warn)
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := ps.Resolve(""); !p.StreamOnly || cfg.AgentBin != "bash" {
		t.Errorf("default profile StreamOnly=%v AgentBin=%q", p.StreamOnly, cfg.AgentBin)
	}
	cfg, err = parse("--agent-stream-only", "true")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.buildProfiles(&warn); err == nil {
		t.Error("--agent-stream-only without --agent-stream-adapter was accepted")
	}

	// A value that is not a bool stops the runner at startup.
	if _, err := parse("--agent-isolated", "maybe"); err == nil {
		t.Error("--agent-isolated maybe was accepted")
	}
	// An entry without the declaration is refused: it would never be used.
	cfg, err = parse("--agent-exec-entry", "/abs/enter.sh")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.buildProfiles(&warn); err == nil {
		t.Error("--agent-exec-entry without --agent-isolated was accepted")
	}
	cfg, err = parse("--agent-forward-entry", "/abs/enter.sh")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.buildProfiles(&warn); err == nil {
		t.Error("--agent-forward-entry without --agent-isolated was accepted")
	}
}

// A sandbox wrapper as a profile's bin with no isolation declared is what a
// slot restarted from an argv recorded before the declaration looks like: its
// exec_run still runs on the host, and the runner says so at startup.
func TestUndeclaredSandboxWrapperIsWarnedAbout(t *testing.T) {
	warned := func(args ...string) string {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		cfg := newMainConfig()
		cfg.bindFlags(fs)
		if err := fs.Parse(append([]string{"--roots", "/tmp"}, args...)); err != nil {
			t.Fatal(err)
		}
		var warn bytes.Buffer
		if _, err := cfg.buildProfiles(&warn); err != nil {
			t.Fatal(err)
		}
		return warn.String()
	}
	if w := warned("--agent-bin", "/kit/scripts/sandbox/bash-in-podman.sh"); !strings.Contains(w, "do not declare isolation") || !strings.Contains(w, "bash-in-podman.sh") {
		t.Errorf("undeclared wrapper: warning = %q", w)
	}
	if w := warned("--agent-bin", "/kit/scripts/sandbox/bash-in-podman.sh", "--agent-isolated", "true"); strings.Contains(w, "do not declare isolation") {
		t.Errorf("declared wrapper warned: %q", w)
	}
	if w := warned("--agent-bin", "bash"); strings.Contains(w, "do not declare isolation") {
		t.Errorf("plain profile warned: %q", w)
	}
}
