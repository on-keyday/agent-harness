package server

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// sourcedNotify is a notification and the task it is from, "" for none
// (TaskHandler.OnNotify), which decides who may read it.
type sourcedNotify struct {
	source string
	ev     protocol.NotifyEvent
}

// notifyRing is a fixed-capacity in-memory ring of recent NotifyEvents.
// Lost on restart — no disk persistence (spec §8a). Consumed by
// replay-on-subscribe. It is also where an event gets its identity
// (server_epoch, seq), by which a client drops a replayed event it already
// shows (notify long-text spec, L11).
type notifyRing struct {
	// emitMu orders emits; mu guards the ring. A replay (snapshot) takes mu
	// only, so a subscriber joining never waits behind a stalled publish.
	emitMu sync.Mutex
	mu     sync.Mutex
	buf    []sourcedNotify
	cap    int
	epoch  uint64
	seq    uint64
}

// lastNotifyEpoch keeps two rings made in one clock tick apart.
var lastNotifyEpoch atomic.Uint64

func nextNotifyEpoch() uint64 {
	for {
		now, last := uint64(time.Now().UnixNano()), lastNotifyEpoch.Load()
		if now <= last {
			now = last + 1
		}
		if lastNotifyEpoch.CompareAndSwap(last, now) {
			return now
		}
	}
}

func newNotifyRing(capacity int) *notifyRing {
	if capacity < 1 {
		capacity = 1
	}
	return &notifyRing{cap: capacity, epoch: nextNotifyEpoch()}
}

// record stamps ev with the ring's epoch and the next sequence number,
// keeps it with its source, and returns the stamped event: what the topic
// publishes.
func (r *notifyRing) record(source string, ev protocol.NotifyEvent) protocol.NotifyEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	ev.ServerEpoch, ev.Seq = r.epoch, r.seq
	r.buf = append(r.buf, sourcedNotify{source: source, ev: ev})
	if len(r.buf) > r.cap {
		r.buf = r.buf[len(r.buf)-r.cap:]
	}
	return ev
}

// snapshot returns a copy of the current ring contents, oldest first.
func (r *notifyRing) snapshot() []sourcedNotify {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]sourcedNotify, len(r.buf))
	copy(out, r.buf)
	return out
}

// emit records ev and hands the stamped event to publish, one emit at a
// time: a client drops an event at or below the highest seq it has shown, so
// subscribers must receive events in seq order, and pubsub does not order
// concurrent publishes to one topic (PublishFiltered). A subscriber that
// stops reading parks every emit behind it; each publish writes to every
// subscriber, so it parked each of them already.
func (r *notifyRing) emit(source string, ev protocol.NotifyEvent, publish func(protocol.NotifyEvent)) protocol.NotifyEvent {
	r.emitMu.Lock()
	defer r.emitMu.Unlock()
	ev = r.record(source, ev)
	publish(ev)
	return ev
}
