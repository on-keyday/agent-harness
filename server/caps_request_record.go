package server

import (
	"encoding/hex"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// recordDenial notes a permission_denied answer to id as a caps-request
// entry (caps-request spec D2, D12): bit is the one bit that refusal asks
// for (authority.Clause.Least). Both encoders call it -- the gate's clause
// loop through Router.OnDenied, every handler through denyTaskControl -- so a
// refusal site cannot answer without recording.
//
// Only a task identity is recorded: an agent or a credential. A bit the task
// already holds is not: it was refused on scope or reach, and approving the
// bit would change nothing. Nor is one on the WebUI: a page asks for what it
// shows, so opening it as a credential is refused once per screen, and those
// refusals are not requests. What its user wants, they file (caps request).
// The surface is the peer's own word, which is enough here: saying webui only
// keeps the peer's refusals off the operator's list.
//
// The answer is bit when its entry is pending after
// this, 0 otherwise (rejected, a bound reached, nothing recorded): the
// refusal's recorded_cap (D14).
func (h *TaskHandler) recordDenial(cid objproto.ConnectionID, id gate.Identity, kind protocol.TaskControlKind, bit protocol.Capability) protocol.Capability {
	if h.CapsRequests == nil || bit == 0 || id.IsOperator() {
		return 0
	}
	if c := h.lookupCaller(cid); c.Kind == protocol.CallerKind_Credential && c.Surface == protocol.ClientSurface_Webui {
		return 0
	}
	task := id.Task()
	if task.Id == ([16]byte{}) {
		return 0
	}
	if gate.Resolve(gateFacts{h}, id).Held().Caps()&bit != 0 {
		return 0
	}
	if h.CapsRequests.Note(hex.EncodeToString(task.Id[:]), bit, CapsRequestFromDenial, kind, "", false) != CapsNoteRecorded {
		return 0
	}
	return bit
}
