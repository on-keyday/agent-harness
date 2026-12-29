// node --test webui/static/next/tasks/list_model_test.mjs
import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  filterTasks, parentCount, searchTerms, chipCounts, groupsFrom, pinGroups, rowText, filteredText, historyNote, userOptions,
} from "./list_model.js";
// The row itself is kit's (kit/task_row_model_test.mjs); ls --filtered prints it.
import { rowModel } from "../kit/task_row_model.js";

const T = (id, o = {}) => ({ id: id.padEnd(32, "0"), status: "Running", kind: "Interactive", repoPath: "/w/repo", outputIdleMs: -1, ...o });

test("親のみ admits what Go counted as a parent, ANDed with the chip", () => {
  const ts = [
    { id: "a", status: "Running", parentDescendants: 2 },
    { id: "b", status: "Running", parentDescendants: 0 },
    { id: "c", status: "Succeeded", parentDescendants: 1 },
  ];
  assert.deepEqual(filterTasks(ts, { chip: "all", parents: true }).map((t) => t.id), ["a", "c"]);
  assert.deepEqual(filterTasks(ts, { chip: "active", parents: true }).map((t) => t.id), ["a"]);
  assert.equal(filterTasks(ts, { chip: "all" }).length, 3);
  assert.equal(parentCount(ts), 2);
});

test("A1: the chips split live from finished; needs takes Go's group", () => {
  const ts = [T("a"), T("b", { status: "Failed" }), T("c", { status: "Held" }), T("d", { status: "Succeeded" })];
  const needs = new Set([ts[0].id]);
  assert.deepEqual(filterTasks(ts, { chip: "active" }).map((t) => t.status), ["Running", "Held"]);
  assert.deepEqual(filterTasks(ts, { chip: "finished" }).map((t) => t.status), ["Failed", "Succeeded"]);
  assert.equal(filterTasks(ts, { chip: "all" }).length, 4);
  assert.deepEqual(filterTasks(ts, { chip: "needs", needsIds: needs }).map((t) => t.id), [ts[0].id]);
  assert.deepEqual(chipCounts(ts, needs), { needs: 1, active: 2, finished: 2, all: 4, needsUnknown: false });
});

test("A2: terms AND across keys, and a task is found by its name, progress and title", () => {
  const ts = [
    T("a", { status: "Failed", repoPath: "/w/harness" }),
    T("b", { name: "fix-login" }),
    T("c", { progress: "テスト 3/5" }),
    T("d", { title: "vim README" }),
  ];
  assert.deepEqual(filterTasks(ts, { chip: "all", terms: searchTerms("failed harness") }).map((t) => t.id[0]), ["a"]);
  assert.deepEqual(filterTasks(ts, { chip: "all", terms: searchTerms("LOGIN") }).map((t) => t.id[0]), ["b"]);
  assert.deepEqual(filterTasks(ts, { chip: "all", terms: searchTerms("3/5") }).map((t) => t.id[0]), ["c"]);
  assert.deepEqual(filterTasks(ts, { chip: "all", terms: searchTerms("readme") }).map((t) => t.id[0]), ["d"]);
});

test("A3/A4: Go's groups are kept; an id Go did not name comes last; null keeps the order", () => {
  const ts = [T("a"), T("b"), T("c")];
  const g = groupsFrom([{ group: "working", ids: [ts[1].id] }, { group: "needs you", ids: [ts[0].id, "gone"] }], ts);
  assert.deepEqual(g, [{ label: "working", ids: [ts[1].id] }, { label: "needs you", ids: [ts[0].id] }, { label: "", ids: [ts[2].id] }]);
  assert.deepEqual(groupsFrom(null, ts), [{ label: "", ids: ts.map((t) => t.id) }]);
});

test("E2 / IA §4.3: pinned rows hold still; the bar counts what a re-sort would change", () => {
  const shown = [{ label: "working", ids: ["a", "b"] }, { label: "finished", ids: ["c"] }];
  // b moved to needs you, d is new, c was pruned.
  const fresh = [{ label: "needs you", ids: ["b"] }, { label: "working", ids: ["a", "d"] }];
  const p = pinGroups(shown, fresh, new Set(["a", "b", "d"]));
  assert.deepEqual(p.groups, [{ label: "working", ids: ["a", "b"] }], "the shown order is kept; only the pruned row goes");
  assert.equal(p.added, 1);
  assert.ok(p.moved >= 1);
  const same = pinGroups(fresh, fresh, new Set(["a", "b", "d"]));
  assert.deepEqual([same.moved, same.added], [0, 0], "nothing to re-sort when the orders agree");
  // A row that left the filter stays in place and counts as moved.
  const left = pinGroups([{ label: "", ids: ["a", "b"] }], [{ label: "", ids: ["a"] }], new Set(["a", "b"]));
  assert.deepEqual(left.groups, [{ label: "", ids: ["a", "b"] }]);
  assert.equal(left.moved, 1);
});

test("H3: ls --filtered prints the shown rows in order, (none) for none", () => {
  const rows = [rowModel(T("a1"), 0), rowModel(T("b2", { status: "Failed" }), 0)];
  const text = filteredText(rows);
  assert.equal(text.split("\n").length, 2);
  assert.ok(text.split("\n")[0].startsWith("Running"));
  assert.ok(text.includes("a1000000"));
  assert.equal(filteredText([]), "(none)");
  assert.ok(rowText(rows[1]).includes("Failed"));
});

test("A5: the history note says the bound, none left out included", () => {
  assert.deepEqual(historyNote(false, 0).button, "すべて表示");
  assert.match(historyNote(false, 0).text, /省いたものなし/);
  assert.match(historyNote(false, 7).text, /7 件/);
  assert.deepEqual(historyNote(true, 0).button, "新しい 100 件だけにする");
});

test("A1: needs you counts the pending caps requests too, and says when they are unread", async () => {
  const { chipLabelCount, capsRequestRows } = await import("./list_model.js");
  const ts = [T("a"), T("b")];
  const needs = new Set([ts[0].id]);
  const caps = { known: true, pending: 2, tasks: [{ task: ts[1].id, short: "b0000000", bits: ["file_read", "notify"] }, { task: "c".padEnd(32, "0"), short: "c0000000", bits: ["spawn"] }], error: "" };
  const c = chipCounts(ts, needs, caps);
  assert.equal(c.needs, 3);
  assert.equal(chipLabelCount("needs", c), "3");
  const unread = chipCounts(ts, needs, { known: false, pending: 0, tasks: [], error: "boom" });
  assert.equal(chipLabelCount("needs", unread), "1+?");
  assert.equal(chipLabelCount("active", unread), "2");
  assert.equal(chipCounts(ts, needs).needs, 1, "nothing read yet adds nothing");
  const rows = capsRequestRows(caps, new Map(ts.map((t) => [t.id, t])), (t) => `title-${t.id[0]}`);
  assert.deepEqual(rows.map((r) => [r.short, r.bits, r.title]), [["b0000000", "file_read,notify", "title-b"], ["c0000000", "spawn", ""]]);
  assert.deepEqual(capsRequestRows({ known: false, tasks: [] }, new Map(), () => ""), []);
});

test("the user filter: one owner's tasks, and no choices before anybody was added", () => {
  const alice = T("a1", { isUser: true, name: "alice", ownerId: "a1".padEnd(32, "0"), owner: "alice" });
  const hers = T("a2", { ownerId: alice.id, owner: "alice" });
  const ops = T("b1", {});
  const all = [alice, hers, ops];
  const ids = (user) => filterTasks(all, { chip: "all", user }).map((t) => t.id);
  assert.deepEqual(ids(alice.id), [alice.id, hers.id]);
  assert.deepEqual(ids("operator"), [ops.id]);
  assert.deepEqual(ids(""), all.map((t) => t.id));
  assert.deepEqual(filterTasks(all, { chip: "all", terms: ["alice"] }).map((t) => t.id), [alice.id, hers.id], "found by the owner's name");
  assert.deepEqual(userOptions([ops]), []);
  assert.deepEqual(userOptions(all).map((o) => o.value), ["", "operator", alice.id]);
  assert.deepEqual(userOptions(all, "f".repeat(32)).map((o) => o.value), ["", "operator", alice.id, "f".repeat(32)], "the picked one stays listed");
});
