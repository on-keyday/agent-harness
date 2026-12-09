import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { endedMs, pruneRows, olderThan, pruneSummary } from "./prune_model.js";

const DAY = 86400_000;
const NOW = 100 * DAY;
const T = (id, o = {}) => ({ id: id.padEnd(32, "0"), status: "Succeeded", repoPath: "/w/a", prompt: "", endedAt: (NOW - DAY) * 1e6, ...o });

test("only finished tasks are offered, oldest end first", () => {
  const rows = pruneRows([
    T("aa", { endedAt: (NOW - 2 * DAY) * 1e6 }), T("bb", { status: "Running", endedAt: 0 }),
    T("cc", { endedAt: (NOW - 9 * DAY) * 1e6, status: "Failed" }), T("dd", { status: "Detached" }),
  ], "", NOW, ["/w/a"]);
  assert.deepEqual(rows.map((r) => r.id8), ["cc000000", "aa000000"]);
  assert.equal(rows[0].age, "9 日前");
});

test("the search narrows with the task list's rule", () => {
  const tasks = [T("aa", { prompt: "fix login" }), T("bb", { prompt: "docs", repoPath: "/w/b" })];
  assert.deepEqual(pruneRows(tasks, "login", NOW, []).map((r) => r.id8), ["aa000000"]);
  assert.deepEqual(pruneRows(tasks, "docs /w/b", NOW, []).map((r) => r.id8), ["bb000000"]);
});

test("olderThan selects by days, never a row with no end time", () => {
  const rows = pruneRows([T("aa", { endedAt: (NOW - 10 * DAY) * 1e6 }), T("bb"), T("cc", { endedAt: 0 })], "", NOW, []);
  assert.deepEqual(olderThan(rows, 7, NOW), ["aa".padEnd(32, "0")]);
  assert.deepEqual(olderThan(rows, 0.5, NOW).length, 2);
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
