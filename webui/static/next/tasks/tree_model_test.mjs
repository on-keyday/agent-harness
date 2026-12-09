// node --test webui/static/next/tasks/tree_model_test.mjs
import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { markOf, outlineRows, reachBanner, reachSelection, whatIfLines } from "./tree_model.js";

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
