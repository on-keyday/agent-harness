// Pure model for the Board view (data unit; architecture spec §8 item 5).
// STRICT RULE (structure_test.mjs C3): NO Number(), parseInt(), or parseFloat()
// anywhere in data/board*.js — board seq values are 64-bit decimal strings.
import {
  boardMinSeq,
  boardOlderCursor,
  boardSendRequest,
  boardSendResultLine,
  boardOpenTopicName,
  boardRetainMeta,
  boardFlushResultLine,
  boardArchiveResultLine,
  boardTimeLabel,
  boardRetainButtonLabel,
  boardRetainResultLine,
  boardComposeReplyDefault,
  boardRowRemoval,
  boardPatternLabel,
  boardComposeTarget,
  boardSendDefaults,
} from "../kernel/classic.js";

export {
  boardMinSeq,
  boardOlderCursor,
  boardSendRequest,
  boardSendResultLine,
  boardOpenTopicName,
  boardRetainMeta,
  boardFlushResultLine,
  boardArchiveResultLine,
  boardTimeLabel,
  boardRetainButtonLabel,
  boardRetainResultLine,
  boardComposeReplyDefault,
  boardRowRemoval,
  boardPatternLabel,
  boardComposeTarget,
  boardSendDefaults,
};

// A subscriber row's reply routes (its "contacts"): what the operator reads
// before granting board_peer. "-" is a measurement (none held), not missing
// data, so a row with none still says so.
export function contactsLabel(contacts) {
  const n = (contacts || []).length;
  return n ? `contacts=${n}` : "contacts=-";
}

// The routes held across every row, for the subscribers button.
export function contactsTotal(rows) {
  let n = 0;
  for (const r of rows || []) n += (r.contacts || []).length;
  return n;
}

// Preserves 64-bit decimal seq strings untouched.
export function seqString(seq) {
  return seq === undefined || seq === null ? "" : String(seq);
}

// Merges published topics with subscriber-only (unpublished) topic patterns,
// matching main.js:9082-9121.
export function mergeTopicsAndSubscribers(topics, subscribers) {
  const byName = new Map();
  for (const t of topics || []) {
    byName.set(t.name, {
      name: t.name,
      published: true,
      lastSeq: seqString(t.lastSeq),
      lastPublishedAtMs: t.lastPublishedAtMs || 0,
      msgCount: t.msgCount || 0,
      retractedCount: t.retractedCount || 0,
      retain: t.retain || "",
      retainMeta: boardRetainMeta(t),
      subCount: 0,
      raw: t,
    });
  }
  for (const sub of subscribers || []) {
    for (const p of sub.patterns || []) {
      // The bridge answers each pattern as {name, shown, pending, joined}
      // (harnessBoardSubscribers); a bare string is tolerated.
      const label = typeof p === "string" ? p : String((p && (p.name || p.pattern)) || "");
      if (!label) continue;
      if (byName.has(label)) {
        byName.get(label).subCount += 1;
      } else if (!label.includes("*")) {
        byName.set(label, {
          name: label,
          published: false,
          lastSeq: "",
          lastPublishedAtMs: 0,
          msgCount: 0,
          retractedCount: 0,
          retain: "",
          retainMeta: "",
          subCount: 1,
          raw: null,
        });
      }
    }
  }
  return [...byName.values()].sort((a, b) => {
    if (a.published !== b.published) return a.published ? -1 : 1;
    if (b.lastPublishedAtMs !== a.lastPublishedAtMs) {
      return b.lastPublishedAtMs > a.lastPublishedAtMs ? 1 : -1;
    }
    return a.name.localeCompare(b.name);
  });
}

export function formatChainExport(thread) {
  if (!thread) return "";
  if (thread.text) return String(thread.text);
  const lines = [];
  for (const r of thread.rows || []) {
    const from = (r.from && r.from.senderParty) || r.fromTask || "";
    lines.push(`[${r.topic || ""}#${seqString(r.seq)}] ${from}: ${r.body || ""}`);
  }
  return lines.join("\n");
}

// chainExportFile: what the Chains export shows, copies and saves, in the format
// picked there. "json" is the answer the view was painted from without its
// rendered `text`: seqs stay the decimal strings they arrive as. The file name
// carries the time in UTC, so one export does not take the name of another.
export function chainExportFile(thread, format, now) {
  const stamp = now.toISOString().replace(/[-:]/g, "").replace(/\.\d+Z$/, "Z");
  if (format !== "json") return { name: `board-chains-${stamp}.txt`, text: formatChainExport(thread) };
  const t = thread || {};
  return {
    name: `board-chains-${stamp}.json`,
    text: JSON.stringify({ window: t.window || "", conversations: t.conversations || [], rows: t.rows || [] }, null, 2),
  };
}

// chainSections: harness.boardThread()'s answer as sections for the Chains
// view. The bridge sends `conversations` as [{key, header}] only — the messages
// are in `rows`, already in draw order and each tagged with its conversation —
// so a section is the header plus the rows that carry its key. Order is the
// bridge's (conversations by first appearance); nothing here re-walks
// inReplyTo.
export function chainSections(thread) {
  const byKey = new Map();
  const out = [];
  for (const c of (thread && thread.conversations) || []) {
    const s = { key: c.key, header: c.header || c.key, rows: [] };
    byKey.set(c.key, s);
    out.push(s);
  }
  for (const r of (thread && thread.rows) || []) {
    let s = byKey.get(r.conversation);
    if (!s) {
      s = { key: r.conversation, header: r.conversation, rows: [] };
      byKey.set(r.conversation, s);
      out.push(s);
    }
    s.rows.push(r);
  }
  return out;
}

// chainMeta: the one line under a chain row's gutter — the old page's bits
// (main.js boardChains), in the same order.
export function chainMeta(r) {
  const bits = ["#" + seqString(r.seq)];
  if (r.inReplyTo && String(r.inReplyTo) !== "0") bits.push("re=" + r.inReplyTo);
  if (r.replyToTopic) bits.push("reply-to=" + r.replyToTopic);
  bits.push("topic=" + (r.topic || ""));
  bits.push("from=" + String((r.from && r.from.senderParty) || ""));
  if (r.from && r.from.agentProfile) bits.push("agent=" + r.from.agentProfile);
  bits.push("size=" + (r.size === undefined ? 0 : r.size));
  return bits.join(" ");
}

// boardMsgMeta: the one line under a message's title in the topic and archive
// views — the old page's header bits, in its order. shown_to is on every topic
// row, zeros included: a message nobody was handed yet is what one looks for.
// An archive has no readers and the bridge says 0/0 there, so its view asks for
// the line without it.
export function boardMsgMeta(m, timeLabel, { shown = true } = {}) {
  const bits = [];
  if (m.inReplyTo && String(m.inReplyTo) !== "0") bits.push("re=" + m.inReplyTo);
  if (m.replyToTopic) bits.push("reply-to=" + m.replyToTopic);
  bits.push("host=" + (m.fromHostname || "-"));
  if (timeLabel) bits.push(timeLabel);
  if (shown) bits.push(`shown_to=${m.shownTo || 0}/${m.shownToTotal || 0}`);
  return bits.join("  ");
}

// topicMessageText: the body of a message read with harness.boardRead. That
// call names the field `payload` (a chain row, harness.boardChains, names it
// `body`); a JSON body is shown indented, anything else as it came.
export function topicMessageText(m) {
  const raw = m && m.payload != null ? String(m.payload) : "";
  try {
    return JSON.stringify(JSON.parse(raw), null, 2);
  } catch (_) {
    return raw;
  }
}
