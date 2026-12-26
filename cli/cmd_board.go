package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// boardMsToRFC3339 converts a Unix millisecond timestamp to an RFC3339 string.
func boardMsToRFC3339(ms uint64) string {
	return time.UnixMilli(int64(ms)).UTC().Format(time.RFC3339)
}

// boardAgentOrDash renders an unattributed sender profile as "-" so the column
// never collapses to an empty run of spaces.
func boardAgentOrDash(profile string) string {
	if profile == "" {
		return "-"
	}
	return profile
}

// boardSenderOrDash is the sender kind for a text row. "-" only when the
// server predates the field; "agent" is printed like the other two kinds,
// because a kind left out reads as "no kind" rather than as the default.
func boardSenderOrDash(kind string) string {
	if kind == "" {
		return "-"
	}
	return kind
}

// RunBoardSubcmd handles the board sub-subcommands (topics, read, retract,
// purge).
// verb is the first arg after "board"; rest is the remaining args.
// All output (including purge JSON) is written to out.
// The caller is responsible for routing unknown verbs and printing board usage.
// boardHostOrDash renders an empty hostname as "-". Empty is a real state: the
// task is registered on the board (its chat.<short-id> is seeded) but has not
// run a harness-cli command yet, which is what fills the hostname in.
func boardHostOrDash(h string) string {
	if h == "" {
		return "-"
	}
	return h
}

// emitBoardMessageJSON writes one JSON-Lines record for a retained board
// message. It mirrors the `agent inbox --json` record shape where the fields
// overlap — seq, in_reply_to, topic, from{...}, and the body fields, which
// both write through PutPayloadFields — so the two feeds parse the same way,
// and carries the operator-only columns board read's text row shows:
// reply_to_topic, received_at (epoch-ms + RFC3339), shown_to (delivery marks,
// derived from subs exactly as the text row is, so they cannot drift), and the
// retracted trio. payload_b64 always holds the exact bytes: this record is
// read by a script or an operator, never spliced into a prompt. A
// BoardMessage exposes its sender as a task hex string with no RunnerID, so
// from omits runner_id rather than emit an empty one; agent is left as the raw
// profile ("" = server could not attribute a runtime), not the "-" the text
// view substitutes.
func emitBoardMessageJSON(out io.Writer, topic string, m BoardMessage, subs []BoardSubscriberRow) {
	shownN, shownTotal := ShownTo(subs, topic, m.Seq)
	rec := map[string]any{
		"seq":            m.Seq,
		"in_reply_to":    m.InReplyTo,
		"topic":          topic,
		"reply_to_topic": m.ReplyToTopic,
		"shown_to":       map[string]any{"shown": shownN, "total": shownTotal},
		"received_at_ms": m.ReceivedAtMs,
		"received_at":    boardMsToRFC3339(m.ReceivedAtMs),
		"retracted":      m.Retracted,
		"sender_kind":    m.SenderKind,
		"from": map[string]any{
			"task_id":  m.FromTaskHex,
			"hostname": m.FromHostname,
			"agent":    m.FromAgentProfile,
			"name":     m.FromName,
		},
	}
	PutPayloadFields(rec, m.Payload, false)
	// retracted_at_ms is emitted only when the message is withdrawn: a 0 epoch
	// timestamp on every live line reads as "retracted at 1970", not "not
	// retracted". retracted (the bool) is always present for addressability.
	if m.Retracted {
		rec["retracted_at_ms"] = m.RetractedAtMs
		rec["retracted_by"] = RetractedByLabel(m)
	}
	line, _ := json.Marshal(rec)
	fmt.Fprintln(out, string(line))
}

// RunBoardSubcmd parses one `board <sub>` line from the declaration
// (cli/verb) and runs it. The sub-verb parameter is named sub rather than verb
// because the package it now parses through carries that name.
func RunBoardSubcmd(ctx context.Context, cid objproto.ConnectionID, sub string, rest []string, out io.Writer) error {
	sp, ok := verb.Lookup("board", sub)
	if !ok {
		return fmt.Errorf("board: unknown sub-verb %q", sub)
	}
	sp = sp.For(verb.CLI)
	fs := sp.NewFlagSet(flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bnd, perr := sp.Parse(fs, rest)
	if perr != nil {
		return perr
	}
	act, berr := sp.BuildFunc()(bnd)
	if berr != nil {
		return berr
	}
	return RunBoardAction(ctx, cid, act.(verb.BoardAction), out, os.Stderr)
}

// RunBoardAction is RunBoardSubcmd for a caller that already has the parsed
// action -- the generated CLI dispatch, which parses from the declaration
// itself rather than handing this function a sub-verb string to look up.
// stderr takes what the command line shows on fd 2 -- empty-topic notes,
// unavailable subscriber counts -- so an MCP tool call can return it (spec
// D20).
func RunBoardAction(ctx context.Context, cid objproto.ConnectionID, ba verb.BoardAction, out, stderr io.Writer) error {
	switch ba.Sub {
	case verb.SubTopics:
		rows, err := BoardTopics(ctx, cid)
		if err != nil {
			return err
		}
		// The listing is the UNION of topics that exist and patterns that are
		// subscribed. A topic only comes into existence when something is
		// published to it, so listing board topics alone hides the state most
		// worth seeing: subscribed, nothing published yet. One
		// BoardSubscribers("") call yields both the per-topic count and every
		// subscribed name, so this costs one extra round trip, not one per row.
		subs := map[string]int{}
		subsOK := true
		if srows, serr := BoardSubscribers(ctx, cid, ""); serr == nil {
			for _, sr := range srows {
				for _, pat := range sr.Patterns {
					subs[pat.Name]++
				}
			}
		} else {
			// Requires board_observe; a caller without it still gets the topics.
			subsOK = false
			fmt.Fprintf(stderr, "board topics: subscriber counts unavailable: %v\n", serr)
		}

		type topicRow struct {
			name      string
			msgs      int
			retracted int
			lastSeq   uint64
			lastMs    uint64
			published bool
			retention *TopicRetention
		}
		byName := map[string]topicRow{}
		for _, r := range rows {
			byName[r.Name] = topicRow{r.Name, r.MsgCount, r.RetractedCount, r.LastSeq, r.LastPublishedAtMs, r.Retention == nil || r.LastSeq > 0 || r.RetractedCount > 0, r.Retention}
		}
		for pat := range subs {
			if _, ok := byName[pat]; !ok {
				byName[pat] = topicRow{name: pat}
			}
		}
		names := make([]string, 0, len(byName))
		for n := range byName {
			names = append(names, n)
		}
		sort.Strings(names)
		if ba.JSON {
			// One object per topic, same fields the text form shows. subs is
			// omitted rather than zeroed when the count is unavailable: a
			// caller without board_observe would otherwise read "0
			// subscribers" as a measurement.
			enc := json.NewEncoder(out)
			for _, n := range names {
				r := byName[n]
				rec := map[string]any{
					"topic": r.name, "msgs": r.msgs, "published": r.published,
					"retracted": r.retracted, "last_seq": r.lastSeq,
					"last": boardMsToRFC3339(r.lastMs),
				}
				if subsOK {
					rec["subs"] = subs[n]
				}
				// Present only on a retained topic: whether a topic is retained
				// is the subject here, so absence is the answer, not elision.
				if rt := r.retention; rt != nil {
					rec["retain"] = rt.Label()
					if !rt.ExpiresAt.IsZero() {
						rec["retain_until"] = rt.ExpiresAt.UTC().Format(time.RFC3339)
					}
					rec["retain_by"] = rt.SetByLabel()
					rec["disk_bytes"] = rt.DiskBytes
					if rt.RingFloor != 0 {
						rec["flushed_through"] = rt.RingFloor
					}
				}
				if err := enc.Encode(rec); err != nil {
					return err
				}
			}
			return nil
		}
		for _, n := range names {
			r := byName[n]
			subCol := ""
			if subsOK {
				subCol = fmt.Sprintf("  subs=%d", subs[n])
			}
			retainCol := ""
			if rt := r.retention; rt != nil {
				retainCol = "  " + rt.Summary()
			}
			if !r.published {
				fmt.Fprintf(out, "%s  msgs=0%s%s  (nothing published yet)\n", r.name, subCol, retainCol)
				continue
			}
			// retracted= appears only when the topic holds withdrawn messages.
			// It is NOT part of msgs=: msgs answers "how much would a
			// subscriber receive", so a topic whose ring emptied through
			// retraction must read msgs=0 while still showing what is there to
			// audit.
			retractedCol := ""
			if r.retracted > 0 {
				retractedCol = fmt.Sprintf("  retracted=%d", r.retracted)
			}
			fmt.Fprintf(out, "%s  msgs=%d%s%s%s  last_seq=%d  last=%s\n",
				r.name, r.msgs, retractedCol, subCol, retainCol, r.lastSeq, boardMsToRFC3339(r.lastMs))
		}

	case verb.SubRead:
		inReplyTo := &ba.InReplyTo
		topic := ba.Topic
		if ba.Limit > 65535 {
			return fmt.Errorf("board read: --limit %d is over 65535", ba.Limit)
		}
		// ONE dialed client for every request this verb makes (the messages,
		// the delivery marks, the flush check). The package-level helpers dial
		// per call, which turned one board read into a handshake per request.
		c, derr := Dial(ctx, cid, protocol.ClientSurface_Cli)
		if derr != nil {
			return derr
		}
		defer c.Close()
		if ba.Archive != "" {
			return readArchive(ctx, c, ba, out, stderr)
		}
		msgs, found, err := c.BoardReadPage(ctx, topic, ba.Before, uint16(ba.Limit))
		if err != nil {
			return err
		}
		if ba.Limit == 0 {
			// The ring only. On a flushed topic everything older is on disk,
			// and nothing on this output would say so.
			defer flushedHint(ctx, c, topic, stderr)
		}
		if !found {
			// Exit 0 per spec, but say which nothing this is: "no such topic"
			// and "topic with an empty ring" both print nothing on stdout, and
			// the exit code does not separate them either. Diagnostics go to
			// stderr so `board read T | ...` stays clean — the same split
			// cli/notify.go and cli/attach_native.go use.
			fmt.Fprintf(stderr, "board read: topic %q is not on the board (never published, or evicted / purged)\n", topic)
			return nil
		}
		if len(msgs) == 0 {
			fmt.Fprintf(stderr, "board read: topic %q is on the board but holds no messages\n", topic)
			return nil
		}
		// Who has actually been handed each of these. The subscriber rows carry
		// one watermark per (task, topic); ShownTo turns that into a per-message
		// answer, which is the question an operator reading a topic has. A
		// failure here is not fatal to the listing: the rows still print, with
		// shown_to=0/0, and the reason goes to stderr.
		subs, serr := c.BoardSubscribers(ctx, topic)
		if serr != nil {
			fmt.Fprintf(stderr, "board read: delivery marks unavailable: %v\n", serr)
		}
		shown := printBoardMessages(out, topic, msgs, subs, ba, func(m BoardMessage) string {
			return " " + ShownToLabel(subs, topic, m.Seq)
		})
		if shown == 0 {
			// Third way to print nothing: the topic has messages, none of them
			// a reply to the requested seq.
			fmt.Fprintf(stderr, "board read: topic %q holds %d message(s), none replying to %d\n",
				topic, len(msgs), *inReplyTo)
		}

	case verb.SubFlush:
		through, dropped, err := BoardFlush(ctx, cid, ba.Topic)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "{\"status\":\"ok\",\"topic\":%q,\"through\":%d,\"dropped\":%d}\n", ba.Topic, through, dropped)

	case verb.SubArchive:
		a, err := BoardArchive(ctx, cid, ba.Topic)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "{\"status\":\"ok\",\"topic\":%q,\"archive\":%q,\"through\":%d,\"count\":%d}\n", ba.Topic, a.ID, a.Through, a.Count)

	case verb.SubArchives:
		rows, err := BoardArchives(ctx, cid, ba.Topic)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(out)
		for _, r := range rows {
			if ba.JSON {
				if err := enc.Encode(r.JSON()); err != nil {
					return err
				}
				continue
			}
			fmt.Fprintln(out, r.Summary())
		}
		if len(rows) == 0 && !ba.JSON {
			fmt.Fprintln(stderr, "board archives: none")
		}
		return nil
	case verb.SubThread:
		// The chain view. It collects EVERY topic the operator can see —
		// a conversation spans topics by construction (each agent receives
		// on its own chat.<short-id>) — and hands one flat list to
		// BuildThreads. The rows carry the topic each message landed on.
		// Chains, not messages, are the unit the selectors pick, and the
		// collection is shared with the WebUI's wasm bridge: CollectThreads
		// owns which topics are read as well as the union-find, the --task
		// semantics and the --seq error. The agent face (cli/agent/thread.go)
		// reaches the same SelectThreads by its own collection route, which is
		// the only part that differs between the two faces.
		rows, serr := CollectThreads(ctx, cid, ThreadFilter{
			Tasks:        ba.Tasks,
			Seq:          ba.Seq,
			Conversation: ba.Conversation,
		})
		if serr != nil {
			return serr
		}
		return renderThreadRows(out, stderr, ba, rows)

	case verb.SubSubscribers:
		// Optional <topic>: with it, only the tasks a publish to that topic
		// would reach; without it, every task known to the board.
		topic := ba.Topic
		rows, err := BoardSubscribers(ctx, cid, topic)
		if err != nil {
			return err
		}
		return renderSubscriberRows(out, rows, ba.JSON)

	case verb.SubWake:
		n, err := BoardWake(ctx, cid, ba.Topic)
		if err != nil {
			return err
		}
		line, _ := json.Marshal(map[string]any{"topic": ba.Topic, "status": "ok", "woken": n})
		fmt.Fprintln(out, string(line))
		return nil

	case verb.SubRetract:
		// --seq required and non-zero is enforced in the verb's Build:
		// deliberately NOT purge's "0 means the whole topic", because
		// withdrawing a topic-full of other agents' messages on a mistyped flag
		// is exactly the accident this verb should not be able to have.
		topic, seq := ba.Topic, &ba.Seq
		ok, err := BoardRetract(ctx, cid, topic, *seq)
		if err != nil {
			return err
		}
		status := "ok"
		if !ok {
			// One answer for: no such topic, no such seq, and a seq already
			// withdrawn. The server does not tell them apart on purpose.
			status = "not_found"
		}
		fmt.Fprintf(out, "{\"status\":%q,\"topic\":%q,\"seq\":%d}\n", status, topic, *seq)

	case verb.SubClearContacts:
		removed, found, err := BoardContactsClear(ctx, cid, ba.Task, ba.Topic)
		if err != nil {
			return err
		}
		if ba.JSON {
			status := "ok"
			if !found {
				status = "not_found"
			}
			return json.NewEncoder(out).Encode(map[string]any{
				"status": status, "task_id": ba.Task, "topic": ba.Topic, "removed": removed,
			})
		}
		fmt.Fprintln(out, ClearContactsLabel(ba.Task, ba.Topic, removed, found))

	case verb.SubSubscribe, verb.SubUnsubscribe, verb.SubJoin, verb.SubLeave:
		op := map[string]protocol.BoardMembershipOp{
			verb.SubSubscribe: protocol.BoardMembershipOp_Subscribe, verb.SubUnsubscribe: protocol.BoardMembershipOp_Unsubscribe,
			verb.SubJoin: protocol.BoardMembershipOp_Join, verb.SubLeave: protocol.BoardMembershipOp_Leave,
		}[ba.Sub]
		if err := BoardMembership(ctx, cid, ba.Task, ba.Topic, op); err != nil {
			return err
		}
		fmt.Fprintf(out, "{\"status\":\"ok\",\"task\":%q,\"topic\":%q,\"op\":%q}\n", shortID(ba.Task), ba.Topic, ba.Sub)

	case verb.SubRetain:
		var ttl time.Duration
		var forever bool
		if !ba.Clear {
			var err error
			if ttl, forever, err = ParseRetainTTL(ba.TTL); err != nil {
				return fmt.Errorf("board retain: %w", err)
			}
		}
		if err := BoardRetain(ctx, cid, ba.Topic, ttl, forever, ba.Clear); err != nil {
			return err
		}
		retain := "cleared"
		if !ba.Clear {
			retain = TopicRetention{TTL: ttl, Forever: forever}.Label()
		}
		fmt.Fprintf(out, "{\"status\":\"ok\",\"topic\":%q,\"retain\":%q}\n", ba.Topic, retain)

	case verb.SubPurge:
		// Permuted, and load-bearing rather than convenient: with stdlib
		// parsing `board purge <topic> --seq N` -- the form the usage line
		// prints -- left --seq unread and fell through to seq 0, which is the
		// WHOLE TOPIC. Measured on a live board 2026-08-28: two messages, one
		// named, both destroyed. The declaration marks --seq WidensIfUnset and
		// an invariant test refuses to let this verb stop permuting.
		topic, seq := ba.Topic, &ba.Seq
		if ba.Archive != "" {
			purged, found, err := BoardArchivePurge(ctx, cid, ba.Archive, *seq)
			if err != nil {
				return err
			}
			status := "ok"
			if !found {
				status = "not_found"
			}
			fmt.Fprintf(out, "{\"status\":%q,\"archive\":%q,\"purged\":%d}\n", status, ba.Archive, purged)
			return nil
		}
		purged, found, err := BoardPurge(ctx, cid, topic, *seq)
		if err != nil {
			return err
		}
		status := "ok"
		if !found {
			status = "not_found"
		}
		fmt.Fprintf(out, "{\"status\":%q,\"topic\":%q,\"purged\":%d}\n", status, topic, purged)

	case verb.SubRetractThread, verb.SubPurgeThread:
		// ONE dialed client for the whole run. The package-level BoardRetract /
		// BoardPurge helpers used by the two cases above dial per call, which
		// is right for a verb that touches one message and wrong here: a
		// conversation is tens of them, so that would be tens of handshakes.
		c, derr := Dial(ctx, cid, protocol.ClientSurface_Cli)
		if derr != nil {
			return derr
		}
		defer c.Close()

		op := ThreadRetract
		if ba.Sub == verb.SubPurgeThread {
			op = ThreadPurge
		}
		res, ferr := FanoutThread(ctx, c, op, ThreadFilter{
			Tasks:        ba.Tasks,
			Seq:          ba.Seq,
			Conversation: ba.Conversation,
		})
		if ferr != nil {
			return ferr
		}
		if ba.JSON {
			for _, row := range res.Rows {
				b, merr := json.Marshal(row)
				if merr != nil {
					return merr
				}
				fmt.Fprintf(out, "%s\n", b)
			}
		} else {
			fmt.Fprintf(out, "thread: %s\n%s\n", res.Header, res.Summary())
		}
		// The partial result is printed BEFORE the error that stopped the run,
		// so what completed is on screen next to the reason the rest is not.
		if res.Err != nil {
			return res.Err
		}

	default:
		return fmt.Errorf("unknown board subcommand: %q", ba.Sub)
	}
	return nil
}

// renderThreadRows is the operator face's call into RenderThreads; the two
// faces share one renderer so their rows cannot drift.
func renderThreadRows(out, stderr io.Writer, ba verb.BoardAction, rows []ThreadRow) error {
	// The destination is judged here, where it is still a file, and travels as
	// a mode. Obligation 2 of the spec's payload section lives in this line:
	// a redirected `board thread > out` must carry the published bytes.
	destFile, _ := out.(*os.File)
	return RenderThreads(out, rows, ThreadRenderOptions{
		JSON:        ba.JSON,
		HeadersOnly: ba.HeadersOnly,
		Body:        BodyModeFor(destFile, ba.Raw),
		Window:      ThreadWindowOperator,
		Stderr:      stderr,
	}, nil)
}

// ThreadWindowOperator is the window statement the operator face prints. The
// wording is deliberate: it must not promise a duration the board does not
// honour. A topic dies when its last subscriber task finishes (Board.Revoke),
// and each topic holds at most the last 64 messages — the TTL exists but
// rarely fires first.
// ThreadWindowOperator is the window statement every operator-facing chain
// view prints. Exported because the WebUI shows it too and reaches it through
// the wasm bridge: one wording, not one per surface.
const ThreadWindowOperator = "board thread: shows what is still on the board — at most the last 64 messages per topic, kept until 30 minutes after that topic's last publish; ORPHAN marks a reply whose parent is outside that window"

// ThreadRenderOptions carries what the two faces of the thread view may
// differ on: output mode, body suppression, escaping, and the window
// statement — the agent face's says which topics it can see, the operator
// face's says which it cannot see past.
type ThreadRenderOptions struct {
	JSON        bool
	HeadersOnly bool
	// Body is stated by the caller rather than derived here: RenderThreads
	// writes to an io.Writer, and a viewport is not a file, so a destination
	// test at this level would silently answer BodyExact for the one surface
	// that must always escape.
	Body   BodyMode
	Window string
	// Stderr takes the window line in JSON mode, where it cannot join the
	// feed. Nil is os.Stderr.
	Stderr io.Writer
}

// RenderThreads draws the rows BuildThreads and SelectThreads produced.
//
// The window line is the spec's Risks requirement in visible form: an empty
// view must read as "nothing recent" rather than "broken", so the retention
// bounds are stated once, above the rows. In --json mode the line cannot join
// the feed (it would corrupt one-record-per-line framing), so it goes to
// stderr instead.
func RenderThreads(out io.Writer, rows []ThreadRow, opts ThreadRenderOptions, keep func(seq uint64) bool) error {
	if opts.JSON {
		fmt.Fprintln(stderrOr(opts.Stderr), opts.Window)
	} else {
		fmt.Fprintln(out, opts.Window)
	}

	mode := opts.Body

	// The filter is applied FIRST so a section header describes what will
	// actually print. Computing it from the unfiltered rows would announce
	// participants whose messages the filter removed.
	shown := rows
	if keep != nil {
		shown = make([]ThreadRow, 0, len(rows))
		for _, r := range rows {
			if keep(r.Msg.Seq) {
				shown = append(shown, r)
			}
		}
	}
	// Rows arrive grouped by conversation, so the section a row belongs to
	// changes exactly when its key does.
	sectionOf := map[string][]ThreadRow{}
	for _, r := range shown {
		sectionOf[r.Conversation] = append(sectionOf[r.Conversation], r)
	}
	current := ""

	for _, r := range shown {
		if opts.JSON {
			// No headers in JSON: the conversation key is a field on every
			// record, which a consumer groups by without parsing anything.
			emitThreadRowJSON(out, r, !opts.HeadersOnly)
			continue
		}
		if r.Conversation != current {
			current = r.Conversation
			fmt.Fprintf(out, "\n%s\n", ConversationHeader(sectionOf[current]))
		}
		// re= only on replies; reply-to only when the sender declared one;
		// ORPHAN only when it applies — the same "marker when it applies"
		// rule the board read rows use. A retracted message is still shown:
		// this row is where a withdrawal stays auditable.
		re := ""
		if r.Msg.InReplyTo != 0 {
			re = fmt.Sprintf(" re=%d", r.Msg.InReplyTo)
		}
		replyTo := ""
		if r.Msg.ReplyToTopic != "" {
			replyTo = fmt.Sprintf(" reply-to=%s", r.Msg.ReplyToTopic)
		}
		marker := ""
		if r.Orphan {
			marker = " ORPHAN"
		}
		if r.Msg.Retracted {
			marker += fmt.Sprintf(" RETRACTED at=%s by=%s",
				boardMsToRFC3339(r.Msg.RetractedAtMs), RetractedByLabel(r.Msg))
		}
		fmt.Fprintf(out, "%s#%d%s%s topic=%s from=%s host=%s agent=%s size=%d at=%s%s\n",
			TreePrefix(r.IsLast), r.Msg.Seq, re, replyTo, r.Topic,
			SenderDisplay(r.Msg.SenderKind, r.Msg.FromTaskHex, r.Msg.FromName), r.Msg.FromHostname,
			boardAgentOrDash(r.Msg.FromAgentProfile), r.Size,
			boardMsToRFC3339(r.Msg.ReceivedAtMs), marker)
		if !opts.HeadersOnly {
			writeBoardBody(out, r.Msg.Payload, mode)
		}
	}
	return nil
}

// emitThreadRowJSON writes one JSON-Lines record for a chain row. The record
// mirrors `board read --json`'s shape where the fields overlap (seq,
// in_reply_to, topic, reply_to_topic, received_at, retracted, from, and the
// PutPayloadFields body) so the two feeds parse the same way, and adds the
// chain placement: depth, is_last (the gutter flags per level, for a renderer
// that wants them) and orphan. seq and in_reply_to are JSON numbers here — the
// same choice emitBoardMessageJSON makes; the decimal-string rule (D6) is the
// wasm boundary's, where a JS float64 would silently corrupt the ~1.9e18 seq.
// includeBody=false (--headers-only) omits the body, in either form.
func emitThreadRowJSON(out io.Writer, r ThreadRow, includeBody bool) {
	rec := map[string]any{
		"seq":            r.Msg.Seq,
		"in_reply_to":    r.Msg.InReplyTo,
		"topic":          r.Topic,
		"depth":          r.Depth,
		"is_last":        r.IsLast,
		"orphan":         r.Orphan,
		"reply_to_topic": r.Msg.ReplyToTopic,
		"received_at_ms": r.Msg.ReceivedAtMs,
		"received_at":    boardMsToRFC3339(r.Msg.ReceivedAtMs),
		"retracted":      r.Msg.Retracted,
		// size is carried even under --headers-only, where there is no body to
		// measure: it is the one field a consumer of that form cannot derive.
		"size": r.Size,
		// The conversation this row's chain belongs to. Emitted so a consumer
		// groups by the same key the text view sections on, rather than
		// re-deriving a grouping that could disagree with it.
		"conversation": r.Conversation,
		"sender_kind":  r.Msg.SenderKind,
		"from": map[string]any{
			"task_id":  r.Msg.FromTaskHex,
			"hostname": r.Msg.FromHostname,
			"agent":    r.Msg.FromAgentProfile,
			"name":     r.Msg.FromName,
		},
	}
	if r.Msg.Retracted {
		// retracted_at_ms emitted only when true, same rule as board read.
		rec["retracted_at_ms"] = r.Msg.RetractedAtMs
		rec["retracted_by"] = RetractedByLabel(r.Msg)
	}
	if includeBody {
		PutPayloadFields(rec, r.Msg.Payload, false)
	}
	line, _ := json.Marshal(rec)
	fmt.Fprintln(out, string(line))
}

// RunBoardSend is `board send`: publish in the operator's name. The ok line
// mirrors agent send's (seq, delivered_to, bytes, source) because the same two
// mistakes -- a body that went out wrong, a topic nobody holds -- are what it
// exists to show.
func RunBoardSend(ctx context.Context, cid objproto.ConnectionID, a verb.BoardSendAction, stdin io.Reader, out io.Writer) error {
	payload, source, err := ResolvePayload(a.DataSet, a.Data, a.Positional, stdin)
	if err != nil {
		return err
	}
	res, err := BoardSend(ctx, cid, BoardSendParams{
		Topic: a.Topic, InReplyTo: a.InReplyTo, ReplyTo: a.ReplyTo,
		NoRetireOnReply: a.NoRetireOnReply, NoWake: a.NoWake, ExcludeSelf: a.ExcludeSelf,
	}, payload)
	if err != nil {
		return err
	}
	line, _ := json.Marshal(map[string]any{
		"seq": res.Seq, "status": "ok", "delivered_to": res.DeliveredTo,
		// What was ASKED, not a count: how many tasks were actually woken is
		// delivered_to minus any that were waiting on the topic, and the
		// response does not carry that split.
		"woke":  !a.NoWake,
		"bytes": len(payload), "source": source,
	})
	fmt.Fprintln(out, string(line))
	return nil
}

// renderSubscriberRows writes `board subscribers` output, text or JSON Lines.
func renderSubscriberRows(out io.Writer, rows []BoardSubscriberRow, asJSON bool) error {
	if asJSON {
		// The patterns stay STRUCTURED here rather than collapsing into the
		// text form's `name(shown=N pending=M)`, which a consumer would have
		// to parse back out.
		enc := json.NewEncoder(out)
		for _, r := range rows {
			pats := make([]map[string]any, 0, len(r.Patterns))
			for _, p := range r.Patterns {
				pats = append(pats, map[string]any{
					"topic": p.Name, "shown": p.Shown, "pending": p.Pending, "joined": p.Joined,
				})
			}
			contacts := r.Contacts
			if contacts == nil {
				contacts = []string{}
			}
			if err := enc.Encode(map[string]any{
				"task_id": r.TaskHex, "host": r.Hostname,
				"agent": r.AgentProfile, "topics": pats, "contacts": contacts,
			}); err != nil {
				return err
			}
		}
		return nil
	}
	for _, r := range rows {
		// shown / pending per topic: how far the automatic injection path has
		// reached for this task, and how much sits above it. This is the
		// answer to "did the agent actually get my message" that used to
		// require guessing at a cursor file on the runner host.
		pats := "-"
		if len(r.Patterns) > 0 {
			parts := make([]string, 0, len(r.Patterns))
			for _, p := range r.Patterns {
				// joined: marks a member (board join): it may publish there.
				name := p.Name
				if p.Joined {
					name = "joined:" + name
				}
				parts = append(parts, fmt.Sprintf("%s(shown=%d pending=%d)", name, p.Shown, p.Pending))
			}
			pats = strings.Join(parts, ",")
		}
		fmt.Fprintf(out, "%s host=%s agent=%s topics=%s contacts=%s\n",
			r.TaskHex, boardHostOrDash(r.Hostname), boardAgentOrDash(r.AgentProfile), pats, ContactsLabel(r.Contacts))
	}
	return nil
}

// printBoardMessages prints board read's rows, honouring --in-reply-to,
// --json and --raw, and returns how many it printed. shownTo renders the
// delivery column (" shown_to=n/m") or "" where it means nothing, as on an
// archive.
func printBoardMessages(out io.Writer, topic string, msgs []BoardMessage, subs []BoardSubscriberRow, ba verb.BoardAction, shownTo func(BoardMessage) string) int {
	inReplyTo, asJSON := &ba.InReplyTo, &ba.JSON
	shown := 0
	// The body mode is judged ONCE, from the real destination, before the
	// loop: stdout is os.Stdout in the generated dispatch, and a test's
	// bytes.Buffer is not an *os.File at all. Both fail toward BodyExact —
	// the mode nobody set yields the published bytes, which is obligation
	// 2: escaping a redirect would corrupt extraction invisibly.
	destFile, _ := out.(*os.File)
	mode := BodyModeFor(destFile, ba.Raw)
	for _, m := range msgs {
		if *inReplyTo != 0 && m.InReplyTo != *inReplyTo {
			continue
		}
		shown++
		if *asJSON {
			emitBoardMessageJSON(out, topic, m, subs)
			continue
		}
		// re= is printed only on replies: on a board where nothing replies
		// yet, a re=0 on every line is noise.
		re := ""
		if m.InReplyTo != 0 {
			re = fmt.Sprintf(" re=%d", m.InReplyTo)
		}
		// Same rule as re= above: the marker prints only when it applies.
		// A retracted= on every live line would be noise, and this row is
		// the only place a withdrawn message is visible at all — the agent
		// paths dropped it the moment its author called retract.
		retracted := ""
		if m.Retracted {
			// by= is part of the marker, not an extra: with two verbs able
			// to withdraw a message, "RETRACTED" alone would read as the
			// author having done it whoever actually did.
			retracted = fmt.Sprintf(" RETRACTED at=%s by=%s",
				boardMsToRFC3339(m.RetractedAtMs), RetractedByLabel(m))
		}
		// Same rule again: only senders that declared a destination get
		// this. It answers "where did the answer to #N go", which nothing
		// else on the board can -- the routing is resolved server-side off
		// this row and appears in no message's text.
		replyTo := ""
		if m.ReplyToTopic != "" {
			replyTo = fmt.Sprintf(" reply-to=%s", m.ReplyToTopic)
		}
		fmt.Fprintf(out, "#%d%s%s from=%s sender=%s host=%s agent=%s size=%d at=%s%s%s\n",
			m.Seq, re, replyTo, SenderLabel(m.SenderKind, m.FromTaskHex, m.FromName), boardSenderOrDash(m.SenderKind),
			m.FromHostname, boardAgentOrDash(m.FromAgentProfile),
			len(m.Payload), boardMsToRFC3339(m.ReceivedAtMs),
			shownTo(m), retracted)
		// JSON-indent behaviour lives in writeBoardBody now, along with the
		// escape gate; json escapes C0 but leaves C1 raw, so the escaped
		// mode still needs its pass there.
		writeBoardBody(out, m.Payload, mode)
	}
	return shown
}

// readArchive is board read --archive: a page of an archive, 64 unless
// --limit says otherwise, withdrawn messages marked as on a topic.
func readArchive(ctx context.Context, c *Client, ba verb.BoardAction, out, stderr io.Writer) error {
	limit := ba.Limit
	if limit == 0 {
		limit = 64
	}
	msgs, found, err := c.BoardArchiveRead(ctx, ba.Archive, ba.Before, uint16(limit))
	if err != nil {
		return err
	}
	if !found {
		fmt.Fprintf(stderr, "board read: no archive %q (board archives lists them)\n", ba.Archive)
		return nil
	}
	if len(msgs) == 0 {
		fmt.Fprintf(stderr, "board read: archive %q holds nothing below seq %d\n", ba.Archive, ba.Before)
		return nil
	}
	// The rows name the topic the messages were posted to, as board read of
	// that topic would: --json carries it on every record.
	topic := ""
	if rows, err := c.BoardArchives(ctx, ""); err == nil {
		for _, r := range rows {
			if r.ID == ba.Archive {
				topic = r.Topic
			}
		}
	}
	printBoardMessages(out, topic, msgs, nil, ba, func(BoardMessage) string { return "" })
	return nil
}

// flushedHint tells the reader of a flushed topic's ring that what came before
// it is on disk, and how to page it. On stderr, as board read's other
// diagnostics, so `board read T | ...` stays clean.
func flushedHint(ctx context.Context, c *Client, topic string, stderr io.Writer) {
	rows, err := c.BoardTopics(ctx)
	if err != nil {
		return
	}
	for _, r := range rows {
		if r.Name == topic && r.Retention != nil && r.Retention.RingFloor != 0 {
			fmt.Fprintf(stderr, "board read: %s was flushed through seq %d; older messages are on disk: board read %s --limit 64\n",
				topic, r.Retention.RingFloor, topic)
		}
	}
}
