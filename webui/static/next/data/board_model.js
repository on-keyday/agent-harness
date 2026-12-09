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
    lines.push(`[${r.topic || ""}#${seqString(r.seq)}] ${r.fromTask || ""}: ${r.body || ""}`);
  }
  return lines.join("\n");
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
