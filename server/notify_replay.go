package server

import (
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/agent-harness/topics"
)

// replayNotifications sends the ring backlog (oldest first) to a newly-joined
// subscriber of the notifications topic, so a client that connects later still
// sees recent notifications: the ones the subscriber's view shows, as a live
// publish does. No-op for any other topic, whose join does not resolve view.
// Each event is its own message.
func replayNotifications(ring *notifyRing, topic string, view func() gate.NotifyView, send func(msg []byte) error) {
	if ring == nil || topic != topics.Notifications() {
		return
	}
	v := view()
	for _, n := range ring.snapshot() {
		if !v.Shows(n.source) {
			continue
		}
		// Best-effort: a closed/slow subscriber is not a replay failure, so the
		// error is intentionally ignored (mirrors pubsub.Publish).
		_ = send(n.ev.MustAppend(nil))
	}
}
