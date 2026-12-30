package agentboard

import (
	"sort"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// RetainedMessage is one entry in a topic ring buffer.
type RetainedMessage struct {
	Seq uint64
	// InReplyTo is the seq of the message this one answers, 0 when it is not a
	// reply. Validated by the server at publish time, so a non-zero value here
	// referred to a real message when it was accepted — the parent may since
	// have been evicted from its ring.
	InReplyTo    uint64
	Topic        string
	Payload      []byte
	FromRunner   protocol.RunnerID
	FromTask     protocol.TaskID
	FromHostname string
	// FromAgentProfile is the agent profile the sender was running under when
	// this message was published, frozen here because the ring outlives the
	// taskState that produced the entry: a task id resumed under a different
	// runtime must not retroactively re-label its old messages. Empty = the
	// server could not attribute a runtime (see agentboard.bgn
	// DeliveredMessage.from_agent_profile).
	FromAgentProfile string
	// SenderKind is who published it (agent / operator / server / credential). from_task
	// alone cannot say: an operator and a server publish can both carry a zero
	// task id.
	SenderKind protocol.SenderKind
	// FromName is FromTask's display name when the message was published,
	// frozen for FromAgentProfile's reason. Empty = FromTask has none (or is
	// zero), or the board has no name source.
	FromName string
	// ReplyToTopic is where the SENDER asked replies to this message to go.
	// Empty = the sender's own chat.<short-id>, which is what resolveReplyTarget
	// falls back to. Frozen here with the message for the same reason
	// FromAgentProfile is: the ring outlives the connection that produced the
	// entry, and a reply may arrive long after that connection is gone.
	ReplyToTopic string
	ReceivedAt   time.Time
	// RetractedAt is when the message was withdrawn, zero while it is live. Set
	// only on entries in topic.retracted — an entry in the live ring always
	// carries the zero value.
	RetractedAt time.Time
	// RetractedBy names which authority check withdrew it: authorship
	// (RetractSeq) or Capability_BoardPurge (ForceRetractSeq). RetractedByTask is
	// the caller, equal to FromTask on the authorship path and zero when the
	// caller had no principal task at all — an operator client holds its
	// capabilities directly rather than through a task. Both are meaningful
	// only alongside a non-zero RetractedAt; on a live entry they are the zero
	// value because nothing withdrew it, not because an author did.
	RetractedBy     protocol.RetractedBy
	RetractedByTask protocol.TaskID
	// NoRetireOnReply carries SendRequest.no_retire_on_reply: the author asked
	// that answering this message must NOT withdraw it. Negative, so the zero
	// value is the default (a reply does retire it). The rule itself lives in
	// the server, which is where the point-to-point condition can be evaluated;
	// the board only remembers what the author asked for.
	NoRetireOnReply bool
	// NoContact carries SendRequest.no_contact: the author asked that handing
	// this message over make no contact of either route (reach spec D17).
	NoContact bool
	// ExcludeSelf carries SendRequest.exclude_self: the publisher is not handed
	// its own message — no wake, no row on its inbox or hook. Everything that
	// reads by seq or for the operator still shows it.
	ExcludeSelf bool
}

// ownExcluded reports whether reader published m with exclude_self.
func (m RetainedMessage) ownExcluded(reader protocol.TaskID) bool {
	return m.ExcludeSelf && m.FromTask == reader
}

// topic holds a bounded ring of recent messages plus metadata used for TTL eviction.
//
// Withdrawn messages move OUT of ring and into retracted rather than being
// flagged in place. Two reasons, both load-bearing:
//
//   - Every agent-facing read reaches the ring (since / snapshot / summary,
//     hence Board.Inbox / Wait / Retained / ListRetained). Moving the entry
//     makes all of them stop returning it without a filter at any call site,
//     and a filter is what gets forgotten at the sixth site.
//   - The ring is a FIFO that drops its oldest entry on overflow. Leaving
//     withdrawn entries in it would let one task's send/retract loop push
//     OTHER senders' live messages out of the window — the operator's view
//     eroded at agent speed, which is the thing retraction is supposed not to
//     do. retracted therefore has its own capacity.
type topic struct {
	mu              sync.Mutex
	name            string
	cap             int
	ring            []RetainedMessage
	retracted       []RetainedMessage
	lastPublishedAt time.Time
	// shown is the delivery mark: per task, the highest seq of this topic the
	// automatic injection path has handed it. Only Board.InboxAdvance raises
	// it; Inbox never touches it. Per (task, topic) rather than one scalar per
	// task, so a reader covering ONE topic cannot claim progress on others —
	// what the client-side cursor got wrong.
	//
	// Here rather than in taskState so it lives exactly as long as the ring it
	// indexes. Revoke destroys a finished task's taskState but keeps a topic
	// that still holds something, and a mark that went with the taskState left
	// a resumed task's agent handed again what it had already been given.
	// Keyed by task id alone, so a resume on another runner finds it. A
	// finished task's entry costs one map slot until the topic itself goes.
	shown map[protocol.TaskID]uint64
	// retention is set when the topic is retained (Board.Retain): it is kept
	// past the board TTL and mirrored into the board's Store. Guarded by the
	// Board's mu, not t.mu — the board decides eviction and mirroring.
	retention *Retention
	// ringFloor is the seq Board.Flush last emptied the ring through; 0 when
	// it was never flushed or its retention has ended since. Guarded by the
	// Board's mu, like retention.
	ringFloor uint64
}

func newTopic(name string, cap int) *topic {
	return &topic{name: name, cap: cap, ring: make([]RetainedMessage, 0, cap)}
}

func (t *topic) append(seq uint64, payload []byte, fromRid protocol.RunnerID, fromTid protocol.TaskID, fromHost, fromProfile string, inReplyTo uint64, cfg sendConfig) RetainedMessage {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.appendLocked(seq, payload, fromRid, fromTid, fromHost, fromProfile, inReplyTo, cfg)
}

// appendLocked is append for a caller holding t.mu.
func (t *topic) appendLocked(seq uint64, payload []byte, fromRid protocol.RunnerID, fromTid protocol.TaskID, fromHost, fromProfile string, inReplyTo uint64, cfg sendConfig) RetainedMessage {
	now := time.Now()
	t.lastPublishedAt = now
	if len(t.ring) == t.cap {
		copy(t.ring, t.ring[1:])
		t.ring = t.ring[:t.cap-1]
	}
	m := RetainedMessage{
		Seq:              seq,
		InReplyTo:        inReplyTo,
		Topic:            t.name,
		Payload:          append([]byte(nil), payload...),
		FromRunner:       fromRid,
		FromTask:         fromTid,
		FromHostname:     fromHost,
		FromAgentProfile: fromProfile,
		SenderKind:       cfg.senderKind,
		FromName:         cfg.fromName,
		ReplyToTopic:     cfg.replyToTopic,
		ReceivedAt:       now,
		NoRetireOnReply:  cfg.noRetireOnReply,
		NoContact:        cfg.noContact,
		ExcludeSelf:      cfg.excludeSelf,
	}
	t.ring = append(t.ring, m)
	return m
}

// removeSeq drops the single retained message with the given seq, preserving
// the order of the rest. Returns whether an entry was found and removed.
//
// It searches the withdrawn list as well as the live ring. Purge is the only
// way to make a payload's bytes stop existing (the escape hatch for something
// that must not survive at all), so a retract must not put a message beyond
// its reach.
func (t *topic) removeSeq(seq uint64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range t.ring {
		if t.ring[i].Seq == seq {
			t.ring = append(t.ring[:i], t.ring[i+1:]...)
			return true
		}
	}
	for i := range t.retracted {
		if t.retracted[i].Seq == seq {
			t.retracted = append(t.retracted[:i], t.retracted[i+1:]...)
			return true
		}
	}
	return false
}

// retract moves the live message with the given seq into the withdrawn list,
// but only when by published it. Returns whether the move happened; a seq that
// is absent, already withdrawn, or authored by somebody else all answer false,
// and the caller must not tell those cases apart on the wire (see
// RetractStatus.not_found in agentboard.bgn).
//
// now is passed in rather than read here so the server stamps one time for the
// whole operation.
func (t *topic) retract(seq uint64, by protocol.TaskID, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range t.ring {
		if t.ring[i].Seq != seq {
			continue
		}
		if t.ring[i].FromTask.Id != by.Id {
			return false
		}
		t.withdrawLocked(i, now, protocol.RetractedBy_Author, by)
		return true
	}
	return false
}

// forceRetract is retract without the authorship match: the caller proved
// Capability_BoardPurge instead of authorship, so it may withdraw a message it did
// not write. Same move, same effect on every agent-facing read; the difference
// is recorded on the withdrawn entry rather than left to be inferred.
//
// A zero `by` is accepted here and refused by retract, and the asymmetry is the
// point: on the authorship path a zero id would be a match against nobody,
// while here it is the honest identity of an operator client, which holds
// capabilities directly and has no principal task.
func (t *topic) forceRetract(seq uint64, by protocol.TaskID, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range t.ring {
		if t.ring[i].Seq != seq {
			continue
		}
		t.withdrawLocked(i, now, protocol.RetractedBy_PurgeCap, by)
		return true
	}
	return false
}

// withdrawLocked moves ring[i] to the withdrawn list, stamping who withdrew it
// and how. Caller holds t.mu and has already decided that this entry may go.
func (t *topic) withdrawLocked(i int, now time.Time, kind protocol.RetractedBy, by protocol.TaskID) {
	m := t.ring[i]
	m.RetractedAt = now
	m.RetractedBy = kind
	m.RetractedByTask = by
	t.ring = append(t.ring[:i], t.ring[i+1:]...)
	if len(t.retracted) == t.cap {
		copy(t.retracted, t.retracted[1:])
		t.retracted = t.retracted[:t.cap-1]
	}
	t.retracted = append(t.retracted, m)
}

// snapshotRetracted returns a copy of the withdrawn list in ascending seq
// order. Only operator-facing handlers call it; every agent-facing read goes
// through the live ring.
func (t *topic) snapshotRetracted() []RetainedMessage {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]RetainedMessage, len(t.retracted))
	copy(out, t.retracted)
	return out
}

// snapshotAll returns the ring and the withdrawn list together, in ascending
// seq, taken under one hold of t.mu so no message is in both.
func (t *topic) snapshotAll() []RetainedMessage {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.snapshotAllLocked()
}

func (t *topic) snapshotAllLocked() []RetainedMessage {
	out := make([]RetainedMessage, 0, len(t.ring)+len(t.retracted))
	out = append(append(out, t.ring...), t.retracted...)
	sort.Slice(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out
}

// withdrawnEntry returns the withdrawn message with seq, for mirroring a
// retract into the store.
func (t *topic) withdrawnEntry(seq uint64) (RetainedMessage, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, m := range t.retracted {
		if m.Seq == seq {
			return m, true
		}
	}
	return RetainedMessage{}, false
}

// hasRetracted reports whether the topic still holds withdrawn messages.
func (t *topic) hasRetracted() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.retracted) > 0
}

// isEmpty reports whether the topic holds no messages at all — neither live nor
// withdrawn. Revoke uses it to decide whether a topic may follow its last
// subscriber out.
//
// Both lists are consulted because together they are "what an operator can
// still read": `board read` renders the live ring and the withdrawn list side
// by side, the latter stamped RETRACTED. A topic with either is still
// answering a question; only one with neither is pure garbage.
func (t *topic) isEmpty() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.ring) == 0 && len(t.retracted) == 0
}

// retractedCount is the number of withdrawn messages held for operator audit.
// Deliberately separate from summary()'s msgCount, which answers "how much
// would a subscriber receive".
func (t *topic) retractedCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.retracted)
}

// snapshot returns a copy of the ring (metadata + payload) in ascending seq
// order. Callers that only need metadata read Seq/From*/len(Payload)/ReceivedAt
// and never forward Payload onto the wire.
func (t *topic) snapshot() []RetainedMessage {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]RetainedMessage, len(t.ring))
	copy(out, t.ring)
	return out
}

// takeUnshown returns the live messages above task's mark and raises the mark
// past them. Collecting and marking happen under one acquisition of t.mu, so
// two concurrent advances cannot both return the same message.
func (t *topic) takeUnshown(task protocol.TaskID) []RetainedMessage {
	t.mu.Lock()
	defer t.mu.Unlock()
	mark := t.shown[task]
	out := make([]RetainedMessage, 0, len(t.ring))
	for _, m := range t.ring {
		if m.Seq > mark {
			out = append(out, m)
		}
	}
	if len(out) > 0 {
		if t.shown == nil {
			t.shown = make(map[protocol.TaskID]uint64)
		}
		t.shown[task] = out[len(out)-1].Seq
	}
	// Filtered after the mark moved: the task's own excluded messages are
	// passed over, not left to be offered on the next advance.
	kept := out[:0]
	for _, m := range out {
		if !m.ownExcluded(task) {
			kept = append(kept, m)
		}
	}
	return kept
}

// newestSeq is the highest seq in the ring and the withdrawn list, 0 when both
// are empty.
func (t *topic) newestSeq() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	var n uint64
	for _, l := range [][]RetainedMessage{t.ring, t.retracted} {
		for _, m := range l {
			if m.Seq > n {
				n = m.Seq
			}
		}
	}
	return n
}

// dropThrough removes every entry with seq at or below through from the ring
// and the withdrawn list, and reports how many went.
func (t *topic) dropThrough(through uint64) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := 0
	keep := func(l []RetainedMessage) []RetainedMessage {
		out := l[:0]
		for _, m := range l {
			if m.Seq > through {
				out = append(out, m)
			} else {
				n++
			}
		}
		return out
	}
	t.ring = keep(t.ring)
	t.retracted = keep(t.retracted)
	return n
}

// snapshotShown copies every task's delivery mark on this topic.
func (t *topic) snapshotShown() map[protocol.TaskID]uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make(map[protocol.TaskID]uint64, len(t.shown))
	for k, v := range t.shown {
		out[k] = v
	}
	return out
}

// shownMark is task's delivery mark on this topic, 0 when it has none.
func (t *topic) shownMark(task protocol.TaskID) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.shown[task]
}

// forgetShown drops task's delivery mark, so the next advance hands it every
// live message again.
func (t *topic) forgetShown(task protocol.TaskID) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.shown, task)
}

// since returns retained messages with Seq > sinceSeq, in ascending order.
func (t *topic) since(sinceSeq uint64) []RetainedMessage {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]RetainedMessage, 0, len(t.ring))
	for _, m := range t.ring {
		if m.Seq > sinceSeq {
			out = append(out, m)
		}
	}
	return out
}

// lastPublished reads lastPublishedAt under t.mu, where append writes it. The
// eviction sweeps call it while holding the Board's mu: no topic method takes
// the Board's mu, so that order cannot invert.
func (t *topic) lastPublished() time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lastPublishedAt
}

// summary returns a snapshot of the topic's stats for ListTopics.
func (t *topic) summary() (lastSeq uint64, lastPublishedAt time.Time, msgCount int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.ring) > 0 {
		lastSeq = t.ring[len(t.ring)-1].Seq
	}
	return lastSeq, t.lastPublishedAt, len(t.ring)
}
