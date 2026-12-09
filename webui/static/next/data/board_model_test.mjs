import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  seqString, boardMinSeq, boardOlderCursor,
  mergeTopicsAndSubscribers, formatChainExport, topicMessageText,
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

test("topicMessageText reads boardRead's payload, indenting JSON", () => {
  assert.equal(topicMessageText({ payload: "plain text" }), "plain text");
  assert.equal(topicMessageText({ payload: '{"a":1}' }), '{\n  "a": 1\n}');
  assert.equal(topicMessageText({ body: "chain field, not this one" }), "");
  assert.equal(topicMessageText(null), "");
});
