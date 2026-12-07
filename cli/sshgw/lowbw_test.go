package sshgw

import (
	"testing"

	"github.com/on-keyday/agent-harness/cli"
)

// Every attach the gateway makes asks for what its low-bandwidth setting says,
// read at attach time so a host that toggles it (the TUI) changes the next
// connection, not the ones already streaming.
func TestGatewayAttachAsksForScreenWhenLowBandwidth(t *testing.T) {
	g := newGateway(nil)
	if got := g.replay(); got != cli.FullReplay {
		t.Fatalf("no setting: replay = %+v, want FullReplay", got)
	}
	on := true
	g.lowBandwidth = func() bool { return on }
	if got := g.replay(); got != cli.ReplayFor(true, 0) {
		t.Fatalf("on: replay = %+v", got)
	}
	on = false
	if got := g.replay(); got != cli.FullReplay {
		t.Fatalf("toggled off: replay = %+v", got)
	}
}
