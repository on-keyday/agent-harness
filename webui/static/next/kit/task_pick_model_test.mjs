// node --test webui/static/next/kit/task_pick_model_test.mjs
import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { pickModel, togglePick, addPicks, PICK_CHIPS } from "./task_pick_model.js";

const T = (id, o = {}) => ({ id: id.padEnd(32, "0"), status: "Running", repoPath: "/w/alpha", prompt: "", ...o });
const tasks = [
  T("aa", { prompt: "fix login" }),
  T("bb", { repoPath: "/w/beta", status: "Succeeded" }),
  T("cc", { name: "Login docs", status: "Queued" }),
  T("dd", { status: "Failed", prompt: "deploy" }),
];
const ids = (m) => m.rows.map((t) => t.id.slice(0, 2));

test("search: whitespace-separated terms, all must hit; an id by its prefix", () => {
  assert.deepEqual(ids(pickModel({ tasks, value: [] })), ["aa", "bb", "cc", "dd"]);
  assert.deepEqual(ids(pickModel({ tasks, value: [], text: "  LOGIN " })), ["aa", "cc"]);
  assert.deepEqual(ids(pickModel({ tasks, value: [], text: "login alpha" })), ["aa", "cc"]);
  assert.deepEqual(ids(pickModel({ tasks, value: [], text: "beta login" })), []);
  assert.deepEqual(ids(pickModel({ tasks, value: [], text: "dd00" })), ["dd"]);
  assert.equal(pickModel({ tasks, value: [], text: "x" }).narrowed, true);
  assert.equal(pickModel({ tasks, value: [] }).narrowed, false);
  assert.deepEqual(pickModel({ tasks: undefined, value: undefined }).rows, []);
});

test("chips: Active is every task not ended (Queued too), Finished the ended; counts ignore the search", () => {
  assert.deepEqual(PICK_CHIPS, ["all", "active", "finished"]);
  const a = pickModel({ tasks, value: [], chip: "active" });
  assert.deepEqual(ids(a), ["aa", "cc"]);
  assert.deepEqual(a.counts, { all: 4, active: 2, finished: 2 });
  assert.deepEqual(ids(pickModel({ tasks, value: [], chip: "finished" })), ["bb", "dd"]);
  assert.deepEqual(pickModel({ tasks, value: [], chip: "finished", text: "deploy" }).counts, { all: 4, active: 2, finished: 2 });
  assert.equal(pickModel({ tasks, value: [], chip: "active" }).narrowed, true);
});

test("a picked task stays listed whatever the search and the chip say", () => {
  const m = pickModel({ tasks, value: [tasks[1].id], text: "login", chip: "active" });
  assert.deepEqual(ids(m), ["aa", "bb", "cc"], "kept in the listing's order");
  assert.deepEqual(m.shownIds.map((x) => x.slice(0, 2)), ["aa", "bb", "cc"]);
});

test("a picked id the listing lacks is kept as unknown, sorted; the excluded one never", () => {
  const gone = "ff".padEnd(32, "0");
  const m = pickModel({ tasks, value: [gone, "ee".padEnd(32, "0"), tasks[0].id], exclude: tasks[0].id });
  assert.deepEqual(m.unknown, ["ee".padEnd(32, "0"), gone]);
  assert.ok(!ids(m).includes("aa"), "the excluded task is not offered, picked or not");
  assert.equal(m.counts.all, 3);
});

test("filter: only what the place offers is listed and counted; a pick outside it stays", () => {
  const finished = (t) => ["Succeeded", "Failed", "Cancelled"].includes(t.status);
  const m = pickModel({ tasks, value: [], filter: finished });
  assert.deepEqual(ids(m), ["bb", "dd"]);
  assert.deepEqual(m.counts, { all: 2, active: 0, finished: 2 });
  assert.deepEqual(ids(pickModel({ tasks, value: [tasks[0].id], filter: finished })), ["aa", "bb", "dd"]);
  assert.deepEqual(pickModel({ tasks, value: [tasks[0].id], filter: finished }).unknown, [], "listed, so not unknown");
});

test("togglePick / addPicks: radio replaces, check adds or removes; adds are each once", () => {
  assert.deepEqual(togglePick(["a"], "b", true, "radio"), ["b"]);
  assert.deepEqual(togglePick(["a"], "a", false, "radio"), []);
  assert.deepEqual(togglePick(["a"], "b", true, "check"), ["a", "b"]);
  assert.deepEqual(togglePick(["a", "b"], "a", false, "check"), ["b"]);
  assert.deepEqual(togglePick(undefined, "a", true, "check"), ["a"]);
  assert.deepEqual(addPicks(["a", "b"], ["b", "c", "c"]), ["a", "b", "c"]);
});
