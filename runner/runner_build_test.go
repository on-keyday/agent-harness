package runner

import (
	"testing"

	"github.com/on-keyday/agent-harness/buildinfo"
)

// The hello is version 3 and carries this binary's build exactly as
// buildinfo.Read() reports it: the same reader whoami's server= uses, so a
// runner's rev= and the server's are comparable.
func TestHelloCarriesThisBinarysBuild(t *testing.T) {
	ps, err := NewProfileSet(AgentProfile{Name: "claude", Bin: "claude"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	hh := buildRunnerHello(Config{MaxTasks: 1, Profiles: ps})
	if hh.Version != 3 {
		t.Fatalf("version = %d, want 3", hh.Version)
	}
	if f := hh.Features(); f == nil || !f.TranscriptMessages() {
		t.Fatal("the hello does not say this runner answers transcript messages")
	}
	b := hh.Build()
	if b == nil {
		t.Fatal("no build in the hello")
	}
	s := buildinfo.Read()
	if string(b.Revision) != s.Revision || b.Dirty() != s.Modified {
		t.Fatalf("build = %q dirty=%t, want %q dirty=%t", b.Revision, b.Dirty(), s.Revision, s.Modified)
	}
}

func TestRunnerBuildMapsTheStamp(t *testing.T) {
	b := runnerBuild(buildinfo.Stamp{Revision: "0123456789abcdef0123456789abcdef01234567", Modified: true})
	if string(b.Revision) != "0123456789abcdef0123456789abcdef01234567" || !b.Dirty() {
		t.Fatalf("got %q dirty=%t", b.Revision, b.Dirty())
	}
	// Unstamped stays empty: the reader prints "unknown", never a guess.
	if b := runnerBuild(buildinfo.Stamp{}); len(b.Revision) != 0 || b.Dirty() {
		t.Fatalf("unstamped: got %q dirty=%t", b.Revision, b.Dirty())
	}
}
