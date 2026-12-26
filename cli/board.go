package cli

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/vtgrid"
	"github.com/on-keyday/objtrsf/objproto"
)

// BoardTopicRow holds metadata for one topic returned by BoardTopics.
type BoardTopicRow struct {
	Name              string
	LastSeq           uint64
	LastPublishedAtMs uint64
	MsgCount          int
	// RetractedCount is how many withdrawn messages the topic still holds for
	// operator audit. Kept out of MsgCount, which answers "how much would a
	// subscriber receive".
	RetractedCount int
	// Retention is set only on a retained topic (board retain).
	Retention *TopicRetention
}

// TopicRetention is a retained topic's setting as board topics reports it.
type TopicRetention struct {
	TTL     time.Duration // zero when Forever
	Forever bool
	// SetByHex is the task that set it; empty means the operator.
	SetByHex  string
	DiskBytes uint64
	// ExpiresAt is when it runs out (zero when Forever): the period counts
	// from the later of the last publish and the retain call, so TTL alone
	// does not say when.
	ExpiresAt time.Time
	// RingFloor is the seq board flush last emptied the ring through; 0 when
	// the topic was never flushed.
	RingFloor uint64
}

// Label renders the period the way `board retain --ttl` takes it.
func (r TopicRetention) Label() string {
	if r.Forever {
		return "forever"
	}
	return r.TTL.String()
}

// ParseRetainTTL reads a `board retain --ttl` value: "forever", or a positive
// Go duration. One parser for every surface that takes it.
func ParseRetainTTL(s string) (ttl time.Duration, forever bool, err error) {
	if s == "forever" {
		return 0, true, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, false, fmt.Errorf("--ttl %q: want a positive duration such as 72h, or forever", s)
	}
	return d, false, nil
}

// UntilLabel is " until=<RFC3339>" when the retention has an end, "" for
// forever: the one spelling of the expiry for the CLI line and the TUI cell.
func (r TopicRetention) UntilLabel() string {
	if r.ExpiresAt.IsZero() {
		return ""
	}
	return " until=" + r.ExpiresAt.UTC().Format(time.RFC3339)
}

// Summary is the retention in board topics' words —
// "retain=<period>[ until=<time>] by=<setter> disk=<bytes>[ flushed≤<seq>]" —
// the one spelling the CLI line, the TUI and the WebUI print.
func (r TopicRetention) Summary() string {
	return fmt.Sprintf("retain=%s%s by=%s disk=%d%s", r.Label(), r.UntilLabel(), r.SetByLabel(), r.DiskBytes, r.FlushedLabel())
}

// FlushedLabel is " flushed≤<seq>" on a flushed topic, "" otherwise: older
// messages are on disk only, and the seq says where the ring starts.
func (r TopicRetention) FlushedLabel() string {
	if r.RingFloor == 0 {
		return ""
	}
	return fmt.Sprintf(" flushed≤%d", r.RingFloor)
}

// SetByLabel is the setter's short id, or "operator".
func (r TopicRetention) SetByLabel() string {
	if r.SetByHex == "" {
		return "operator"
	}
	return r.SetByHex[:8]
}

// BoardMessage holds one retained message returned by BoardRead.
// Payload is the raw bytes of the message as stored in the board ring.
type BoardMessage struct {
	Seq uint64
	// InReplyTo is the seq of the message this one answers, 0 when it is not a
	// reply. See agentboard/agentboard.bgn SendRequest.in_reply_to.
	InReplyTo    uint64
	FromTaskHex  string
	FromHostname string
	// FromAgentProfile is the agent profile the sender was running under when
	// the message was published. Empty = the server could not attribute a
	// runtime (an operator or server publish; SenderKind says which).
	FromAgentProfile string
	// SenderKind is who published it: "agent", "operator", "server" or
	// "credential" (see SenderKindName). Empty only from a server that
	// predates the field.
	SenderKind string
	// FromName is the sender task's display name at publish time; empty when
	// it had none. Shown through SenderLabel / SenderDisplay.
	FromName string
	// ReplyToTopic is where a reply to THIS message is routed -- the
	// destination its SENDER declared with `agent send --reply-to`. Empty =
	// none declared, so a reply comes back to the sender's own
	// chat.<short-id>. It is the only place an operator can see that routing:
	// the server resolves it off the parent, and neither message's text
	// mentions it.
	ReplyToTopic string
	ReceivedAtMs uint64
	Payload      []byte
	// Retracted is true when the message was withdrawn — by its author
	// (`agent retract`) or by a holder of the board_purge capability
	// (`board retract`). A withdrawn message is invisible to every agent-facing
	// path and reaches only this operator view, so a retract at agent speed
	// cannot shrink the window a human has to audit what was said.
	// RetractedAtMs is 0 unless Retracted is true.
	Retracted     bool
	RetractedAtMs uint64
	// RetractedBy names which authority check the withdrawal passed:
	// RetractedBy_Author (authorship) or RetractedBy_PurgeCap
	// (Capability_BoardPurge). RetractedByTaskHex is the caller, equal to
	// FromTaskHex on the author path. It is EMPTY when the caller had no
	// principal task — an operator client (cli/tui/webui) holds its
	// capabilities directly rather than through a task, so there is no id to
	// report, and that is a real state rather than missing data. Both fields
	// are meaningful only when Retracted is true.
	RetractedBy        protocol.RetractedBy
	RetractedByTaskHex string
}

// BoardSubscriberRow is one task's agentboard subscription set as returned by
// BoardSubscribers. Hostname is empty for a task that has been registered (so
// its chat.<short-id> is seeded) but has not yet run a harness-cli command —
// a real state, not missing data.
type BoardSubscriberRow struct {
	TaskHex      string
	Hostname     string
	AgentProfile string
	Patterns     []BoardSubscriberPattern
	// Contacts are the task's reply routes, newest first as the board keeps
	// them: what it may publish to without board_peer beyond its lineage.
	Contacts []string
}

// ContactsLabel is a row's contacts as the text surfaces print them: "-" for
// none, which is a measurement rather than missing data.
func ContactsLabel(contacts []string) string {
	if len(contacts) == 0 {
		return "-"
	}
	return strings.Join(contacts, ",")
}

// BoardSubscriberPattern is one subscribed topic plus this task's delivery
// position on it. Shown is the highest seq the automatic injection path has
// given the task; Pending is how many retained messages sit above it. Both are
// zero for a topic nothing has been published to. See
// agentboard.SubscriberPattern.
type BoardSubscriberPattern struct {
	Name    string
	Shown   uint64
	Pending uint32
	Joined  bool // a member of the topic (board join), not only subscribed
}

// BoardSubscribers lists each task's agentboard subscription set. A non-empty
// topic narrows the result to the tasks a publish to that topic would reach;
// each returned row still carries its full pattern set. Requires
// Capability_BoardObserve, like BoardTopics / BoardRead.
//
// Rows are sorted by task id here rather than on the board: Board.ListSubscribers
// iterates a map and declares its order unspecified, and stable output is a
// property the CLI and its tests want, not one the board should have to promise.
func (c *Client) BoardSubscribers(ctx context.Context, topic string) ([]BoardSubscriberRow, error) {
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_BoardSubscribers}}
	sr := protocol.BoardSubscribersRequest{}
	sr.SetTopic([]byte(topic))
	req.SetBoardSubscribers(sr)

	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return nil, err
	}
	bs := resp.BoardSubscribers()
	if bs == nil || resp.Kind != protocol.TaskControlKind_BoardSubscribers {
		return nil, fmt.Errorf("BoardSubscribers: unexpected response kind=%v", resp.Kind)
	}
	var body protocol.BoardSubscribersBody
	if err := ReadResponseBody(ctx, c.Transport(), bs.StreamId, &body); err != nil {
		return nil, fmt.Errorf("BoardSubscribers: %w", err)
	}
	out := make([]BoardSubscriberRow, 0, len(body.Rows))
	for _, r := range body.Rows {
		patterns := make([]BoardSubscriberPattern, 0, len(r.Patterns))
		for _, p := range r.Patterns {
			patterns = append(patterns, BoardSubscriberPattern{
				Name:    string(p.Name),
				Shown:   p.Shown,
				Pending: p.Pending,
				Joined:  p.Joined(),
			})
		}
		sort.Slice(patterns, func(i, j int) bool { return patterns[i].Name < patterns[j].Name })
		contacts := make([]string, 0, len(r.Contacts))
		for _, ct := range r.Contacts {
			contacts = append(contacts, string(ct.Topic))
		}
		out = append(out, BoardSubscriberRow{
			TaskHex:      hex.EncodeToString(r.Task.Id[:]),
			Hostname:     string(r.Hostname),
			AgentProfile: string(r.AgentProfile),
			Patterns:     patterns,
			Contacts:     contacts,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TaskHex < out[j].TaskHex })
	return out, nil
}

// ShownTo reports how many of a topic's subscribers have already been handed
// the message with this seq by the automatic injection path, out of how many
// subscribe to the topic at all.
//
// It is derived rather than stored: the server keeps ONE watermark per
// (task, topic), so "has this particular message been shown" is
// `subscriber.Shown >= seq`. Deriving it here, once, is deliberate — the
// alternative is each surface comparing 19-digit board seqs itself, and the
// browser would have to do it in BigInt because those exceed
// Number.MAX_SAFE_INTEGER. The wasm bridge therefore ships the RESULT of this
// function rather than the inputs.
//
// total counts the topic's subscribers, so `0/0` (nobody subscribes) is
// distinguishable from `0/1` (someone does and has not been handed it). Both
// are printed by callers: zero is a measurement.
func ShownTo(subs []BoardSubscriberRow, topic string, seq uint64) (n, total int) {
	for _, r := range subs {
		for _, p := range r.Patterns {
			if p.Name != topic {
				continue
			}
			total++
			if p.Shown >= seq {
				n++
			}
		}
	}
	return n, total
}

// ShownToLabel renders ShownTo for a text row. One spelling, so the CLI and the
// TUI cannot drift apart on it.
func ShownToLabel(subs []BoardSubscriberRow, topic string, seq uint64) string {
	n, total := ShownTo(subs, topic, seq)
	return fmt.Sprintf("shown_to=%d/%d", n, total)
}

// RetractedByLabel renders WHO withdrew a message, for a text row. One
// spelling, so the CLI, the TUI and the WebUI cannot drift apart on it.
//
// The author path prints just "author": the sender is already on the row as
// from=, so repeating the id would be noise. The purge_cap path names the
// caller, because nothing else on the row identifies it — and "operator" when
// there is no task id, which is the honest rendering of a caller that holds its
// capabilities directly rather than through a task.
func RetractedByLabel(m BoardMessage) string {
	if m.RetractedBy == protocol.RetractedBy_PurgeCap {
		if m.RetractedByTaskHex == "" {
			return "purge_cap:operator"
		}
		return "purge_cap:" + m.RetractedByTaskHex
	}
	// String() answers "author" for the authorship path and RetractedBy(N) for
	// a value this build does not know, which is what a newer server would
	// send. Neither is silently rendered as the other.
	return m.RetractedBy.String()
}

// BoardTopics lists every topic currently held in the board with aggregate
// metadata (last seq, last publish time, message count). Requires the caller
// to hold Capability_BoardObserve; operator connections (role=operator, no
// principal task) hold Capability_All and pass this gate unconditionally.
func (c *Client) BoardTopics(ctx context.Context) ([]BoardTopicRow, error) {
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_BoardTopics}}
	req.SetBoardTopics(protocol.BoardTopicsRequest{})
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return nil, err
	}
	bt := resp.BoardTopics()
	if bt == nil || resp.Kind != protocol.TaskControlKind_BoardTopics {
		return nil, fmt.Errorf("BoardTopics: unexpected response kind=%v", resp.Kind)
	}
	var body protocol.BoardTopicsBody
	if err := ReadResponseBody(ctx, c.Transport(), bt.StreamId, &body); err != nil {
		return nil, fmt.Errorf("BoardTopics: %w", err)
	}
	retained := map[string]*TopicRetention{}
	for _, r := range body.Retention {
		tr := &TopicRetention{Forever: r.Forever(), DiskBytes: r.DiskBytes, RingFloor: r.RingFloor}
		if !tr.Forever {
			tr.TTL = time.Duration(r.TtlMs) * time.Millisecond
		}
		if r.ExpiresAtUnixMs != 0 && r.ExpiresAtUnixMs <= math.MaxInt64 {
			tr.ExpiresAt = time.UnixMilli(int64(r.ExpiresAtUnixMs)).UTC()
		}
		if r.SetBy.Id != ([16]byte{}) {
			tr.SetByHex = hex.EncodeToString(r.SetBy.Id[:])
		}
		retained[string(r.Name)] = tr
	}
	out := make([]BoardTopicRow, 0, len(body.Topics))
	for _, r := range body.Topics {
		out = append(out, BoardTopicRow{
			Name:              string(r.Name),
			LastSeq:           r.LastSeq,
			LastPublishedAtMs: r.LastPublishedAtUnixMs,
			MsgCount:          int(r.MsgCount),
			RetractedCount:    int(r.RetractedCount),
			Retention:         retained[string(r.Name)],
		})
	}
	return out, nil
}

// BoardRetain sets topic's retention (forever, or ttl after its last
// publish), or clears it. Requires Capability_BoardPersist; a task caller may
// retain only a topic it may publish to. A non-ok status is returned as an
// error naming it.
func (c *Client) BoardRetain(ctx context.Context, topic string, ttl time.Duration, forever, clear bool) error {
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_BoardRetain}}
	rr := protocol.BoardRetainRequest{TtlMs: uint64(ttl.Milliseconds())}
	if !rr.SetTopic([]byte(topic)) {
		return errors.New("board retain: topic too long")
	}
	rr.SetForever(forever)
	rr.SetClear(clear)
	req.SetBoardRetain(rr)
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return err
	}
	br := resp.BoardRetain()
	if br == nil || resp.Kind != protocol.TaskControlKind_BoardRetain {
		return fmt.Errorf("BoardRetain: unexpected response kind=%v", resp.Kind)
	}
	if br.Status != protocol.BoardRetainStatus_Ok {
		return fmt.Errorf("board retain %s: %s", topic, br.Status)
	}
	return nil
}

// BoardMembership subscribes task to topic, unsubscribes it, makes it a
// member, or ends the membership. Requires Capability_BoardMember; a task
// caller is bounded by that bit's scope and, for join, by its own publish
// reach. A non-ok status is returned as an error naming it.
func (c *Client) BoardMembership(ctx context.Context, taskHex, topic string, op protocol.BoardMembershipOp) error {
	task, err := membershipTask(taskHex, op)
	if err != nil {
		return err
	}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_BoardMembership}}
	mr := protocol.BoardMembershipRequest{Task: task, Op: op}
	if !mr.SetTopic([]byte(topic)) {
		return fmt.Errorf("board %s: topic too long", op)
	}
	req.SetBoardMembership(mr)
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return err
	}
	br := resp.BoardMembership()
	if br == nil || resp.Kind != protocol.TaskControlKind_BoardMembership {
		return fmt.Errorf("BoardMembership: unexpected response kind=%v", resp.Kind)
	}
	if br.Status != protocol.BoardMembershipStatus_Ok {
		return fmt.Errorf("board %s %s %s: %s", op, shortID(taskHex), topic, br.Status)
	}
	return nil
}

// BoardRead returns all retained messages for the named topic, bodies
// included. bool=false (not found) when the topic does not exist.
func (c *Client) BoardRead(ctx context.Context, topic string) ([]BoardMessage, bool, error) {
	return c.BoardReadPage(ctx, topic, 0, 0)
}

// BoardReadPage is BoardRead for one page: up to limit messages with seq
// below beforeSeq (0 = from the newest), newest first. On a retained topic it
// reaches past the ring into the disk log. limit 0 is BoardRead.
func (c *Client) BoardReadPage(ctx context.Context, topic string, beforeSeq uint64, limit uint16) ([]BoardMessage, bool, error) {
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_BoardRead}}
	rr := protocol.BoardReadRequest{BeforeSeq: beforeSeq, Limit: limit}
	rr.SetTopic([]byte(topic))
	req.SetBoardRead(rr)

	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return nil, false, err
	}
	br := resp.BoardRead()
	if br == nil || resp.Kind != protocol.TaskControlKind_BoardRead {
		return nil, false, fmt.Errorf("BoardRead: unexpected response kind=%v", resp.Kind)
	}
	if br.Status == protocol.BoardStatus_NotFound {
		return nil, false, nil
	}
	if br.Status != protocol.BoardStatus_Ok {
		return nil, true, fmt.Errorf("board read %s: %s (see the server log)", topic, br.Status)
	}
	var body protocol.BoardReadBody
	if err := ReadResponseBody(ctx, c.Transport(), br.StreamId, &body); err != nil {
		return nil, true, fmt.Errorf("BoardRead: %w", err)
	}
	return boardMessages(body.Msgs), true, nil
}

// boardMessages converts operator-face rows, withdrawn ones included.
func boardMessages(msgs []protocol.BoardMessageRow) []BoardMessage {
	rows := make([]BoardMessage, len(msgs))
	for i, m := range msgs {
		rows[i] = BoardMessage{
			Seq:              m.Seq,
			InReplyTo:        m.InReplyTo,
			FromTaskHex:      hex.EncodeToString(m.FromTask.Id[:]),
			FromHostname:     string(m.FromHostname),
			FromAgentProfile: string(m.FromAgentProfile),
			SenderKind:       SenderKindName(m.SenderKind),
			FromName:         string(m.FromName),
			ReplyToTopic:     string(m.ReplyToTopic),
			ReceivedAtMs:     m.ReceivedAtUnixMs,
			Payload:          m.Body,
			Retracted:        m.Retracted(),
			RetractedAtMs:    m.RetractedAtUnixMs,
			RetractedBy:      m.RetractedBy,
		}
		// An operator client has no principal task, and the server sends the
		// zero id for it. Hex-encoding that would print 32 zeros as if it were
		// a task; the empty string is what every caller renders as "operator".
		if m.RetractedByTask.Id != ([16]byte{}) {
			rows[i].RetractedByTaskHex = hex.EncodeToString(m.RetractedByTask.Id[:])
		}
	}
	return rows
}

// BoardPurge drops one retained message (seq != 0) or the entire topic ring
// (seq == 0). Returns (purged count, found, error).
// found=false when the topic (or the specific seq) does not exist.
func (c *Client) BoardPurge(ctx context.Context, topic string, seq uint64) (int, bool, error) {
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_BoardPurge}}
	pr := protocol.BoardPurgeRequest{Seq: seq}
	pr.SetTopic([]byte(topic))
	req.SetBoardPurge(pr)

	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return 0, false, err
	}
	bp := resp.BoardPurge()
	if bp == nil || resp.Kind != protocol.TaskControlKind_BoardPurge {
		return 0, false, fmt.Errorf("BoardPurge: unexpected response kind=%v", resp.Kind)
	}
	if bp.Status == protocol.BoardStatus_NotFound {
		return 0, false, nil
	}
	return int(bp.Purged), true, nil
}

// BoardRetract withdraws ONE retained message (seq must be non-zero) from a
// topic: it leaves every agent-facing path and stays readable here, on the
// operator surfaces, until the topic ages out. found=false when the topic, the
// seq, or a live message with that seq does not exist — the server does not
// distinguish those, so neither can this.
//
// It is a separate verb from BoardPurge rather than a flag on it because the
// two differ in what SURVIVES, not in what they target, and because purge's
// "seq 0 means the whole topic" shorthand must not be inherited by a call that
// a mistyped seq would otherwise widen. Both need Capability_BoardPurge.
func (c *Client) BoardRetract(ctx context.Context, topic string, seq uint64) (bool, error) {
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_BoardRetract}}
	rr := protocol.BoardRetractRequest{Seq: seq}
	rr.SetTopic([]byte(topic))
	req.SetBoardRetract(rr)

	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return false, err
	}
	br := resp.BoardRetract()
	if br == nil || resp.Kind != protocol.TaskControlKind_BoardRetract {
		return false, fmt.Errorf("BoardRetract: unexpected response kind=%v", resp.Kind)
	}
	return br.Status != protocol.BoardStatus_NotFound, nil
}

// BoardContactsClear forgets one contact of the task (topic non-empty) or all
// of them (topic empty). found is false when the task is outside the caller's
// purge scope or the board holds no state for it -- the server does not tell
// those apart. Requires Capability_BoardPurge.
func (c *Client) BoardContactsClear(ctx context.Context, taskIDHex, topic string) (removed int, found bool, err error) {
	raw, err := hex.DecodeString(taskIDHex)
	if err != nil || len(raw) != 16 {
		return 0, false, fmt.Errorf("invalid task id %q: want 32 hex chars", taskIDHex)
	}
	r := protocol.BoardContactsClearRequest{}
	copy(r.Task.Id[:], raw)
	r.SetTopic([]byte(topic))
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_BoardContactsClear}}
	req.SetBoardContactsClear(r)
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return 0, false, err
	}
	cr := resp.BoardContactsClear()
	if cr == nil || resp.Kind != protocol.TaskControlKind_BoardContactsClear {
		return 0, false, fmt.Errorf("BoardContactsClear: unexpected response kind=%v", resp.Kind)
	}
	return int(cr.Removed), cr.Status == protocol.BoardStatus_Ok, nil
}

// ClearContactsLabel is the one spelling of a clear-contacts result, shared by
// the CLI, the TUI status line and the WebUI: the task, then what changed.
func ClearContactsLabel(taskIDHex, topic string, removed int, found bool) string {
	short := taskIDHex
	if len(short) > 8 {
		short = short[:8]
	}
	switch {
	case !found:
		return fmt.Sprintf("clear-contacts %s: no such task on the board", short)
	case topic == "":
		return fmt.Sprintf("clear-contacts %s: removed all %d contact(s)", short, removed)
	case removed == 0:
		return fmt.Sprintf("clear-contacts %s: %s is not a contact (removed 0)", short, topic)
	}
	return fmt.Sprintf("clear-contacts %s: removed %s", short, topic)
}

// BoardContactsClear is a package-level fresh-dial wrapper for
// (*Client).BoardContactsClear.
func BoardContactsClear(ctx context.Context, peerCID objproto.ConnectionID, taskIDHex, topic string) (int, bool, error) {
	c, err := Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		return 0, false, err
	}
	defer c.Close()
	return c.BoardContactsClear(ctx, taskIDHex, topic)
}

// BoardTopics is a package-level fresh-dial wrapper: it opens a new Client,
// calls (*Client).BoardTopics, and closes the connection. Suitable for
// short-lived CLI processes; long-lived consumers should hold a *Client.
func BoardTopics(ctx context.Context, peerCID objproto.ConnectionID) ([]BoardTopicRow, error) {
	c, err := Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return c.BoardTopics(ctx)
}

// BoardRead is a package-level fresh-dial wrapper for (*Client).BoardRead.
func BoardRead(ctx context.Context, peerCID objproto.ConnectionID, topic string) ([]BoardMessage, bool, error) {
	c, err := Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		return nil, false, err
	}
	defer c.Close()
	return c.BoardRead(ctx, topic)
}

// BoardReadPage is a package-level fresh-dial wrapper for (*Client).BoardReadPage.
func BoardReadPage(ctx context.Context, peerCID objproto.ConnectionID, topic string, beforeSeq uint64, limit uint16) ([]BoardMessage, bool, error) {
	c, err := Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		return nil, false, err
	}
	defer c.Close()
	return c.BoardReadPage(ctx, topic, beforeSeq, limit)
}

// BoardRetain is a package-level fresh-dial wrapper for (*Client).BoardRetain.
func BoardRetain(ctx context.Context, peerCID objproto.ConnectionID, topic string, ttl time.Duration, forever, clear bool) error {
	c, err := Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.BoardRetain(ctx, topic, ttl, forever, clear)
}

func membershipTask(taskHex string, op protocol.BoardMembershipOp) (protocol.TaskID, error) {
	var task protocol.TaskID
	raw, err := hex.DecodeString(taskHex)
	if err != nil || len(raw) != len(task.Id) {
		return task, fmt.Errorf("board %s: task id must be 32 hex: %q", op, taskHex)
	}
	copy(task.Id[:], raw)
	return task, nil
}

// BoardMembership is a package-level fresh-dial wrapper for
// (*Client).BoardMembership. A malformed task id is refused before dialing.
func BoardMembership(ctx context.Context, peerCID objproto.ConnectionID, taskHex, topic string, op protocol.BoardMembershipOp) error {
	if _, err := membershipTask(taskHex, op); err != nil {
		return err
	}
	c, err := Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.BoardMembership(ctx, taskHex, topic, op)
}

// BoardSubscribers is a package-level fresh-dial wrapper for
// (*Client).BoardSubscribers.
func BoardSubscribers(ctx context.Context, peerCID objproto.ConnectionID, topic string) ([]BoardSubscriberRow, error) {
	c, err := Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return c.BoardSubscribers(ctx, topic)
}

// BoardPurge is a package-level fresh-dial wrapper for (*Client).BoardPurge.
func BoardPurge(ctx context.Context, peerCID objproto.ConnectionID, topic string, seq uint64) (int, bool, error) {
	c, err := Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		return 0, false, err
	}
	defer c.Close()
	return c.BoardPurge(ctx, topic, seq)
}

// BoardRetract is a package-level fresh-dial wrapper for (*Client).BoardRetract.
func BoardRetract(ctx context.Context, peerCID objproto.ConnectionID, topic string, seq uint64) (bool, error) {
	c, err := Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		return false, err
	}
	defer c.Close()
	return c.BoardRetract(ctx, topic, seq)
}

// NoReplyRouteError is SendStatus.no_reply_route: the message being answered
// came from the operator or the server and declared no reply destination, and
// the reply named no topic of its own.
type NoReplyRouteError struct{ InReplyTo uint64 }

func (e *NoReplyRouteError) Error() string {
	return fmt.Sprintf("send rejected: message %d came from the operator (or the server) "+
		"and declared no reply destination; answer in your own conversation, "+
		"or name a topic with --topic", e.InReplyTo)
}

// BoardSendParams is board send's request, minus the body.
type BoardSendParams struct {
	Topic           string // may be empty only with InReplyTo
	InReplyTo       uint64
	ReplyTo         string
	NoRetireOnReply bool
	NoWake          bool
	ExcludeSelf     bool
}

// BoardSendResult is what an accepted board send reports.
type BoardSendResult struct {
	Seq         uint64
	DeliveredTo uint16
}

// BoardSend publishes payload in the operator's name. The server stamps
// sender_kind=operator and needs Capability_BoardSend.
func (c *Client) BoardSend(ctx context.Context, p BoardSendParams, payload []byte) (BoardSendResult, error) {
	if p.Topic == "" && p.InReplyTo == 0 {
		return BoardSendResult{}, errors.New("board send: --topic required (or --in-reply-to)")
	}
	r, err := c.TaskControlWithPayload(ctx, func(streamID uint64) (*protocol.TaskControlRequest, error) {
		br := protocol.BoardSendRequest{PayloadStreamId: streamID, InReplyTo: p.InReplyTo}
		if !br.SetTopic([]byte(p.Topic)) {
			return nil, errors.New("board send: --topic too long")
		}
		if p.ReplyTo != "" && !br.SetReplyToTopic([]byte(p.ReplyTo)) {
			return nil, errors.New("board send: --reply-to too long")
		}
		br.SetNoRetireOnReply(p.NoRetireOnReply)
		br.SetNoWake(p.NoWake)
		br.SetExcludeSelf(p.ExcludeSelf)
		req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_BoardSend}}
		req.SetBoardSend(br)
		return req, nil
	}, payload)
	if err != nil {
		return BoardSendResult{}, fmt.Errorf("board send: %w", err)
	}
	if r.Err != nil {
		return BoardSendResult{}, r.Err
	}
	resp := r.Resp.BoardSend()
	if resp == nil || r.Resp.Kind != protocol.TaskControlKind_BoardSend {
		return BoardSendResult{}, fmt.Errorf("BoardSend: unexpected response kind=%v", r.Resp.Kind)
	}
	switch resp.Status {
	case protocol.SendStatus_Ok:
		return BoardSendResult{Seq: resp.Seq, DeliveredTo: resp.DeliveredTo}, nil
	case protocol.SendStatus_NoReplyRoute:
		return BoardSendResult{}, &NoReplyRouteError{InReplyTo: p.InReplyTo}
	case protocol.SendStatus_UnknownInReplyTo:
		return BoardSendResult{}, fmt.Errorf("board send: --in-reply-to %d is not on the board "+
			"(evicted past the topic's ring or TTL, or purged)", p.InReplyTo)
	default:
		return BoardSendResult{}, fmt.Errorf("board send rejected: %v (%d bytes)", resp.Status, len(payload))
	}
}

// BoardWake wakes every task subscribed to topic and publishes nothing.
// Returns how many tasks a wake was emitted for.
func (c *Client) BoardWake(ctx context.Context, topic string) (int, error) {
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_BoardWake}}
	var bw protocol.BoardWakeRequest
	if !bw.SetTopic([]byte(topic)) {
		return 0, errors.New("board wake: topic too long")
	}
	req.SetBoardWake(bw)
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return 0, err
	}
	w := resp.BoardWake()
	if w == nil || resp.Kind != protocol.TaskControlKind_BoardWake {
		return 0, fmt.Errorf("BoardWake: unexpected response kind=%v", resp.Kind)
	}
	return int(w.Woken), nil
}

// BoardSend is a package-level fresh-dial wrapper for (*Client).BoardSend.
func BoardSend(ctx context.Context, peerCID objproto.ConnectionID, p BoardSendParams, payload []byte) (BoardSendResult, error) {
	c, err := Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		return BoardSendResult{}, err
	}
	defer c.Close()
	return c.BoardSend(ctx, p, payload)
}

// BoardWake is a package-level fresh-dial wrapper for (*Client).BoardWake.
func BoardWake(ctx context.Context, peerCID objproto.ConnectionID, topic string) (int, error) {
	c, err := Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		return 0, err
	}
	defer c.Close()
	return c.BoardWake(ctx, topic)
}

// SenderKindName is the sender kind as every surface prints it: lowercase,
// matching the .bgn names. protocol.SenderKind.String() is the generator's
// CamelCase ("Operator"), which is not what a JSON field or a row should say.
func SenderKindName(k protocol.SenderKind) string {
	switch k {
	case protocol.SenderKind_Agent:
		return "agent"
	case protocol.SenderKind_Operator:
		return "operator"
	case protocol.SenderKind_Server:
		return "server"
	case protocol.SenderKind_Credential:
		return "credential"
	default:
		return fmt.Sprintf("sender_kind(%d)", uint8(k))
	}
}

// SenderLabel is the sender as a row names it in full: the kind itself for the
// operator and the server, whose from_task may be zero, a credential by name
// (credentialSender), else the task hex as given. SenderDisplay is the short
// form.
func SenderLabel(kind, fromTaskHex, name string) string {
	switch kind {
	case "operator", "server":
		return kind
	case "credential":
		return credentialSender(fromTaskHex, name)
	}
	return fromTaskHex
}

// SenderDisplay is the short name a surface shows for a sender: SenderParty,
// except that a credential shows as credentialSender. Not a conversation key —
// SenderParty is, and a credential's party stays its 8-hex id, the suffix of
// the chat.<id> its replies go to.
func SenderDisplay(kind, fromTaskHex, name string) string {
	if kind == "credential" {
		return credentialSender(fromTaskHex, name)
	}
	return SenderParty(kind, fromTaskHex)
}

// credentialSender is "credential <name>", or "credential <8-hex>" for an
// unnamed one (credential-tasks D10).
func credentialSender(fromTaskHex, name string) string {
	if name == "" {
		name = SenderParty("credential", fromTaskHex)
	}
	return "credential " + vtgrid.SanitizeTitle(name, len(name))
}
