import "../kernel/testing/classic_env.mjs";
import test from "node:test";
import assert from "node:assert/strict";
import { ageLabel, firstLine, restoreRows, emptyTone } from "./restore_model.js";

test("ageLabel picks the unit", () => {
  const now = 10_000_000;
  assert.equal(ageLabel(now - 5_000, now), "5 秒前");
  assert.equal(ageLabel(now - 3 * 60_000, now), "3 分前");
  assert.equal(ageLabel(now - 2 * 3600_000, now), "2 時間前");
  assert.equal(ageLabel(now - 3 * 86400_000, now), "3 日前");
  assert.equal(ageLabel(now + 9_000, now), "0 秒前"); // a clock ahead never prints a negative age
});

test("firstLine takes the first non-empty line and cuts a long one", () => {
  assert.equal(firstLine("\n\n  hello \nsecond"), "hello");
  assert.equal(firstLine("x".repeat(100), 10), `${"x".repeat(10)}…`);
  assert.equal(firstLine(undefined), "");
});

test("restoreRows keeps Go's order and labels repos apart by the paths known", () => {
  const rows = restoreRows([
    { taskId: "a".repeat(32), prunedAtMs: 1000, createdAtMs: 0, repo: "/home/u/workspace", prompt: "do it\nmore" },
    { taskId: "b".repeat(32), prunedAtMs: 2000, createdAtMs: 0, repo: "C:/workspace", prompt: "" },
  ], 61_000, ["/home/u/workspace", "C:/workspace"]);
  assert.deepEqual(rows.map((r) => r.id8), ["aaaaaaaa", "bbbbbbbb"]);
  assert.notEqual(rows[0].repo, rows[1].repo);
  assert.equal(rows[0].prompt, "do it");
  assert.equal(rows[0].pruned, "1 分前");
});

test("restoreRows narrows by the search text: every term hits the id, repo or prompt", () => {
  const raw = [
    { taskId: "a".repeat(32), prunedAtMs: 0, createdAtMs: 0, repo: "/w/harness", prompt: "fix LOGIN" },
    { taskId: "b".repeat(32), prunedAtMs: 0, createdAtMs: 0, repo: "/w/docs", prompt: "login page" },
  ];
  const ids = (text) => restoreRows(raw, 0, [], text).map((r) => r.id8);
  assert.deepEqual(ids(""), ["aaaaaaaa", "bbbbbbbb"]);
  assert.deepEqual(ids("login"), ["aaaaaaaa", "bbbbbbbb"]);
  assert.deepEqual(ids("login harness"), ["aaaaaaaa"]);
  assert.deepEqual(ids("bbbb"), ["bbbbbbbb"]);
  assert.deepEqual(ids("nothing"), []);
});

test("restoreRows of nothing", () => {
  assert.deepEqual(restoreRows(undefined, 0, []), []);
});

test("an empty list that was measured is information, an unmeasured one a warning", () => {
  assert.equal(emptyTone("ok"), "info");
  for (const s of ["no_data_dir", "missing", "unreadable"]) assert.equal(emptyTone(s), "warn");
});
