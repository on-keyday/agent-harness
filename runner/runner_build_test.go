package runner

import (
	"testing"

	"github.com/on-keyday/agent-harness/buildinfo"
)

// The hello is version 4 and carries this binary's build exactly as
// buildinfo.Read() reports it: the same reader whoami's server= uses, so a
// runner's rev= and the server's are comparable.
func TestHelloCarriesThisBinarysBuild(t *testing.T) {
	ps, err := NewProfileSet(AgentProfile{Name: "claude", Bin: "claude"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	hh := buildRunnerHello(Config{MaxTasks: 1, Profiles: ps})
	if hh.Version != 4 {
		t.Fatalf("version = %d, want 4", hh.Version)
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

// The hello ends with this binary's build order as buildinfo.Read() reports
// it: stamped when the stamp has one, sent as not stamped when it has none --
// which the server and every client then read as unknown.
func TestHelloCarriesThisBinarysBuildOrder(t *testing.T) {
	ps, err := NewProfileSet(AgentProfile{Name: "claude", Bin: "claude"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	hh := buildRunnerHello(Config{MaxTasks: 1, Profiles: ps})
	o := hh.BuildOrder()
	if o == nil {
		t.Fatal("no build order in the hello")
	}
	s := buildinfo.Read()
	if o.Stamped() != (s.Order != nil) {
		t.Fatalf("hello order stamped=%t, stamp order %+v", o.Stamped(), s.Order)
	}
	if s.Order != nil && (o.CommitCount != s.Order.CommitCount || o.OnTrunk() != s.Order.OnTrunk) {
		t.Fatalf("hello order %+v, stamp order %+v", o, s.Order)
	}
	if _, err := hh.Append(nil); err != nil {
		t.Fatalf("the hello does not encode: %v", err)
	}
}
