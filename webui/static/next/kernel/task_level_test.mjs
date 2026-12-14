import { test } from "node:test";
import assert from "node:assert/strict";
import { levelView, LEVEL_HELP } from "./task_level.js";

test("level 0 is a root, shown as 0", () => {
  assert.equal(levelView({ level: 0, levelLowerBound: false }).label, "0");
});

test("a lower bound reads N+", () => {
  assert.equal(levelView({ level: 2, levelLowerBound: true }).label, "2+");
  assert.equal(levelView({ level: 2 }).label, "2");
});

test("no level on the task: no view, never 0", () => {
  assert.equal(levelView({}), null);
  assert.equal(levelView(null), null);
});

test("the help names the difference from spawn-depth", () => {
  assert.match(levelView({ level: 1 }).help, /spawn-depth/);
  assert.equal(levelView({ level: 1 }).help, LEVEL_HELP);
});
