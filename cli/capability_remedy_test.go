package cli

import (
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func remedyFixtureTask() protocol.TaskID {
	var id protocol.TaskID
	for i := range id.Id {
		id.Id[i] = byte(0xa0 + i)
	}
	return id
}

const remedyFixtureHex = "a0a1a2a3a4a5a6a7a8a9aaabacadaeaf"

// An agent refused for want of a cap used to be told only the bit's name, and
// a background run then gave up with nobody the wiser. The refusal now names
// both halves of the way out: the message it sends the operator, and the
// command the operator runs — with this task's id and the current caps kept,
// because `caps set --caps` writes the whole set.
func TestCapabilityDeniedTellsAnAgentWhomToAskAndWhatTheyRun(t *testing.T) {
	pd := &protocol.PermissionDeniedResponse{RequestedKind: protocol.TaskControlKind_Notify, RequiredCap: protocol.Capability_Notify}
	msg := newCapabilityDeniedError(pd, protocol.ClientKind_Agent, remedyFixtureTask()).Error()
	for _, want := range []string{
		"permission denied: Notify requires capability notify. ",
		"harness-cli agent send --topic chat.operator",
		"harness-cli caps set " + remedyFixtureHex + " --caps <current caps>,notify",
		"harness-cli whoami",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("Error() = %q\nmissing %q", msg, want)
		}
	}
	if strings.Contains(msg, "\n") {
		t.Errorf("Error() = %q: must stay one line", msg)
	}
}

// A credential is driven by a person or a script, not an agent with an inbox:
// it gets the operator's command, not the board message.
func TestCapabilityDeniedTellsACredentialTheOperatorsCommand(t *testing.T) {
	pd := &protocol.PermissionDeniedResponse{RequestedKind: protocol.TaskControlKind_OpenInteractive, RequiredCap: protocol.Capability_Spawn}
	msg := newCapabilityDeniedError(pd, protocol.ClientKind_Credential, remedyFixtureTask()).Error()
	if !strings.Contains(msg, "harness-cli caps set "+remedyFixtureHex+" --caps <current caps>,spawn") {
		t.Errorf("Error() = %q, want the caps set line naming the credential", msg)
	}
	if strings.Contains(msg, "chat.operator") {
		t.Errorf("Error() = %q, want no board message for a credential", msg)
	}
}

// The operator is not refused for want of a cap it could grant itself; a caps
// set line there would point the wrong way. The bare refusal stays as it was.
func TestCapabilityDeniedAddsNothingForTheOperator(t *testing.T) {
	pd := &protocol.PermissionDeniedResponse{RequestedKind: protocol.TaskControlKind_OpenInteractive, RequiredCap: protocol.Capability_Spawn}
	for _, k := range []protocol.ClientKind{protocol.ClientKind_Cli, protocol.ClientKind_Tui, protocol.ClientKind_Webui} {
		e := newCapabilityDeniedError(pd, k, protocol.TaskID{})
		if got, want := e.Error(), "permission denied: OpenInteractive requires capability spawn"; got != want {
			t.Errorf("%v: Error() = %q, want %q", k, got, want)
		}
	}
}

// A mask of alternatives must not become a grant of all of them: the command
// leaves the choice to the operator instead of joining the names with commas,
// which --caps would read as every one.
func TestCapabilityDeniedRemedyForAMaskOffersAChoice(t *testing.T) {
	pd := &protocol.PermissionDeniedResponse{
		RequestedKind: protocol.TaskControlKind_AttachSession,
		RequiredCap:   protocol.Capability_ExecView | protocol.Capability_ExecCowrite | protocol.Capability_ExecControl,
	}
	msg := newCapabilityDeniedError(pd, protocol.ClientKind_Agent, remedyFixtureTask()).Error()
	if !strings.Contains(msg, "--caps <current caps>,<one of exec_view|exec_cowrite|exec_control>") {
		t.Errorf("Error() = %q, want the alternatives offered as one choice", msg)
	}
}

// A refusal the server recorded as a caps request (recorded_cap, caps-request
// spec D14) is already in front of the operator: the remedy says so, names
// the recorded bit -- not the reported mask -- and how to add a reason, in
// place of the chat.operator message.
func TestCapabilityDeniedSaysTheRefusalWasRecorded(t *testing.T) {
	pd := &protocol.PermissionDeniedResponse{RequestedKind: protocol.TaskControlKind_AttachSession,
		RequiredCap: protocol.Capability_ExecView | protocol.Capability_ExecCowrite | protocol.Capability_ExecControl,
		RecordedCap: protocol.Capability_ExecView}
	msg := newCapabilityDeniedError(pd, protocol.ClientKind_Agent, remedyFixtureTask()).Error()
	for _, want := range []string{
		"pending caps request for exec_view",
		"harness-cli caps request --caps exec_view --reason",
		"harness-cli caps approve " + remedyFixtureHex,
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("Error() = %q\nmissing %q", msg, want)
		}
	}
	if strings.Contains(msg, "chat.operator") || strings.Contains(msg, "\n") {
		t.Errorf("Error() = %q: a recorded refusal needs no board message, and stays one line", msg)
	}
}
