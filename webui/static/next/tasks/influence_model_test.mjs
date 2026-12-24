// node --test webui/static/next/tasks/influence_model_test.mjs
import { test } from "node:test";
import assert from "node:assert/strict";
import { linkText, sideRows, recenter, goBack } from "./influence_model.js";

const link = (caps, via, condition = "") => ({ caps, via, condition });

test("a link says its capabilities, why, and the condition", () => {
  assert.equal(linkText(link("board_peer", "id")), "board_peer (id 指定)");
  assert.equal(linkText(link("forward_local", "parent", "ports:80")), "forward_local (親→子) 条件: ports:80");
  assert.equal(linkText(link("cancel", "later")), "cancel (later)");
});

test("a task is open; a finished group and the see-only card fold, and a key keeps them open", () => {
  const side = { count: 3, seeOnly: ["s"], groups: [
    { links: [link("cancel", "id")], ids: ["a"] },
    { links: [link("resume", "parent")], ids: ["b", "c"] },
  ] };
  const rows = sideRows("on", side, {});
  assert.deepEqual(rows.map((r) => [r.kind, r.ids, r.open]), [["task", ["a"], true], ["finished", ["b", "c"], false], ["see", ["s"], false]]);
  assert.deepEqual(sideRows("on", side, { [rows[1].key]: true }).map((r) => r.open), [true, true, false]);
  assert.notEqual(sideRows("by", side, {})[1].key, rows[1].key, "the two sides fold apart");
});

test("the middle moves and comes back; picking the middle itself does nothing", () => {
  const a = { taskId: "a", trail: [] };
  const b = recenter(a, "b");
  assert.deepEqual(b, { taskId: "b", trail: ["a"] });
  assert.equal(recenter(b, "b"), b);
  assert.deepEqual(goBack(b), a);
  assert.equal(goBack(a), a);
});
