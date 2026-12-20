// node --test webui/static/next/manage/host_log_model_test.mjs
import { test } from "node:test";
import assert from "node:assert/strict";
import { logView, withOlder, olderState } from "./host_log_model.js";

test("an older read is prepended and moves the view's start", () => {
  let v = logView({ header: "h", text: "c\nd\n", startOffset: 200, oldest: false });
  assert.deepEqual(olderState(v), { enabled: true, label: "⇡ 前を読む (64 KiB)", note: "表示の先頭: byte 200" });
  v = withOlder(v, 200, { text: "a\nb\n", startOffset: 100, oldest: false });
  assert.equal(v.text, "a\nb\nc\nd\n");
  assert.equal(v.start, 100);
  assert.equal(v.header, "h");
  v = withOlder(v, 100, { text: "0\n", startOffset: 0, oldest: true });
  assert.equal(v.text, "0\na\nb\nc\nd\n");
  assert.deepEqual(olderState(v), { enabled: false, label: "⇡ 前を読む", note: "ログの先頭です" });
});

test("an answer for a view that moved on is dropped", () => {
  const v = logView({ text: "x\n", startOffset: 50 });
  assert.equal(withOlder(v, 80, { text: "stale\n", startOffset: 10 }), v);
  assert.equal(withOlder(null, 80, { text: "stale\n" }), null);
});

test("a ring that dropped what lies before says so, not 'start of the log'", () => {
  const v = logView({ text: "x\n", startOffset: 900, oldest: true });
  const s = olderState(v);
  assert.equal(s.enabled, false);
  assert.match(s.note, /byte 900 より前は残っていません/);
});
