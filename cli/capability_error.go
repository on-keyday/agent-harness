package cli

import (
	"encoding/hex"
	"fmt"
	"math/bits"
	"strings"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// CapabilityDeniedError is returned by RoundTripTaskControl when the server
// responds with TaskControlKind_PermissionDenied. It carries the operation
// kind that was attempted and the capability the server required.
type CapabilityDeniedError struct {
	// RequestedKind is the TaskControlKind the client sent (e.g.
	// OpenInteractive, Cancel) that the server rejected.
	RequestedKind protocol.TaskControlKind
	// RequiredCap is the capability the server required for the operation.
	//
	// It may be a MASK of alternatives rather than one bit: an attach is gated
	// by `authority.AttachModeCap`, whose result the server checks with `hasAnyCap`, so a
	// view attach arrives here as exec_view|exec_cowrite|exec_control — "any of
	// these", not "all of these".
	RequiredCap protocol.Capability
	// RecordedCap is the one bit the server put on this caller's caps-request
	// list as pending because of this refusal; 0 when it put none.
	RecordedCap protocol.Capability
	// Remedy says who can grant RequiredCap and with which command. Empty
	// when there is nothing to say (the operator itself was refused), and
	// when a caller replaces it with a hint specific to its request, as the
	// agent CLI's reachHint does for board_peer.
	Remedy string
}

// newCapabilityDeniedError is the one place a PermissionDenied response
// becomes an error, so both entry points (RoundTripTaskControl and
// BeginTaskControl) attach the same Remedy. caller and self are what this
// connection announced itself as: the kind, and the task an agent or a
// credential acts as.
func newCapabilityDeniedError(pd *protocol.PermissionDeniedResponse, caller protocol.CallerKind, self protocol.TaskID) *CapabilityDeniedError {
	return &CapabilityDeniedError{
		RequestedKind: pd.RequestedKind,
		RequiredCap:   pd.RequiredCap,
		RecordedCap:   pd.RecordedCap,
		Remedy:        capabilityRemedy(pd.RequiredCap, pd.RecordedCap, caller, self),
	}
}

// capabilityRemedy is the way out of a denial, for the one who reads it.
// Neither an agent nor a credential can widen its own caps; the operator can,
// with `caps set`. An agent may be running where nobody watches its terminal,
// so it is told how to reach the operator as well. `caps set --caps` writes
// the whole set, so the command keeps the current caps in front of the new
// bit, and names the ungated `whoami` that prints them.
//
// An operator connection gets nothing: it is not refused for want of a cap it
// could grant itself, and naming `caps set` there would send it the wrong way.
//
// When the server recorded the refusal as a caps request (recorded non-zero,
// caps-request spec D14), the operator already sees it: the remedy says so and
// names `caps request` to add a reason, instead of the chat.operator message.
func capabilityRemedy(required, recorded protocol.Capability, caller protocol.CallerKind, self protocol.TaskID) string {
	id := hex.EncodeToString(self.Id[:])
	hint := resumeFirstHint(required, recorded, caller)
	if recorded != 0 && (caller.ActsAsTask()) {
		bit := CapsLabel(recorded)
		return hint + "Recorded for the operator as a pending caps request for " + bit + " (nothing is granted until it is approved). " +
			`To say why: harness-cli caps request --caps ` + bit + ` --reason "<what you need it for>"; ` +
			"the operator approves with harness-cli caps approve " + id
	}
	grant := fmt.Sprintf("harness-cli caps set %s --caps <current caps>,%s (harness-cli whoami prints the current caps)",
		id, wantedCaps(required))
	switch caller {
	case protocol.CallerKind_Agent:
		return hint + "This task cannot grant itself a capability. Ask the operator: " +
			`harness-cli agent send --topic chat.operator --data "<what you need it for>", ` +
			"so the operator can run " + grant
	case protocol.CallerKind_Credential:
		return "A credential cannot grant itself a capability. To ask for it: harness-cli caps request --caps " +
			wantedCaps(required) + `, or the operator can grant it: ` + grant
	}
	return ""
}

// resumeFirstHint is said before "ask the operator" when the missing bit is
// spawn: a creating verb is refused for want of it, but a task of the caller's
// that has ended can usually be resumed instead, which needs resume and creates
// nothing, so it needs neither spawn nor room under the spawn limits. An agent
// told only to ask the operator does so without looking (2026-12-14).
func resumeFirstHint(required, recorded protocol.Capability, caller protocol.CallerKind) string {
	if caller != protocol.CallerKind_Agent || (required|recorded)&protocol.Capability_Spawn == 0 {
		return ""
	}
	return "Before asking: if an ended task of yours can do this, resume it instead (`session new -d --resume <id>`, " +
		"`issue decide --task <id>`): that needs resume, not spawn, and creates no task. "
}

// wantedCaps is the --caps term for required: the bit itself, or — when the
// server reported a mask of alternatives — a placeholder listing them, since
// granting all of them would hand over more than the request needs.
func wantedCaps(required protocol.Capability) string {
	if bits.OnesCount64(uint64(required)) > 1 {
		return "<one of " + strings.ReplaceAll(CapsLabel(required), ",", "|") + ">"
	}
	return CapsLabel(required)
}

// Denial is the refusal alone, without Remedy: the request kind and the cap.
//
// It names the capability the way every other surface does — through
// CapsLabel, the one renderer for a capability mask.
//
// It used to call the generated enum String(), which only knows SINGLE values
// and falls back to the numeric form for anything else. An attach denial
// therefore read `requires capability Capability(12292)`: unreadable, and
// wrong in the other direction too, since the singular "capability" claimed one
// bit was required when the mask is a set of alternatives.
func (e *CapabilityDeniedError) Denial() string {
	label := CapsLabel(e.RequiredCap)
	if bits.OnesCount64(uint64(e.RequiredCap)) > 1 {
		return fmt.Sprintf("permission denied: %s requires any of %s",
			e.RequestedKind.String(), label)
	}
	return fmt.Sprintf("permission denied: %s requires capability %s",
		e.RequestedKind.String(), label)
}

// Error is the refusal followed by its Remedy. One line: the TUI's command
// result panel and the CLI's stderr both show it as it is.
func (e *CapabilityDeniedError) Error() string {
	if e.Remedy == "" {
		return e.Denial()
	}
	return e.Denial() + ". " + e.Remedy
}
