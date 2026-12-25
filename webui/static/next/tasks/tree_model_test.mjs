// node --test webui/static/next/tasks/tree_model_test.mjs
import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  markOf, outlineRows, reachBanner, reachSelection, whatIfLines, treeDrawDeps, treeSource, saveTreeScroll, restoreTreeScroll,
  treeUsesSvg,
} from "./tree_model.js";
import { treeMemory } from "./state.js";

test("F1 / U4: the outline keeps the wasm's pre-order and depth", () => {
  const nodes = [{ id: "p", depth: 0 }, { id: "c", depth: 1, parent: "p" }, { id: "o", depth: 0, orphan: true }];
  const rows = outlineRows(nodes, [{ id: "p", status: "Running" }, { id: "c", status: "Failed" }]);
  assert.deepEqual(rows.map((r) => [r.id, r.depth, r.orphan, r.task ? r.task.status : null]),
    [["p", 0, false, "Running"], ["c", 1, false, "Failed"], ["o", 0, true, null]]);
});

test("F2: 権限で強調 marks holders through capHas, a bit above 31 included", () => {
  const bit = 2 ** 35; // issue_edit
  assert.equal(markOf("a", { capsBits: bit + 1 }, { markBit: bit }), "holds");
  assert.equal(markOf("a", { capsBits: 1 }, { markBit: bit }), "dim");
  assert.equal(markOf("a", { capsBits: 1 }, {}), "");
});

test("F3: reach marks act / see / dim, nothing on a global answer; the banner says the counts", () => {
  const reach = { act: ["a"], see: ["b"], actAll: false, seeAll: false, bits: [{ name: "spawn" }, { name: "view" }] };
  assert.equal(markOf("a", null, { reach, reachSel: "spawn" }), "act");
  assert.equal(markOf("b", null, { reach, reachSel: "spawn" }), "see");
  assert.equal(markOf("c", null, { reach, reachSel: "spawn" }), "dim");
  assert.equal(markOf("c", null, { reach: { ...reach, actAll: true }, reachSel: "spawn" }), "");
  assert.equal(reachBanner("0123456789", "spawn", reach), "caps reach 01234567 spawn: act 1  see +1");
  assert.deepEqual(reachSelection(reach, "gone"), { names: ["spawn", "view"], sel: "spawn" }, "a bit taken away falls back to the first");
});

test("F4: what-if marks the changed nodes and prints the diff", () => {
  assert.equal(markOf("a", null, { whatIf: new Set(["a"]) }), "changed");
  assert.deepEqual(whatIfLines({ diffs: [{ head: "a: caps", bits: [{ line: "+spawn" }] }] }), ["  a: caps", "      +spawn"]);
  assert.deepEqual(whatIfLines({ diffs: [] }), ["  nothing changes"]);
});

test("the wide tree's sideways scroll survives the remount a detail opening makes", () => {
  // ViewHost keys the view by route, so opening a node unmounts the tree's
  // host and mounts a new one at scrollLeft 0.
  const left = { scrollLeft: 0 };
  restoreTreeScroll(treeMemory, left);
  left.scrollLeft = 1500; // the operator scrolls sideways
  saveTreeScroll(treeMemory, left); // the host unmounts
  const fresh = { scrollLeft: 0 };
  restoreTreeScroll(treeMemory, fresh);
  assert.equal(fresh.scrollLeft, 1500);
  saveTreeScroll(treeMemory, null); // a host that never mounted keeps the memory
  assert.equal(treeMemory.left, 1500);
});

test("親のみ takes Go's parents tree, except under reach mode and a what-if", () => {
  const snap = { taskTree: ["all"], grantEdges: ["e"], parentTree: { taskTree: ["p"], grantEdges: [] } };
  const off = { parents: false, reach: null, whatIf: null };
  assert.deepEqual(treeSource(snap, off), { taskTree: ["all"], grantEdges: ["e"] });
  const on = { ...off, parents: true };
  assert.deepEqual(treeSource(snap, on), { taskTree: ["p"], grantEdges: [] });
  assert.deepEqual(treeSource(snap, { ...on, reach: { taskId: "a" } }).taskTree, ["all"]);
  assert.deepEqual(treeSource(snap, { ...on, whatIf: { result: { diffs: [] } } }).taskTree, ["all"]);
  assert.deepEqual(treeSource(snap, { ...on, whatIf: { result: { tree: ["w"], grantEdges: ["x"] } } }), { taskTree: ["w"], grantEdges: ["x"] });
});

test("the SVG redraws on a change of its inputs, not on every render", () => {
  const snap = { tasks: [] };
  const ui = { search: "", chip: "active", whatIf: null, reach: null, markBit: 0, focusId: "" };
  const same = (a, b) => a.length === b.length && a.every((x, i) => Object.is(x, b[i]));
  assert.ok(same(treeDrawDeps(snap, ui), treeDrawDeps(snap, { ...ui, search: "abc", chip: "all" })), "a search / chip change draws nothing new");
  assert.ok(!same(treeDrawDeps(snap, ui), treeDrawDeps({ tasks: [] }, ui)), "a new snapshot redraws");
  for (const patch of [{ markBit: 4 }, { focusId: "a" }, { reach: { taskId: "a" } }, { whatIf: { result: {} } }, { parents: true }]) {
    assert.ok(!same(treeDrawDeps(snap, ui), treeDrawDeps(snap, { ...ui, ...patch })), `${Object.keys(patch)[0]} redraws`);
  }
});

test("L5 as amended: wide is always the SVG; narrow is the outline unless 図で表示 is on", () => {
  assert.equal(treeUsesSvg(false, false), true);
  assert.equal(treeUsesSvg(false, true), true);
  assert.equal(treeUsesSvg(true, false), false);
  assert.equal(treeUsesSvg(true, true), true);
});

test("outlineRows keeps a target 親のみ hides apart from one no listing holds", () => {
  const [a, b] = outlineRows([{ id: "a", undrawn: 2, offscreen: 1 }, { id: "b" }], []);
  assert.deepEqual([a.undrawn, a.offscreen, b.undrawn, b.offscreen], [2, 1, 0, 0]);
});
