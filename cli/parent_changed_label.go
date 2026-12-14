package cli

import (
	"encoding/hex"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// ParentChangedLabel renders who last moved a task's parent link, and how long
// ago: `<actor> (<age>)`, the actor being the first 8 hex of a task, or
// `operator`, or `hidden` when the server withheld a task the caller cannot
// see. It is "" for a task whose link was never moved: an absent move is not a
// value, so the surfaces print nothing rather than `never`.
//
// Kept apart from AuthorityLabel on purpose: moving a parent link grants
// nothing, so it is not part of the granter record. Every surface prints this
// one string (the ls row, the TUI popup, the WebUI row and sheet).
func ParentChangedLabel(t protocol.TaskInfo) string {
	if t.ParentChangedAt == 0 {
		return ""
	}
	actor := "operator"
	switch {
	case t.ParentChangedByHidden():
		actor = "hidden"
	case t.ParentChangedBy.Id != ([16]byte{}):
		actor = hex.EncodeToString(t.ParentChangedBy.Id[:])[:8]
	}
	return actor + " (" + AgeStr(t.ParentChangedAgeMs) + ")"
}
