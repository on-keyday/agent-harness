// node --test webui/static/next/tasks/list_model_test.mjs
import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  filterTasks, searchTerms, chipCounts, groupsFrom, pinGroups, rowModel, rowText, filteredText,
  activityBadge, heldFor, historyNote,
} from "./list_model.js";

const T = (id, o = {}) => ({ id: id.padEnd(32, "0"), status: "Running", kind: "Interactive", repoPath: "/w/repo", outputIdleMs: -1, ...o });

test("A1: the chips split live from finished; needs takes Go's group", () => {
  const ts = [T("a"), T("b", { status: "Failed" }), T("c", { status: "Held" }), T("d", { status: "Succeeded" })];
  const needs = new Set([ts[0].id]);
  assert.deepEqual(filterTasks(ts, { chip: "active" }).map((t) => t.status), ["Running", "Held"]);
  assert.deepEqual(filterTasks(ts, { chip: "finished" }).map((t) => t.status), ["Failed", "Succeeded"]);
  assert.equal(filterTasks(ts, { chip: "all" }).length, 4);
  assert.deepEqual(filterTasks(ts, { chip: "needs", needsIds: needs }).map((t) => t.id), [ts[0].id]);
  assert.deepEqual(chipCounts(ts, needs), { needs: 1, active: 2, finished: 2, all: 4 });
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

test("B4: busy under 3s, idle with the age, nothing without live output", () => {
  assert.equal(activityBadge(-1), null);
  assert.equal(activityBadge(2999), "busy");
  assert.equal(activityBadge(12000), "idle:12s");
  assert.equal(activityBadge(180000), "idle:3m");
});

test("B1-B8: the row's three lines, name before repo, held_for and err only when present", () => {
  const now = 1_000_000;
  const r = rowModel(T("abcdef12", { name: "fix", agentProfile: "claude", skillsInjected: true, origin: "cli", kindLabel: "interactive", outputIdleMs: 500, progressAt: "5", progress: "テスト中", progressAgeMs: 120000 }), now);
  assert.equal(r.title, "fix");
  assert.equal(r.agent, "claude+skills");
  assert.equal(r.activity, "busy");
  assert.deepEqual([r.line2, r.line2Kind, r.age], ["テスト中", "progress", "2m ago"]);
  assert.deepEqual([r.id8, r.kind, r.origin, r.heldFor, r.err], ["abcdef12", "interactive", "cli", "", ""]);
  const held = rowModel(T("x", { holdDeadline: (now + 30000) * 1e6, errorMsg: "boom" }), now);
  assert.equal(held.heldFor, "30s");
  assert.equal(held.err, "boom");
  assert.equal(held.title, "repo", "no name: the repo's last element");
  assert.equal(heldFor({}, now), "");
  const cleared = rowModel(T("y", { progressAt: "9", progress: "" }), now);
  assert.deepEqual([cleared.line2, cleared.line2Kind], ["(cleared)", "cleared"]);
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
