import "./testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { capsRequestSummary, capsRequestUnread, navBadge, hubCountText } from "./caps_requests.js";
import { createSnapshotPoll } from "./snapshot.js";

const row = (task, bit, state = "pending") => ({ task: task.padEnd(32, "0"), bit, state });

test("the summary counts the pending entries and lists each waiting task with its bits", () => {
  const s = capsRequestSummary({ pending: 3, rows: [row("aa", "file_read"), row("aa", "notify"), row("bb", "host_log")] });
  assert.equal(s.known, true);
  assert.equal(s.pending, 3);
  assert.deepEqual(s.tasks.map((t) => [t.short, t.bits.join(",")]), [["aa000000", "file_read,notify"], ["bb000000", "host_log"]]);
  const none = capsRequestSummary({ pending: 0, rows: [] });
  assert.deepEqual([none.pending, none.tasks.length], [0, 0]);
});

test("the badge rides on 権限, and on the narrow nav's hub that leads there; none at zero, ? unread", () => {
  const two = capsRequestSummary({ pending: 2, rows: [row("aa", "file_read"), row("aa", "notify")] });
  assert.equal(navBadge("perms", two, false), "2");
  assert.equal(navBadge("hub", two, true), "2");
  assert.equal(navBadge("hub", two, false), "", "the wide nav has 権限 itself");
  assert.equal(navBadge("tasks", two, true), "");
  assert.equal(navBadge("perms", capsRequestSummary({ pending: 0, rows: [] }), false), "");
  assert.equal(navBadge("perms", capsRequestUnread("boom"), false), "?");
  assert.equal(navBadge("perms", null, false), "", "nothing read yet: no badge");
  assert.equal(hubCountText(two), "承認待ち 2");
  assert.equal(hubCountText(capsRequestSummary({ pending: 0, rows: [] })), "承認待ち 0");
  assert.equal(hubCountText(capsRequestUnread("x")), "承認待ち ?");
});

function poll(capsRequestList) {
  let state = { allFinished: false, snap: null, capsReq: null };
  const bridge = { snapshot: async () => ({ tasks: [], runners: [] }), watch: async () => {}, capsRequestList };
  const write = (k, v) => { state = { ...state, [k]: v }; };
  const p = createSnapshotPoll({ bridge, connection: { registerOnConnected: () => {} }, onTaskEvent: () => {}, write, read: () => state });
  return { p, state: () => state };
}

test("each snapshot re-reads the caps-request list into capsReq; a failed read leaves the snapshot and marks it unread", async () => {
  const ok = poll(async (opts) => { assert.deepEqual(opts, {}); return { pending: 1, rows: [row("aa", "notify")] }; });
  await ok.p.refresh();
  assert.equal(ok.state().snap.seq, 1);
  assert.equal(ok.state().capsReq.pending, 1);
  const bad = poll(async () => { throw new Error("no such kind"); });
  await bad.p.refresh();
  assert.equal(bad.state().snap.seq, 1);
  assert.deepEqual([bad.state().capsReq.known, bad.state().capsReq.error], [false, "no such kind"]);
});
