import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { endedMs, pruneOrder, pruneOffered, olderThan, pruneSummary } from "./prune_model.js";

const DAY = 86400_000;
const NOW = 100 * DAY;
const T = (id, o = {}) => ({ id: id.padEnd(32, "0"), status: "Succeeded", repoPath: "/w/a", prompt: "", endedAt: (NOW - DAY) * 1e6, ...o });

test("only finished tasks are offered, oldest end first", () => {
  const tasks = [
    T("aa", { endedAt: (NOW - 2 * DAY) * 1e6 }), T("bb", { status: "Running", endedAt: 0 }),
    T("cc", { endedAt: (NOW - 9 * DAY) * 1e6, status: "Failed" }), T("dd", { status: "Detached" }),
  ];
  const offered = pruneOrder(tasks).filter(pruneOffered);
  assert.deepEqual(offered.map((t) => t.id.slice(0, 2)), ["cc", "aa"]);
  assert.equal(pruneOrder(tasks).length, 4, "the rest stay listed (a pick the picker must still find)");
  assert.deepEqual(pruneOrder(undefined), []);
});

test("olderThan selects finished tasks by days, never one with no end time", () => {
  const tasks = [T("aa", { endedAt: (NOW - 10 * DAY) * 1e6 }), T("bb"), T("cc", { endedAt: 0 }),
    T("dd", { status: "Running", endedAt: (NOW - 10 * DAY) * 1e6 })];
  assert.deepEqual(olderThan(tasks, 7, NOW), ["aa".padEnd(32, "0")]);
  assert.deepEqual(olderThan(tasks, 0.5, NOW).length, 2);
});

test("endedMs reads nanoseconds", () => {
  assert.equal(endedMs({ endedAt: 5_000_000 }), 5);
  assert.equal(endedMs({ endedAt: 0 }), 0);
  assert.equal(endedMs(undefined), 0);
});

test("the confirm text says the count and that it can be undone", () => {
  assert.match(pruneSummary(3), /3 件/);
  assert.match(pruneSummary(3), /復元/);
});
