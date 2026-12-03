package agentboard

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

type Config struct {
	RingN      int
	TopicTTL   time.Duration
	MaxTopics  int
	MaxPayload int
	// SeqSeed is the starting value for the board-global publish sequence
	// counter (b.seq). The server seeds it with a strictly-increasing boot
	// epoch (wall-clock ms << 20) so seq keeps rising across restarts, and an
	// agent can detect a restart it was not told about: seq >> 20 is the
	// server's boot time in Unix ms, so a fresh seq whose prefix differs from
	// one seen earlier means the board was replaced in between.
	//
	// The delivery position no longer depends on this. It used to: consumer
	// cursors were persisted on disk (~/.cache/harness/agent-cursor-<task>)
	// and outlived the in-memory rings they indexed, so a restart that reset
	// b.seq to 0 left every stale cursor above the new range, filtering out
	// every message and silently wedging the auto-inbox hook. The mark now
	// lives on the topic it indexes and dies with it, and so with the board,
	// which is the lifetime it should always have had.
	//
	// What monotonicity still buys is readability: a seq named in a log line,
	// a `retract <seq>` or an `agent read <seq>` cannot silently mean a
	// different message from an earlier boot. Zero (the default, used by
	// tests) preserves the legacy seq=1,2,3… behavior.
	SeqSeed uint64
}

type Board struct {
	cfg     Config
	mu      sync.Mutex
	topics  map[string]*topic
	tasks   map[ticketKey]*taskState // per-(runner_id, task_id) persistent state
	seq     atomic.Uint64
	reg     *registry
	stopCh  chan struct{}
	stopped bool

	// onDeliver, if non-nil, is invoked once per subscriber that Send delivers
	// to (i.e. once per (rid, tid) whose subscription set matches the
	// published topic), except where a live wait takes the message over
	// (liveWait); such a wait invokes it when it ends without the message.
	// Used by the server to emit task_wake to the runners hosting those
	// tasks. Called with no board lock held.
	onDeliver func(protocol.RunnerID, protocol.TaskID)
	reach     ReachSource // nil = nothing is reachable; see SetReach
	// nameOf resolves a sender task's display name, frozen onto each message
	// it publishes (RetainedMessage.FromName). nil = no names; see
	// SetNameSource.
	nameOf func(protocol.TaskID) string
	// store mirrors retained topics to disk; nil until AttachStore. Topics
	// without a retention never touch it.
	store Store
	// members is topic → the tasks that joined it (membership.go).
	members map[string]map[protocol.TaskID]struct{}
	// retainMu serialises the operations that change a topic's retention or
	// its ring floor — Retain, ClearRetain, Flush, PurgeTopic and the expiry
	// sweep. Each reads that state under mu, does store I/O with mu
	// released, and writes it back; two of them interleaving lost a flushed
	// ring (a flush emptying the ring a --clear had just refilled). Taken
	// before mu, never while holding it.
	retainMu sync.Mutex
}

func New(cfg Config) *Board {
	b := &Board{
		cfg:    cfg,
		topics: make(map[string]*topic),
		tasks:  make(map[ticketKey]*taskState),
		reg:    newRegistry(),
		stopCh: make(chan struct{}),
	}
	// Seed the publish sequence so it stays monotonic across restarts; see
	// Config.SeqSeed. The first published message gets SeqSeed+1 (b.seq.Add(1)).
	b.seq.Store(cfg.SeqSeed)
	go b.evictLoop()
	return b
}

func (b *Board) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopped {
		return
	}
	b.stopped = true
	close(b.stopCh)
}

// Registry returns the ticket registry for server lifecycle code (ticket
// lookups; a ticket is registered through RegisterTask).
func (b *Board) Registry() *registry { return b.reg }

// RegisterTask stores the task's auth ticket and seeds its id-directed inbound
// topic. This is the server-side equivalent of the historical
// `harness-cli agent subscribe --self` SessionStart hook, but it runs when the
// task is assigned to a runner, before any runtime-specific agent hook exists.
func (b *Board) RegisterTask(rid protocol.RunnerID, tid protocol.TaskID, ticket [16]byte, agentProfile string) {
	b.reg.Register(rid, tid, ticket)
	key := ticketKey{runner: runnerIDStringProto(rid), task: hexTaskIDProto(tid)}
	b.mu.Lock()
	ts, ok := b.tasks[key]
	if !ok {
		ts = newTaskState()
		b.tasks[key] = ts
	}
	joined := b.memberTopicsLocked(tid)
	b.mu.Unlock()
	ts.setIdentity(rid, tid, "", agentProfile)
	seedInbound(ts, tid, joined)
}

// seedInbound subscribes a fresh registration to what a task receives on
// without asking: its own chat.<id> and the topics it is a member of.
func seedInbound(ts *taskState, tid protocol.TaskID, joined []string) {
	ts.addPattern(SelfTopic(tid))
	for _, topic := range joined {
		ts.addPattern(topic)
	}
}

// Conversation says whether the agent a task is being registered for carries
// on the previous agent's conversation. It decides whether the delivery mark —
// what the automatic injection path already handed this task id — still
// applies: an agent that has those messages in its context must not be handed
// them again, and one starting empty has never seen them.
type Conversation int

const (
	// NewConversation is a new task, or a resume without the conversation.
	NewConversation Conversation = iota
	// ContinuedConversation is a resume with the conversation, or the very
	// same agent re-adopted after a server restart.
	ContinuedConversation
)

// ForgetShown drops tid's delivery mark on every topic, so its next advance
// hands it everything retained. For an agent starting a NewConversation under a
// task id that already ran.
func (b *Board) ForgetShown(tid protocol.TaskID) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for name, t := range b.topics {
		if t.retention != nil && t.shownMark(tid) != 0 {
			// Zero is "no mark" on load, so the forgetting survives a restart.
			storeLog("shown", name, b.store.SetShown(name, tid, 0))
		}
		t.forgetShown(tid)
	}
}

// SetOnDeliver registers a callback fired once per matched subscriber
// after Send has appended the message to the topic ring. Non-blocking
// expected; runs on the publisher's goroutine. Safe to call once at
// startup before any Send.
func (b *Board) SetOnDeliver(fn func(protocol.RunnerID, protocol.TaskID)) {
	b.mu.Lock()
	b.onDeliver = fn
	b.mu.Unlock()
}

// SetNameSource installs what Send asks for a sender task's display name.
// Called with no board lock held: it may take the task store's.
func (b *Board) SetNameSource(fn func(protocol.TaskID) string) {
	b.mu.Lock()
	b.nameOf = fn
	b.mu.Unlock()
}

// senderName is fromTid's display name, or "" for a zero id or no source.
func (b *Board) senderName(fromTid protocol.TaskID) string {
	b.mu.Lock()
	fn := b.nameOf
	b.mu.Unlock()
	if fn == nil || fromTid == (protocol.TaskID{}) {
		return ""
	}
	return fn(fromTid)
}

// PublishedByTask reports a message a task published on its own behalf on the
// agent face — an agent's or a credential's (credential-tasks D10). Its
// from_task is the publisher, so the publisher's chat.<id> is where an
// answer goes and what the recipient may answer on. An operator-face or
// server publish may carry a task id it does not speak for.
func PublishedByTask(k protocol.SenderKind) bool {
	return k == protocol.SenderKind_Agent || k == protocol.SenderKind_Credential
}

// Attach is called from the agent_message Hello handler after Validate(rid, tid, ticket)
// returns Ok. It returns a ConnState bound to the (rid, tid) taskState, lazy-creating
// the taskState if this is the first agent connecting under that ticket. hostname
// and agentProfile are captured into the taskState so Board.Send can attach sender
// attestation to every message published by this (rid, tid). agentProfile is the
// server-resolved agent profile for the task; empty means "not attributed".
func (b *Board) Attach(rid protocol.RunnerID, tid protocol.TaskID, hostname, agentProfile string) *ConnState {
	key := ticketKey{runner: runnerIDStringProto(rid), task: hexTaskIDProto(tid)}
	b.mu.Lock()
	ts, ok := b.tasks[key]
	if !ok {
		ts = newTaskState()
		b.tasks[key] = ts
	}
	b.mu.Unlock()
	ts.setIdentity(rid, tid, hostname, agentProfile)
	c := newConnState(ts)
	ts.attachConn(c)
	return c
}

// AttachTicketless is Attach for a task that holds no ticket and has no
// process — a credential task (credential-tasks D10), which reaches the board
// straight from its handshake. No RegisterTask runs for it, so the attach that
// creates the (rid, tid) state seeds what RegisterTask would: the task's
// chat.<id> and the topics it is a member of. A later attach finds the state
// and seeds nothing, so an unsubscribe holds until Revoke, as an agent's holds
// until its next registration. Nothing is ever woken for the state (emitWake):
// a message to it stays on the board for a read or a wait.
func (b *Board) AttachTicketless(rid protocol.RunnerID, tid protocol.TaskID) *ConnState {
	key := ticketKey{runner: runnerIDStringProto(rid), task: hexTaskIDProto(tid)}
	b.mu.Lock()
	ts, ok := b.tasks[key]
	var joined []string
	if !ok {
		ts = newTaskState()
		ts.noProcess = true
		b.tasks[key] = ts
		joined = b.memberTopicsLocked(tid)
	}
	b.mu.Unlock()
	ts.setIdentity(rid, tid, "", "")
	if !ok {
		seedInbound(ts, tid, joined)
	}
	c := newConnState(ts)
	ts.attachConn(c)
	return c
}

// Detach removes a ConnState from its taskState's attached set. The taskState
// itself is preserved so subscriptions survive across reconnects; it is only
// destroyed by Revoke (TaskFinished).
func (b *Board) Detach(c *ConnState) {
	if c == nil || c.task == nil {
		return
	}
	c.close()
	c.task.detachConn(c)
}

// Revoke removes the ticket and destroys the (rid, tid) taskState. Called by the
// server runner_handler on TaskFinished and by dispatch on send-failure rollback.
// Topics that were exclusively subscribed by this task are deleted immediately
// rather than waiting for TTL eviction.
func (b *Board) Revoke(rid protocol.RunnerID, tid protocol.TaskID) {
	b.reg.Revoke(rid, tid)
	key := ticketKey{runner: runnerIDStringProto(rid), task: hexTaskIDProto(tid)}
	b.mu.Lock()
	ts := b.tasks[key]
	delete(b.tasks, key)
	if ts != nil {
		for _, p := range ts.snapshotPatterns() {
			t, ok := b.topics[p]
			if !ok || b.anyTaskMatchesLocked(p) {
				continue
			}
			// A topic that still holds ANYTHING readable outlives its last
			// subscriber; only one holding nothing follows the task out. A
			// worker's chat.<short-id> is subscribed by that one task, so
			// finishing the task used to destroy everything said to it —
			// including messages an operator had not read yet.
			//
			// This condition was `hasRetracted()` until 2026-09-18, which
			// rescued a withdrawn message and dropped a live one. The rescuing
			// argument — the operator had not read it yet — never distinguished
			// the two, and the line it actually drew was "was this answered",
			// since a reply auto-retires the message it answers. See Amendment
			// 2026-09-18d.
			//
			// Keeping them is bounded by the machinery that already bounds the
			// board: the TTL sweep keys on last publish and has no subscriber
			// condition (TestRetract_KeptTopicStillTTLEvicts), and MaxTopics
			// eviction still applies. Immediate deletion was buying at most one
			// TTL period of memory at the price of operator-visible data.
			//
			// Still deliberately NOT applied to evictOldestTopicLocked: that
			// runs under MaxTopics pressure where something has to go, and a
			// rule able to refuse every candidate would turn a full board into
			// a permanent publish failure.
			//
			// Lock order is b.mu -> t.mu; no topic method reaches back into the
			// board, so the nesting cannot invert.
			if !t.isEmpty() || t.retention != nil {
				continue
			}
			delete(b.topics, p)
		}
	}
	b.mu.Unlock()
}

// anyTaskMatchesLocked returns true if at least one taskState in b.tasks subscribes
// to topic. Must be called with b.mu held.
func (b *Board) anyTaskMatchesLocked(topic string) bool {
	for _, ts := range b.tasks {
		if ts.matches(topic) {
			return true
		}
	}
	return false
}

// Subscribe records a topic pattern in the taskState shared by all ConnStates
// of the same (rid, tid). Persists across reconnects until Revoke.
func (b *Board) Subscribe(c *ConnState, pattern string) error {
	if pattern == "" {
		return errors.New("empty pattern")
	}
	if c == nil || c.task == nil {
		return errors.New("not attached")
	}
	// Subscribing to chat.operator is refused for everyone, board_observe
	// included: it would put the operator's replies into an inbox and wake a
	// task on every one. Waiting on it is refused only by the reach check
	// below and in Wait, since a waiter is skipped by the wake loop.
	if pattern == OperatorTopic {
		return ErrReservedTopic
	}
	if !b.readableTopic(c.task, pattern) {
		return ErrNotPermitted
	}
	c.task.addPattern(pattern)
	return nil
}

// Unsubscribe drops pattern from c's task. On a topic the task is a member of
// it leaves the topic: otherwise its next registration would subscribe it
// again against its will.
func (b *Board) Unsubscribe(c *ConnState, pattern string) {
	if c == nil || c.task == nil {
		return
	}
	if _, tid, _, _ := c.task.identity(); b.IsMember(tid, pattern) {
		b.Leave(tid, pattern)
	}
	c.task.removePattern(pattern)
}

var (
	ErrPayloadTooLarge = errors.New("agentboard: payload too large")
	ErrTooManyTopics   = errors.New("agentboard: too many topics")
	ErrReservedTopic   = errors.New("agentboard: topic is reserved and cannot be subscribed")
)

// Send appends a message to topicName attributed to the given
// (rid, tid, hostname, agentProfile). The caller (server agent_handler) is
// responsible for passing the *authenticated* sender — taken from the calling
// ConnState's taskState — so agents cannot spoof the from_* fields. fromProfile is
// frozen into the ring entry rather than resolved on read, because a task id can be
// resumed under a different agent profile while its topic keeps the older messages.
//
// inReplyTo is the parent message's seq, or 0. Send does NOT validate it —
// resolution is the caller's job (server/agent_handler.go, via LookupSeq),
// because rejecting a send is a protocol-level decision and the board is the
// storage layer.
// MaxPayload is the per-message byte limit Send enforces. Exposed so the
// transport layer can stop reading an over-long body instead of buffering it
// whole and having Send reject it afterwards.
func (b *Board) MaxPayload() int { return b.cfg.MaxPayload }

// Send publishes to topicName and returns the assigned seq plus deliveredTo —
// how many subscribers matched. The count is built here anyway (targets below)
// and used to be discarded, which left every caller unable to distinguish a
// delivered publish from one into a topic nobody holds.
func (b *Board) Send(topicName string, payload []byte, fromRid protocol.RunnerID, fromTid protocol.TaskID, fromHost, fromProfile string, inReplyTo uint64, opts ...SendOption) (uint64, int, error) {
	if len(payload) > b.cfg.MaxPayload {
		return 0, 0, ErrPayloadTooLarge
	}
	var cfg sendConfig
	for _, o := range opts {
		o(&cfg)
	}
	cfg.fromName = b.senderName(fromTid)
	b.mu.Lock()
	// A member's own publish is answered on the topic unless it names a route.
	// Not a server notification or an operator-face send made in its name.
	if cfg.replyToTopic == "" && PublishedByTask(cfg.senderKind) &&
		fromTid != (protocol.TaskID{}) && b.isMemberLocked(fromTid, topicName) {
		cfg.replyToTopic = topicName
	}
	t, ok := b.topics[topicName]
	if !ok {
		if len(b.topics) >= b.cfg.MaxTopics {
			b.evictOldestTopicLocked()
			if len(b.topics) >= b.cfg.MaxTopics {
				b.mu.Unlock()
				return 0, 0, ErrTooManyTopics
			}
		}
		t = newTopic(topicName, b.cfg.RingN)
		b.topics[topicName] = t
	}
	targets := make([]*taskState, 0)
	for _, ts := range b.tasks {
		if !ts.matches(topicName) {
			continue
		}
		if cfg.excludeSelf && fromTid != (protocol.TaskID{}) {
			if _, tid, _, _ := ts.identity(); tid == fromTid {
				continue
			}
		}
		targets = append(targets, ts)
	}
	retained := t.retention != nil
	store := b.store
	b.mu.Unlock()
	targets = b.readableTargets(targets, topicName)

	// The seq, the ring and the log entry under one hold of t.mu, so a
	// topic's ring and log hold its messages in seq order. Taking the seq
	// outside let a later seq reach the log first, and an archive cut
	// between the two missed the earlier one for good.
	//
	// Who is woken is decided under the same hold, before any wait can scan
	// the message (handOff, under liveWait).
	t.mu.Lock()
	seq := b.seq.Add(1)
	m := t.appendLocked(seq, payload, fromRid, fromTid, fromHost, fromProfile, inReplyTo, cfg)
	if retained {
		storeLog("append", topicName, store.Append(topicName, m))
	}
	var wake []*taskState
	if !cfg.noWake {
		for _, ts := range targets {
			if !ts.handOff(topicName, m) {
				wake = append(wake, ts)
			}
		}
	}
	t.mu.Unlock()

	b.deliver(targets, wake)
	return seq, len(targets), nil
}

// deliver pings every target's connections and emits onDeliver for each task
// in wake. It returns how many onDeliver calls it made. Shared by Send and
// Wake so the two cannot disagree about who a publish reaches.
//
// Subscription is the opt-in: every matching subscriber is pinged AND
// gets onDeliver (hence a task_wake) — the publisher's own taskState
// included, so a send to one's own chat.<short-id> is a working
// self-ping. This also makes the (rid, tid)-keyed publisher case
// consistent with publishes that self-wake by construction anyway:
// server-originated ones (await-idle) carry a placeholder RunnerID and
// never matched a publisher skip. Loop pressure is bounded elsewhere —
// the runner debounces wake injections per task (wakeDebounceWindow),
// and agents are told to subscribe only to topics they receive on.
func (b *Board) deliver(targets, wake []*taskState) int {
	for _, ts := range targets {
		for _, c := range ts.snapshotConns() {
			c.ping()
		}
	}
	woken := 0
	for _, ts := range wake {
		if b.emitWake(ts) {
			woken++
		}
	}
	return woken
}

// emitWake calls onDeliver for ts, and reports whether there was one to call.
// A state with no process (AttachTicketless) has nothing to wake: it is not
// called for, and Wake does not count it.
func (b *Board) emitWake(ts *taskState) bool {
	b.mu.Lock()
	fn := b.onDeliver
	b.mu.Unlock()
	if fn == nil || ts.noProcess {
		return false
	}
	rid, tid, _, _ := ts.identity()
	fn(rid, tid)
	return true
}

// Wake emits a wake to every task subscribed to topicName, exactly as a
// publish there would, and publishes nothing: no topic is created and no seq
// is consumed. It returns how many tasks a wake was emitted for. The caller is
// the operator's board_wake, run after one or more no-wake sends.
func (b *Board) Wake(topicName string) int {
	b.mu.Lock()
	targets := make([]*taskState, 0)
	for _, ts := range b.tasks {
		if ts.matches(topicName) {
			targets = append(targets, ts)
		}
	}
	b.mu.Unlock()
	targets = b.readableTargets(targets, topicName)
	// No message, so nothing for a wait to take over: a task waiting on the
	// topic is skipped as a whole, as it was before liveWait.
	wake := make([]*taskState, 0, len(targets))
	for _, ts := range targets {
		if !ts.isWaiting(topicName) {
			wake = append(wake, ts)
		}
	}
	return b.deliver(targets, wake)
}

// Inbox returns retained messages for all topics the (rid, tid) taskState is
// subscribed to, with Seq > since, plus the new cursor (max seq seen, or
// since if none).
func (b *Board) Inbox(c *ConnState, since uint64) ([]RetainedMessage, uint64) {
	if c == nil || c.task == nil {
		return nil, since
	}
	patterns := b.readablePatterns(c.task, c.task.snapshotPatterns())

	b.mu.Lock()
	all := make([]RetainedMessage, 0)
	for _, p := range patterns {
		if t, ok := b.topics[p]; ok {
			all = append(all, t.since(since)...)
		}
	}
	b.mu.Unlock()

	_, self, _, _ := c.task.identity()
	max := since
	kept := all[:0]
	for _, m := range all {
		if m.Seq > max {
			max = m.Seq
		}
		if !m.ownExcluded(self) {
			kept = append(kept, m)
		}
	}
	return kept, max
}

// InboxAdvance returns the retained messages on this task's subscribed topics
// that the automatic injection path has not been given yet, and records them as
// given. It is the only reader that moves topic.shown; Inbox never touches it,
// so an agent can re-read by hand as often as it likes.
//
// Lock discipline: b.mu is taken and RELEASED to snapshot the topic pointers,
// and each topic's t.mu is taken afterwards, by takeUnshown. It never holds
// t.mu while acquiring b.mu, so the b.mu -> t.mu order documented on Revoke
// holds. A topic evicted between the snapshot and the scan is read through the
// pointer we already hold — the same approximate-read tradeoff
// evictExpiredTopics already accepts.
func (b *Board) InboxAdvance(c *ConnState) []RetainedMessage {
	if c == nil || c.task == nil {
		return nil
	}
	_, tid, _, _ := c.task.identity()
	patterns := b.readablePatterns(c.task, c.task.snapshotPatterns())

	b.mu.Lock()
	found := make([]*topic, 0, len(patterns))
	retained := make([]bool, 0, len(patterns))
	for _, p := range patterns {
		if t, ok := b.topics[p]; ok {
			found = append(found, t)
			retained = append(retained, t.retention != nil)
		}
	}
	store := b.store
	b.mu.Unlock()

	out := make([]RetainedMessage, 0)
	for i, t := range found {
		before := t.shownMark(tid)
		out = append(out, t.takeUnshown(tid)...)
		// A retained topic keeps its marks across a restart, or the first
		// hook after one hands every subscriber the ring again.
		if after := t.shownMark(tid); retained[i] && after != before {
			storeLog("shown", t.name, store.SetShown(t.name, tid, after))
		}
	}
	return out
}

// Wait blocks until at least one message arrives on topicName with seq > since,
// or until ctx is done. Returns (messages, timedOut, error).
//
// For the duration of the call the topic is subscribed: beginWait/endWait
// register it and taskState.matches is the union of the persistent pattern set
// and the topics under a live wait. A wait therefore leaves no subscription
// behind, and does not remove one the task already held. It used to call
// addPattern and never undo it, so one wait on a peer's chat.<short-id>
// subscribed the task to it for the rest of that task's life.
//
// inReplyTo, when non-zero, narrows the wait to messages answering that seq: a
// non-matching publish pings the connection, the loop re-scans, finds nothing
// it wants, and blocks again. Zero means no filter, so a plain wait still
// accepts a reply like any other message.
func (b *Board) Wait(ctx context.Context, c *ConnState, topicName string, since, inReplyTo uint64) ([]RetainedMessage, bool, error) {
	if c == nil || c.task == nil {
		return nil, false, errors.New("not attached")
	}
	if !b.readableTopic(c.task, topicName) {
		return nil, false, ErrNotPermitted
	}
	w := c.task.beginWait(topicName, since, inReplyTo)
	var took []RetainedMessage
	defer func() {
		if c.task.endWait(topicName, w, took) {
			b.emitWake(c.task)
		}
	}()
	for {
		b.mu.Lock()
		var msgs []RetainedMessage
		if t, ok := b.topics[topicName]; ok {
			msgs = t.since(since)
		}
		b.mu.Unlock()
		_, self, _, _ := c.task.identity()
		kept := msgs[:0]
		for _, m := range msgs {
			// The caller's own --exclude-self messages are passed over, as
			// inbox and the hook pass them over.
			if w.wants(m, self) {
				kept = append(kept, m)
			}
		}
		if len(kept) > 0 {
			took = kept
			return kept, false, nil
		}
		select {
		case <-c.notify:
			// Checked again before the re-scan: the reader may have lost
			// the topic since the wait began (reach spec D11), and a ping
			// for another topic would otherwise hand this one over.
			if !b.readableTopic(c.task, topicName) {
				return nil, false, ErrNotPermitted
			}
			continue
		case <-c.done:
			// The agent's connection is gone; nobody is left to receive
			// these messages. Reported as neither a hit nor a timeout: the
			// caller is not there to tell the two apart.
			return nil, false, nil
		case <-ctx.Done():
			return nil, true, nil
		case <-b.stopCh:
			return nil, false, errors.New("board closed")
		}
	}
}

func (b *Board) evictLoop() {
	interval := b.cfg.TopicTTL / 6
	if interval <= 0 {
		interval = time.Minute
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-b.stopCh:
			return
		case <-tick.C:
			b.evictExpiredTopics()
		}
	}
}

func (b *Board) evictExpiredTopics() {
	b.retainMu.Lock()
	defer b.retainMu.Unlock()
	now := time.Now()
	cutoff := now.Add(-b.cfg.TopicTTL)
	type ended struct {
		name  string
		t     *topic
		floor uint64
		r     *Retention
	}
	var dropped []ended
	b.mu.Lock()
	for name, t := range b.topics {
		last := t.lastPublished()
		if t.retention != nil {
			// A retained topic runs on its own period. When it runs out the
			// topic stops being retained — its disk copy goes — and its
			// messages fall back to the board TTL below. Expiry never deletes
			// them itself: a retention may only add to a topic's life, or a
			// board_persist holder could destroy any topic it may publish to
			// by setting a 1ms period.
			if at := t.retention.ExpiresAt(last); !at.IsZero() && at.Before(now) {
				dropped = append(dropped, ended{name, t, t.ringFloor, t.retention})
				t.retention, t.ringFloor = nil, 0
			}
			continue
		}
		if last.Before(cutoff) {
			delete(b.topics, name)
		}
	}
	store := b.store
	b.mu.Unlock()
	for _, e := range dropped {
		// A flushed ring is refilled from the log before the log goes, for
		// the rule above. A log that cannot be read keeps its retention, so
		// the next sweep tries again rather than deleting the only copy.
		if e.floor != 0 {
			if err := b.refillFromLog(e.name, e.t, store); err != nil {
				storeLog("refill", e.name, err)
				b.mu.Lock()
				e.t.retention, e.t.ringFloor = e.r, e.floor
				b.mu.Unlock()
				continue
			}
		}
		storeLog("drop", e.name, store.Drop(e.name))
	}
}

// evictOldestTopicLocked frees a slot when MaxTopics is reached. Unlike Revoke
// it does NOT spare topics holding withdrawn messages: this runs under capacity
// pressure, where something has to go, and a rule that can refuse every
// candidate would turn a full board into a permanent publish failure.
func (b *Board) evictOldestTopicLocked() {
	var oldestName string
	var oldestT time.Time
	for n, t := range b.topics {
		// A retained topic is never the one that makes room: the operator
		// (or a board_persist holder) asked for it to stay. A board full of
		// retained topics refuses the new one with ErrTooManyTopics.
		if t.retention != nil {
			continue
		}
		if last := t.lastPublished(); oldestName == "" || last.Before(oldestT) {
			oldestName, oldestT = n, last
		}
	}
	if oldestName != "" {
		delete(b.topics, oldestName)
	}
}

// PurgeTopic destroys a single topic's retained-message ring, removing the
// topic from the board entirely (the same operation as TTL / Revoke eviction).
// Returns the number of retained messages dropped and whether the topic
// existed. Subscriptions live on each taskState's pattern set, not on the
// topic, so a later publish recreates the topic fresh; the seq counter is
// board-global (b.seq), so it is unaffected by deletion and consumer cursors
// stay valid across a purge (a post-purge message gets a strictly higher seq).
func (b *Board) PurgeTopic(name string) (purged int, found bool) {
	b.retainMu.Lock()
	defer b.retainMu.Unlock()
	b.mu.Lock()
	defer b.mu.Unlock()
	t, ok := b.topics[name]
	if !ok {
		return 0, false
	}
	_, _, n := t.summary()
	if t.retention != nil {
		// The content goes, the retention stays: a later publish lands in a
		// retained topic again. The log is emptied, so the bytes are gone.
		fresh := newTopic(name, b.cfg.RingN)
		fresh.retention = t.retention
		fresh.lastPublishedAt = time.Now()
		b.topics[name] = fresh
		storeLog("truncate", name, b.store.Truncate(name))
		return n, true
	}
	delete(b.topics, name)
	return n, true
}

// PurgeSeq drops a single retained message (by seq) from a topic's ring,
// leaving every other message and the topic itself intact. found reports
// whether the topic existed; removed reports whether a message with that seq
// was present and dropped. A topic left empty is harmless — it TTL-evicts like
// any quiet topic.
func (b *Board) PurgeSeq(name string, seq uint64) (removed, found bool) {
	b.mu.Lock()
	t, ok := b.topics[name]
	retained := ok && t.retention != nil
	store := b.store
	b.mu.Unlock()
	if !ok {
		return false, false
	}
	removed = t.removeSeq(seq)
	if retained {
		// The message may be in the log only, past the ring; either way its
		// bytes must leave the disk.
		onDisk, err := store.Remove(name, seq)
		storeLog("remove", name, err)
		removed = removed || onDisk
	}
	return removed, true
}

// ListRetained returns metadata for every message in a topic's ring (no
// payload bytes are surfaced by callers). found reports whether the topic
// exists. This is the content-blind targeting step for PurgeSeq.
func (b *Board) ListRetained(name string) (msgs []RetainedMessage, found bool) {
	b.mu.Lock()
	t, ok := b.topics[name]
	b.mu.Unlock()
	if !ok {
		return nil, false
	}
	return t.snapshot(), true
}

// SendOption records a per-publish choice that is not part of the message
// body. They are options rather than more positional parameters because Send
// already takes seven and is called from ~50 places, nearly all of them tests
// that have no opinion about any of this.
type SendOption func(*sendConfig)

type sendConfig struct {
	noRetireOnReply bool
	replyToTopic    string
	senderKind      protocol.SenderKind
	fromName        string // set by Send, never by an option
	noWake          bool
	noContact       bool
	excludeSelf     bool
}

// WithExcludeSelf keeps the message from its own publisher: the publisher's
// task is not woken, not counted in deliveredTo, and gets no inbox or hook row
// for it. The default (without it) delivers to the publisher like any
// subscriber, which is what makes a send to one's own chat.<id> a self-ping.
func WithExcludeSelf() SendOption {
	return func(c *sendConfig) { c.excludeSelf = true }
}

// NoRetireOnReply marks the message as one that must survive being answered:
// the reply-retire rule (see Server.retireRepliedParent) will skip it. The
// option is the negative because the DEFAULT is to retire — a caller that
// passes no options gets the behaviour that makes a spent instruction go away
// on its own.
func NoRetireOnReply() SendOption {
	return func(c *sendConfig) { c.noRetireOnReply = true }
}

// NoContact marks the message as one that opens no reply route: NoteDelivered
// adds neither its ReplyToTopic nor its sender's chat.<id> to the recipient's
// contacts (reach spec D17). Negative for the reason NoRetireOnReply is.
func NoContact() SendOption {
	return func(c *sendConfig) { c.noContact = true }
}

// WithReplyTo records where replies to this message should be routed, for
// resolveReplyTarget to read off the retained entry. Empty (the zero value, and
// what a caller passing no options gets) means the sender's own
// chat.<short-id> — the behaviour every message had before this existed.
//
// An option rather than an eighth positional parameter, for the reason stated
// on SendOption: Send already takes seven and is called from ~50 places that
// have no opinion about this.
func WithReplyTo(topic string) SendOption {
	return func(c *sendConfig) { c.replyToTopic = topic }
}

// WithSenderKind records who published the message. The zero value is agent,
// which is what every caller passing no options means.
func WithSenderKind(k protocol.SenderKind) SendOption {
	return func(c *sendConfig) { c.senderKind = k }
}

// WithNoWake publishes and retains the message without emitting a wake for
// any subscriber. Subscribers still get their conn ping (a live wait or inbox
// read sees it at once) and still count in deliveredTo; only the task_wake,
// which types a prompt into the agent's PTY, is suppressed.
func WithNoWake() SendOption {
	return func(c *sendConfig) { c.noWake = true }
}

// ListRetracted returns the topic's withdrawn messages — whether their author
// retracted them or a purge-capable caller did. found reports whether the topic
// exists.
//
// It is a separate call from ListRetained rather than a flag on it because the
// board is the storage layer and deciding who may see a message is a
// protocol-level call, the same split Retained and Send already use. The
// operator handlers ask for both and merge; every agent-facing handler asks
// for neither, and gets the live ring through ListRetained.
func (b *Board) ListRetracted(name string) (msgs []RetainedMessage, found bool) {
	b.mu.Lock()
	t, ok := b.topics[name]
	b.mu.Unlock()
	if !ok {
		return nil, false
	}
	return t.snapshotRetracted(), true
}

// RetractedCount reports how many withdrawn messages a topic holds. found
// reports whether the topic exists.
func (b *Board) RetractedCount(name string) (n int, found bool) {
	b.mu.Lock()
	t, ok := b.topics[name]
	b.mu.Unlock()
	if !ok {
		return 0, false
	}
	return t.retractedCount(), true
}

// RetractSeq withdraws the message with this seq when by published it: the
// entry leaves the live ring — and so every agent-facing read — and moves to
// the topic's withdrawn list, where only the operator surfaces look.
//
// It returns the topic the message was on, for logging. ok is false when no
// live ring holds that seq (never published, rotated out, already withdrawn,
// purged) AND when the seq belongs to somebody else; callers must answer both
// with the same status, or the reply confirms the existence of any seq on any
// ring the caller cannot name.
//
// Like LookupSeq this is a full scan of every ring, and for the same reason: a
// seq -> topic index would have to be invalidated in seven places now, and a
// missed one desynchronizes it intermittently. See LookupSeq for the cost
// bound.
func (b *Board) RetractSeq(seq uint64, by protocol.TaskID) (topicName string, ok bool) {
	if seq == 0 || by.Id == ([16]byte{}) {
		return "", false
	}
	return b.retractAsAuthor(seq, by)
}

// RetireSeq is reply-retire's withdrawal: RetractSeq with author taken from the
// message's OWN record rather than from a caller. The zero-id refusal above
// exists because a caller claiming the zero id would be claiming to be nobody;
// here author is what the board stored for the message, and an operator's
// message genuinely carries the zero id. Refusing it made every operator
// instruction survive being answered, whatever --no-retire-on-reply said.
func (b *Board) RetireSeq(seq uint64, author protocol.TaskID) (topicName string, ok bool) {
	if seq == 0 {
		return "", false
	}
	return b.retractAsAuthor(seq, author)
}

func (b *Board) retractAsAuthor(seq uint64, by protocol.TaskID) (topicName string, ok bool) {
	now := time.Now()
	b.mu.Lock()
	names := make([]string, 0, len(b.topics))
	tps := make([]*topic, 0, len(b.topics))
	for n, t := range b.topics {
		names = append(names, n)
		tps = append(tps, t)
	}
	b.mu.Unlock()

	for i, t := range tps {
		if t.retract(seq, by, now) {
			b.mirrorRetract(names[i], t, seq)
			return names[i], true
		}
	}
	return "", false
}

// mirrorRetract records a withdrawal in the store when t is retained.
func (b *Board) mirrorRetract(name string, t *topic, seq uint64) {
	b.mu.Lock()
	retained := t.retention != nil
	store := b.store
	b.mu.Unlock()
	if !retained {
		return
	}
	if m, ok := t.withdrawnEntry(seq); ok {
		storeLog("retract", name, store.Retract(name, m))
	}
}

// ForceRetractSeq withdraws a message from a NAMED topic without the authorship
// match: the caller proved Capability_BoardPurge instead. `by` is that caller,
// recorded on the withdrawn entry; the zero value is legitimate here and means
// an operator client, which holds its capabilities directly and has no
// principal task.
//
// The capability is checked by the server, not here — the board is the storage
// layer. That bit already authorizes PurgeSeq on the same message, which
// destroys it outright, so this reaches nothing purge cannot and leaves more
// behind: the payload stays readable on the operator surfaces for the topic's
// normal retention window.
//
// found reports whether the topic existed, retracted whether a live message
// with that seq was there to move; seq 0 is never a real message and answers
// (false, found). The handler collapses all of it into not_found, for the
// reason spelled out on RetractSeq.
//
// It takes a topic name instead of scanning every ring like RetractSeq: the
// caller reached this seq through board_read, which is per-topic, so a scan
// would be work spent rediscovering something the caller already knows.
func (b *Board) ForceRetractSeq(name string, seq uint64, by protocol.TaskID) (retracted, found bool) {
	b.mu.Lock()
	t, ok := b.topics[name]
	b.mu.Unlock()
	if !ok {
		return false, false
	}
	if seq == 0 {
		return false, true
	}
	if !t.forceRetract(seq, by, time.Now()) {
		return false, true
	}
	b.mirrorRetract(name, t, seq)
	return true, true
}

// LookupSeq resolves a published seq to the topic whose ring still retains it
// and the task that published it. ok is false for seq 0, for a seq that was
// never published, and for one whose entry has since left its ring (count
// overflow, TTL eviction, purge, or Revoke) — the three are indistinguishable
// and are treated alike: the message is not on the board.
//
// This is a full scan of every ring, deliberately: the alternative is a
// seq -> topic index that must be invalidated in six places (ring overflow in
// topic.append, removeSeq, PurgeTopic, PurgeSeq, both evict paths, and the
// topic deletion in Revoke), and a missed one desynchronizes it from the rings
// intermittently. The scan holds no derived state so it cannot desynchronize.
// Cost is bounded by MaxTopics * RingN — 1024 * 64 with the shipped defaults —
// against a publish rate driven by agent turns. Raising either bound by an
// order of magnitude is the trigger to reconsider the index.
//
// A message evicted between the snapshot and its ring's scan is missed,
// yielding a spurious "not found". That is the same approximate-read tradeoff
// already accepted in evictExpiredTopics.
// Subscribes reports whether the (rid, tid) behind c has topicName in its
// subscription set. It is the scope check Retained's callers owe: subscribing
// requires knowing a topic NAME, and that requirement — not a capability — is
// what keeps the rings from being browsable, so a lookup keyed on a global
// consecutive seq has to be re-narrowed to the same set.
func (b *Board) Subscribes(c *ConnState, topicName string) bool {
	if c == nil || c.task == nil {
		return false
	}
	return c.task.matches(topicName) && b.readableTopic(c.task, topicName)
}

// Retained returns the retained message with this seq, from whichever topic
// holds it. It is deliberately unscoped — the board is the storage layer, and
// deciding who may see a message is a protocol-level call, the same split
// Send uses for in_reply_to. Callers exposing this to an agent MUST check the
// returned Topic against that agent's subscriptions: an unscoped read by seq
// would let anyone enumerate every ring without ever learning a topic name,
// and knowing the name is the whole price of entry today.
func (b *Board) Retained(seq uint64) (RetainedMessage, bool) {
	if seq == 0 {
		return RetainedMessage{}, false
	}
	b.mu.Lock()
	tps := make([]*topic, 0, len(b.topics))
	for _, t := range b.topics {
		tps = append(tps, t)
	}
	b.mu.Unlock()

	for _, t := range tps {
		for _, m := range t.snapshot() {
			if m.Seq == seq {
				return m, true
			}
		}
	}
	return RetainedMessage{}, false
}

// ReplyParent is Retained widened to withdrawn messages, for reply routing
// only. A withdrawn message is out of every agent READ path, but it was said and
// can still be answered: reply-retire withdraws a message on the first answer,
// so a follow-up to the same parent ("done" after "on it") would otherwise be
// refused, and so would an operator's reply to something it retracted. Purged
// and evicted messages are gone from both lists and stay unanswerable.
func (b *Board) ReplyParent(seq uint64) (RetainedMessage, bool) {
	if m, ok := b.Retained(seq); ok {
		return m, true
	}
	if seq == 0 {
		return RetainedMessage{}, false
	}
	b.mu.Lock()
	tps := make([]*topic, 0, len(b.topics))
	for _, t := range b.topics {
		tps = append(tps, t)
	}
	b.mu.Unlock()
	for _, t := range tps {
		for _, m := range t.snapshotRetracted() {
			if m.Seq == seq {
				return m, true
			}
		}
	}
	return RetainedMessage{}, false
}

func (b *Board) LookupSeq(seq uint64) (string, protocol.TaskID, bool) {
	if seq == 0 {
		return "", protocol.TaskID{}, false
	}
	b.mu.Lock()
	names := make([]string, 0, len(b.topics))
	tps := make([]*topic, 0, len(b.topics))
	for n, t := range b.topics {
		names = append(names, n)
		tps = append(tps, t)
	}
	b.mu.Unlock()

	for i, t := range tps {
		for _, m := range t.snapshot() {
			if m.Seq == seq {
				return names[i], m.FromTask, true
			}
		}
	}
	return "", protocol.TaskID{}, false
}

// BoardTopicSummary is one row of ListTopics output. It uses Go-native types
// (string, time.Time, int) and is distinct from the generated wire type TopicSummary.
type BoardTopicSummary struct {
	Name            string
	LastSeq         uint64
	LastPublishedAt time.Time
	MsgCount        int
}

// ListSubscriptions returns the registered patterns for the (rid, tid) bound
// to c. Order is unspecified. Returns nil for a nil/unattached ConnState.
func (b *Board) ListSubscriptions(c *ConnState) []string {
	if c == nil || c.task == nil {
		return nil
	}
	return c.task.snapshotPatterns()
}

// SubscriberRow is one task's subscription set together with the identity
// captured on its taskState. Hostname is empty for a task that has been
// registered (and so has its chat.<short-id> seeded) but has not yet run a
// harness-cli command — Attach is what fills it in. That is a real state, not
// missing data.
// SubscriberPattern is one subscribed topic together with this task's delivery
// position on it. Shown is the highest seq the automatic injection path has
// given the task; Pending is how many retained messages sit above it. Both are
// zero for a topic nothing has been published to — "subscribed, nothing yet",
// which the view exists to tell apart from "subscribed, all read".
//
// A topic under a live synchronous wait appears here like any other
// subscription, because for the duration of that wait the task really is a
// subscriber.
type SubscriberPattern struct {
	Name    string
	Shown   uint64
	Pending uint32
	Joined  bool // the task is a member of the topic, not only subscribed
}

type SubscriberRow struct {
	Task         protocol.TaskID
	Hostname     string
	AgentProfile string
	Patterns     []SubscriberPattern
	// Contacts are the task's reply routes, newest first (reach spec §3):
	// what it may publish to without board_peer beyond its lineage.
	Contacts []string
}

// ListSubscribers returns one row per task known to the board. A non-empty
// topic narrows the result to the tasks a publish to that topic would reach;
// Patterns still holds each returned row's full set. Order is unspecified.
//
// The filter calls taskState.matches — the same predicate Board.Send uses to
// pick delivery targets — rather than reimplementing the comparison, so this
// view cannot claim a different set of recipients than delivery actually uses
// if matching ever gains wildcards.
//
// Deliberately absent: the attached-connection count. harness-cli is a
// short-lived process per subcommand, so a healthy agent has zero attached
// connections almost all of the time; reporting that number would read as
// "nobody is connected" and mislead exactly the diagnosis this exists for.
func (b *Board) ListSubscribers(topic string) []SubscriberRow {
	b.mu.Lock()
	states := make([]*taskState, 0, len(b.tasks))
	for _, ts := range b.tasks {
		states = append(states, ts)
	}
	b.mu.Unlock()

	out := make([]SubscriberRow, 0, len(states))
	for _, ts := range states {
		if topic != "" && (!ts.matches(topic) || !b.readableTopic(ts, topic)) {
			continue
		}
		_, tid, host, profile := ts.identity()
		names := ts.snapshotPatterns()
		pats := make([]SubscriberPattern, 0, len(names))
		for _, n := range names {
			var shown uint64
			var pendingN uint32
			b.mu.Lock()
			tp, ok := b.topics[n]
			joined := b.isMemberLocked(tid, n)
			b.mu.Unlock()
			if ok {
				shown = tp.shownMark(tid)
				for _, m := range tp.snapshot() {
					if m.Seq > shown {
						pendingN++
					}
				}
			}
			pats = append(pats, SubscriberPattern{Name: n, Shown: shown, Pending: pendingN, Joined: joined})
		}
		out = append(out, SubscriberRow{
			Task:         tid,
			Hostname:     host,
			AgentProfile: profile,
			Patterns:     pats,
			Contacts:     ts.snapshotContacts(),
		})
	}
	return out
}

// ListTopics returns a snapshot of every topic currently retained on the board.
// Order is unspecified.
func (b *Board) ListTopics() []BoardTopicSummary {
	b.mu.Lock()
	names := make([]string, 0, len(b.topics))
	tps := make([]*topic, 0, len(b.topics))
	floors := make([]uint64, 0, len(b.topics))
	for n, t := range b.topics {
		names = append(names, n)
		tps = append(tps, t)
		floors = append(floors, t.ringFloor)
	}
	b.mu.Unlock()

	out := make([]BoardTopicSummary, 0, len(names))
	for i, n := range names {
		ls, lp, c := tps[i].summary()
		// A flushed ring is empty, not unpublished: the newest message the
		// topic has had is the floor, on disk.
		if floors[i] > ls {
			ls = floors[i]
		}
		out = append(out, BoardTopicSummary{
			Name:            n,
			LastSeq:         ls,
			LastPublishedAt: lp,
			MsgCount:        c,
		})
	}
	return out
}
