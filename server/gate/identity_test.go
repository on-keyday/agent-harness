package gate

import (
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A runner identity names the runner a connection registered as. It holds
// no client authority: no bit, no visibility, no pubsub topic (spec §5.2,
// §5.7: a runner is refused by its kind).
func TestRunnerIdentityHoldsNothing(t *testing.T) {
	f, _, c, _, _ := family()
	r := protocol.RunnerID{Id: [16]byte{0x77, 1}}
	id := RunnerIdentity(r)
	if got, ok := id.Runner(); !ok || got != r {
		t.Fatalf("Runner() = %v %v, want %v true", got, ok, r)
	}
	if id.Client() {
		t.Error("a runner identity is a client's")
	}
	p := Resolve(f, id)
	if p.IsOperator() || p.Holds() || p.Held().Caps() != protocol.Capability_None {
		t.Errorf("IsOperator=%v Holds=%v Held=%v", p.IsOperator(), p.Holds(), p.Held().Caps())
	}
	if p.Visible(hexOf(c)) {
		t.Error("a runner sees a task")
	}
	if p.Actor() != (protocol.TaskID{}) {
		t.Errorf("a runner acts as task %v", p.Actor())
	}
}

func TestZeroRunnerIsNoIdentity(t *testing.T) {
	if id := RunnerIdentity(protocol.RunnerID{}); id != (Identity{}) {
		t.Fatalf("RunnerIdentity(zero) = %+v, want no identity", id)
	}
}

// Client is who may speak to the server as a client: the operator and a task.
func TestClientIdentities(t *testing.T) {
	for name, c := range map[string]struct {
		id   Identity
		want bool
	}{
		"none":     {Identity{}, false},
		"operator": {OperatorIdentity(), true},
		"task":     {TaskIdentity(protocol.TaskID{Id: [16]byte{1}}, noKey), true},
		"runner":   {RunnerIdentity(protocol.RunnerID{Id: [16]byte{2}}), false},
	} {
		if got := c.id.Client(); got != c.want {
			t.Errorf("%s: Client() = %v, want %v", name, got, c.want)
		}
		if _, ok := c.id.Runner(); ok != (name == "runner") {
			t.Errorf("%s: Runner() ok = %v", name, ok)
		}
	}
}
