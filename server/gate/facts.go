package gate

import (
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Record is what a task holds and who created it.
type Record struct {
	Grant   authority.Grant
	Creator protocol.TaskID
}

// Facts is the server state the gate reads. The server has exactly one
// implementation; every method is a read.
type Facts interface {
	// LiveRecord is the record of a task a connection acts as, when the task
	// holds anything now: false when the record is gone (pruned while a
	// connection stayed open), or the task is a credential that is not live,
	// or whose stored key is not credKey.
	LiveRecord(task protocol.TaskID, credKey [32]byte) (Record, bool)
	// Children is the creator index: creator hex → its children's hexes.
	Children() map[string][]string
	TaskExists(taskHex string) bool
}
