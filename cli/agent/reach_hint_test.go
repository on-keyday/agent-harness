package agent

import (
	"errors"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

const reachRemedy = "REMEDY: ask the operator"

// board_peer's reach text already gives the caps set line, with the --scope
// the generic remedy lacks; the generic one is dropped so the agent reads one
// way out, not two that disagree. The error is still a CapabilityDeniedError.
func TestReachHintBoardPeerReplacesTheGenericRemedy(t *testing.T) {
	err := reachHint(&cli.CapabilityDeniedError{
		RequestedKind: protocol.TaskControlKind_AgentSend,
		RequiredCap:   protocol.Capability_BoardPeer,
		Remedy:        reachRemedy,
	}, "chat.deadbeef")
	msg := err.Error()
	if strings.Contains(msg, reachRemedy) {
		t.Errorf("msg = %q: generic remedy duplicated", msg)
	}
	if !strings.Contains(msg, "--scope-for board_peer=ids:<target>") {
		t.Errorf("msg = %q: reach text lost", msg)
	}
	var d *cli.CapabilityDeniedError
	if !errors.As(err, &d) || d.RequiredCap != protocol.Capability_BoardPeer {
		t.Errorf("errors.As lost the denial: %v", err)
	}
}

// board_observe's reach text says why, not how; the generic remedy follows it.
func TestReachHintBoardObserveKeepsTheRemedyAfterTheReachText(t *testing.T) {
	msg := reachHint(&cli.CapabilityDeniedError{
		RequestedKind: protocol.TaskControlKind_AgentWait,
		RequiredCap:   protocol.Capability_BoardObserve,
		Remedy:        reachRemedy,
	}, "chat.operator").Error()
	reach := strings.Index(msg, "carries another task's messages")
	remedy := strings.Index(msg, reachRemedy)
	if reach < 0 || remedy < 0 || remedy < reach || strings.Count(msg, reachRemedy) != 1 {
		t.Errorf("msg = %q, want the reach text then the remedy once", msg)
	}
}
