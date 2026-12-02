package gate

import (
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// RequireWatcherFire is a notify or board watcher's check when it fires (spec
// D20): the requester's identity, stored when the watcher was armed, is
// resolved again now, and must still hold anything, still see the target, and
// still meet what its sink needs — the request's own clauses (authority's
// awaitNeed: notify for the notify sink) and, for the board sink, board reach
// on its topic (PublishableBy: the connection that armed it may be gone).
//
// kind is AwaitIdle or AwaitProgress. A target that no longer exists skips
// the visibility half (P-7): a fire for a pruned task carries only the id the
// requester armed with and that it ended, and no visible set contains it.
//
// A connection closing is not a revocation: the identity is resolved against
// the task's record, not the connection. The callers that may mint the
// permit are listed in callers.go (G4).
func RequireWatcherFire(f Facts, id Identity, kind protocol.TaskControlKind, sink protocol.AwaitSink, targetHex, topic string) (Permit[BoardReach], bool) {
	p := Resolve(f, id)
	if !p.Holds() {
		return Permit[BoardReach]{}, false
	}
	if f.TaskExists(targetHex) && !p.Visible(targetHex) {
		return Permit[BoardReach]{}, false
	}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: kind}}
	switch kind {
	case protocol.TaskControlKind_AwaitIdle:
		req.SetAwaitIdle(protocol.AwaitIdleRequest{Sink: sink})
	case protocol.TaskControlKind_AwaitProgress:
		req.SetAwaitProgress(protocol.AwaitProgressRequest{Sink: sink})
	default:
		return Permit[BoardReach]{}, false
	}
	for _, cl := range authority.RequestNeed(req).Clauses {
		if !p.HasAny(cl.AnyOf) {
			return Permit[BoardReach]{}, false
		}
	}
	switch sink {
	case protocol.AwaitSink_Notify:
		return Permit[BoardReach]{}, true
	case protocol.AwaitSink_Board:
		return p.RequireBoardReachBy(topic)
	}
	return Permit[BoardReach]{}, false
}
