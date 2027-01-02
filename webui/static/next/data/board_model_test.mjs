import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  seqString, boardMinSeq, boardOlderCursor,
  mergeTopicsAndSubscribers, formatChainExport, chainExportFile, topicMessageText, chainSections, chainMeta, boardMsgMeta,
  contactsLabel, contactsTotal,
} from "./board_model.js";

test("64-bit seq decimal string round-trips without precision loss (architecture spec §8 item 5)", () => {
  const maxU64 = "18446744073709551615";
  const nearMax = "18446744073709551614";
  assert.equal(seqString(maxU64), maxU64);
  assert.equal(boardMinSeq([maxU64, nearMax]), nearMax);
  assert.equal(boardOlderCursor([maxU64, nearMax]), nearMax);
});

test("mergeTopicsAndSubscribers includes unpublished subscriber topics", () => {
  const merged = mergeTopicsAndSubscribers(
    [{ name: "chat.a", lastSeq: "18446744073709551615", lastPublishedAtMs: 200, msgCount: 3 }],
    // The bridge's own shape: patterns are objects with a name.
    [{ taskId: "t1", patterns: [{ name: "chat.a", shown: "0", pending: 0, joined: false }, { name: "chat.b", shown: "0", pending: 0, joined: false }, { name: "chat.*", shown: "0", pending: 0, joined: false }] }],
  );
  assert.deepEqual(merged.map((t) => [t.name, t.published, t.subCount]), [
    ["chat.a", true, 1],
    ["chat.b", false, 1],
  ]);
  assert.equal(merged[0].lastSeq, "18446744073709551615");
});

test("mergeTopicsAndSubscribers keeps a topic whose messages were all retracted", () => {
  const [t] = mergeTopicsAndSubscribers([{ name: "chat.a", lastSeq: "2", lastPublishedAtMs: 1, msgCount: 0, retractedCount: 2 }], []);
  assert.deepEqual([t.name, t.published, t.msgCount, t.retractedCount], ["chat.a", true, 0, 2]);
});

test("mergeTopicsAndSubscribers still takes a bare pattern string", () => {
  const merged = mergeTopicsAndSubscribers([], [{ taskId: "t1", patterns: ["chat.z"] }]);
  assert.deepEqual(merged.map((t) => [t.name, t.published, t.subCount]), [["chat.z", false, 1]]);
});

test("formatChainExport prefers server text and falls back to rows", () => {
  assert.equal(formatChainExport({ text: "exported" }), "exported");
  assert.equal(
    formatChainExport({ rows: [{ topic: "t", seq: "18446744073709551615", fromTask: "a", body: "hi" }] }),
    "[t#18446744073709551615] a: hi",
  );
});

test("chainExportFile gives the sheet as text, or the same answer as JSON", () => {
  const now = new Date("2027-01-02T03:04:05.678Z");
  const thread = {
    window: "w", text: "the sheet",
    conversations: [{ key: "a", header: "A" }],
    rows: [{ conversation: "a", topic: "t", seq: "18446744073709551615", body: "hi" }],
  };
  assert.deepEqual(chainExportFile(thread, "text", now), { name: "board-chains-20270102T030405Z.txt", text: "the sheet" });
  const j = chainExportFile(thread, "json", now);
  assert.equal(j.name, "board-chains-20270102T030405Z.json");
  assert.deepEqual(JSON.parse(j.text), { window: "w", conversations: thread.conversations, rows: thread.rows });
  assert.deepEqual(JSON.parse(chainExportFile(null, "json", now).text), { window: "", conversations: [], rows: [] });
});

test("topicMessageText reads boardRead's payload, indenting JSON", () => {
  assert.equal(topicMessageText({ payload: "plain text" }), "plain text");
  assert.equal(topicMessageText({ payload: '{"a":1}' }), '{\n  "a": 1\n}');
  assert.equal(topicMessageText({ body: "chain field, not this one" }), "");
  assert.equal(topicMessageText(null), "");
});

test("chainSections puts each conversation's rows under its header, in the bridge's order", () => {
  const thread = {
    conversations: [{ key: "a", header: "A header" }, { key: "b", header: "B header" }],
    rows: [
      { conversation: "a", seq: "1", topic: "t" },
      { conversation: "b", seq: "2", topic: "t" },
      { conversation: "a", seq: "3", topic: "t" },
    ],
  };
  const s = chainSections(thread);
  assert.deepEqual(s.map((x) => [x.key, x.header, x.rows.map((r) => r.seq)]), [["a", "A header", ["1", "3"]], ["b", "B header", ["2"]]]);
  assert.deepEqual(chainSections(null), []);
  // A row whose conversation the header list lacks is not dropped.
  assert.equal(chainSections({ conversations: [], rows: [{ conversation: "x", seq: "9" }] })[0].rows.length, 1);
});

test("chainMeta names reply links and keeps a 64-bit seq intact", () => {
  assert.equal(
    chainMeta({ seq: "18446744073709551615", inReplyTo: "0", topic: "chat.abcd1234", from: { senderParty: "task abcd1234" }, size: 5 }),
    "#18446744073709551615 topic=chat.abcd1234 from=task abcd1234 size=5");
  assert.match(chainMeta({ seq: "2", inReplyTo: "1", replyToTopic: "chat.x", topic: "t", from: { senderParty: "operator", agentProfile: "claude" }, size: 0 }),
    /^#2 re=1 reply-to=chat\.x topic=t from=operator agent=claude size=0$/);
});

test("boardMsgMeta: links, host, time and how many were handed it, zeros included", () => {
  assert.equal(
    boardMsgMeta({ inReplyTo: "18446744073709551615", replyToTopic: "chat.x", fromHostname: "h1", shownTo: 1, shownToTotal: 2 }, "12:00"),
    "re=18446744073709551615  reply-to=chat.x  host=h1  12:00  shown_to=1/2");
  assert.equal(boardMsgMeta({ inReplyTo: "0", shownTo: 0, shownToTotal: 0 }, "12:00"), "host=-  12:00  shown_to=0/0");
  assert.equal(boardMsgMeta({ fromHostname: "h1", shownTo: 0, shownToTotal: 0 }, "", { shown: false }), "host=h1"); // an archive's message
});

test("contactsLabel counts routes and says '-' for none, never hides the zero", () => {
  assert.equal(contactsLabel(["chat.abcd1234", "chat.operator"]), "contacts=2");
  assert.equal(contactsLabel([]), "contacts=-");
  assert.equal(contactsLabel(undefined), "contacts=-");
});

test("contactsTotal sums the routes over every subscriber row", () => {
  assert.equal(contactsTotal([{ contacts: ["a", "b"] }, { contacts: [] }, {}, { contacts: ["c"] }]), 3);
  assert.equal(contactsTotal([]), 0);
  assert.equal(contactsTotal(null), 0);
});
