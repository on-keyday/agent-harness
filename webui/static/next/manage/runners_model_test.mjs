// node --test webui/static/next/manage/runners_model_test.mjs
import { test } from "node:test";
import assert from "node:assert/strict";
import { runnersInOrder, repoOptions, servesChoices } from "./runners_model.js";

test("runnersInOrder does not follow the snapshot's order, down to runners alike but for the id", () => {
  const rs = [{ id: "2", hostname: "b" }, { id: "1", hostname: "b" }, { id: "3", hostname: "a" }];
  for (const l of [rs, [...rs].reverse()]) assert.deepEqual(runnersInOrder(l).map((r) => r.id), ["3", "1", "2"]);
});

test("repoOptions: a repo one runner is Idle for is offered, whatever the others are", () => {
  const drained = { id: "1", hostname: "a", status: "Draining", roots: ["/r", "/only"] };
  const idle = { id: "2", hostname: "b", status: "Idle", roots: ["/r"] };
  for (const l of [[drained, idle], [idle, drained]]) {
    const o = Object.fromEntries(repoOptions(l).map((x) => [x.value, x]));
    assert.ok(!o["/r"].disabled && o["/r"].label.includes("[Idle]"), JSON.stringify(o));
    assert.ok(o["/only"].disabled && o["/only"].label.includes("[Draining]"), JSON.stringify(o));
  }
});

test("servesChoices: a word no listed user answers to keeps a checked row", () => {
  const a = "a".repeat(32), gone = "9".repeat(32);
  const tasks = [{ id: "b".repeat(32), isUser: true, name: "bob" }, { id: a, isUser: true, name: "alice" }, { id: "c".repeat(32), name: "x" }];
  const got = servesChoices(tasks, [a, gone]);
  assert.deepEqual(got.map((c) => [c.word, c.on]), [["operator", false], [a, true], ["b".repeat(32), false], [gone, true]]);
  assert.deepEqual(servesChoices([], ["operator"]).map((c) => [c.word, c.on]), [["operator", true]]);
});
