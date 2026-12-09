import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { createFeed, entryOf, feedActions, watchMenu, watchResultLine, FEED_CAP } from "./notify_model.js";
import { gridIds, gridSetLine, gridCellLabel, fitFontSize, initialCrop, GRID_CAP } from "./pane_model.js";

const ev = (seq, o = {}) => JSON.stringify({ server_epoch: "1", seq, level: "info", title: "t", text: `x${seq}`, ...o });

test("a reconnect's replay adds only what was not shown", () => {
  const f = createFeed();
  assert.ok(f.admit(ev(1)));
  assert.ok(f.admit(ev(2)));
  assert.equal(f.admit(ev(1)), null);
  assert.equal(f.admit(ev(2)), null);
  assert.ok(f.admit(ev(3)));
  assert.deepEqual(f.entries().map((e) => e.body), ["t — x1", "t — x2", "t — x3"]);
});

test("no toast inside the grace window after 'connected'; the entry still lands", () => {
  const f = createFeed();
  f.connected(1000);
  assert.equal(f.admit(ev(1), 1500).toast, false);
  assert.equal(f.admit(ev(2), 2600).toast, true);
  assert.equal(f.entries().length, 2);
});

test("the feed keeps the newest FEED_CAP entries", () => {
  const f = createFeed();
  for (let i = 1; i <= FEED_CAP + 5; i++) f.admit(ev(i));
  assert.equal(f.entries().length, FEED_CAP);
  assert.equal(f.entries()[0].body, "t — x6");
});

test("an entry shows the source with the full task id, and no dangling separator", () => {
  const e = entryOf({ level: "warn", text: "only", origin: "worker", hostname: "h", task_id: "abc" }, 0);
  assert.equal(e.body, "only");
  assert.equal(e.src, "worker@h · abc");
  assert.equal(entryOf({}, 0).body, "(no body)");
});

test("feed actions follow the task's state at tap time", () => {
  const live = { kind: "Interactive", status: "Detached" };
  assert.deepEqual(feedActions(live).map((a) => a.act), ["preview", "reattach", "detail"]);
  assert.deepEqual(feedActions({ kind: "Stream", status: "Running" }).map((a) => a.act), ["chat", "detail"]);
  assert.deepEqual(feedActions({ kind: "Interactive", status: "Failed" }).map((a) => a.act), ["resume", "detail"]);
  assert.deepEqual(feedActions(null).map((a) => a.act), ["preview", "reattach", "resume"]);
});

test("the watch menu focuses the last pick and carries each bridge call", () => {
  const t = { id: "a".repeat(32), kind: "Interactive", status: "Detached", progressAt: "0" };
  const m = watchMenu(t, "lifecycle");
  assert.equal(m.focus, "lifecycle");
  assert.deepEqual(m.choices.map((c) => c.key).slice(0, 4), ["quiet", "lifecycle", "program", "any"]);
  assert.equal(m.choices[0].arm.fn, "awaitIdle");
  assert.equal(m.choices[0].arm.opts.sink, "notify");
  assert.equal(watchMenu({ ...t, status: "Failed" }, "").choices.length, 0);
  assert.equal(watchResultLine("awaitIdle", t.id, "quiet", { status: "armed", watcherId: 7 }), "await-idle aaaaaaaaaaaa (quiet): armed (watcher 7)");
});

test("grid: live sessions in the set, minus the excluded, deduplicated and capped at 9", () => {
  const ts = Array.from({ length: 12 }, (_, i) => ({ id: `t${i}` }));
  const r = gridIds([...ts, ts[0]], null, ["t1"]);
  assert.equal(r.ids.length, GRID_CAP);
  assert.equal(r.ids.includes("t1"), false);
  assert.equal(r.capped, true);
  assert.equal(gridIds(ts, new Set(["t2", "t3"]), []).ids.join(), "t2,t3");
  assert.equal(gridSetLine("all", 0, 4), "grid all: no live session in this set (4 task(s) in it)");
  assert.equal(gridSetLine("all", 11, 11), "grid all: 9 pane(s) (capped at 9)");
});

test("grid cell label and pane font fit", () => {
  assert.deepEqual(gridCellLabel("0123456789abcdef", { repoPath: "/a/b/repo" }), { text: "01234567 repo", title: "0123456789abcdef /a/b/repo" });
  assert.deepEqual(gridCellLabel("0123456789abcdef", undefined), { text: "01234567", title: "0123456789abcdef" });
  assert.equal(fitFontSize(8, 100, 400), 6.5);
  assert.equal(fitFontSize(8, 10, 4000), 13);
  assert.equal(initialCrop(true, null), true);
  assert.equal(initialCrop(true, false), false);
});
