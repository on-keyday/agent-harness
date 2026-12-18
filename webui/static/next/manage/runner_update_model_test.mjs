// node --test webui/static/next/manage/runner_update_model_test.mjs
import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { updateQuestion } from "./runner_update_model.js";

// runner update from the runner card (runner-update spec §7): one confirmation
// that names the runner that runs it and lists every task of the machine (the
// runners of the target's key) that ends.

const runners = [
  { id: "aa000000000000000000000000000000", hostname: "lab", key: "07", updaterHost: "gmk" },
  { id: "ab000000000000000000000000000000", hostname: "lab", key: "07", updaterHost: "gmk" },
  { id: "ac000000000000000000000000000000", hostname: "gmk", key: "08", updaterHost: "" },
  // reached through a runner of key 07: its tasks end with that machine's runners
  { id: "ad000000000000000000000000000000", hostname: "guest", key: "09", updaterHost: "", linkVia: "ab000000000000000000000000000000" },
];
const tasks = [
  { id: "cd000000000000000000000000000000", assignedTo: "ab000000000000000000000000000000", status: "Running" },
  { id: "ee000000000000000000000000000000", assignedTo: "ac000000000000000000000000000000", status: "Running" },
  { id: "dd000000000000000000000000000000", assignedTo: "ad000000000000000000000000000000", status: "Running" },
];

test("the question lists the machine's tasks and names the updater", () => {
  const q = updateQuestion(runners[0], runners, tasks);
  assert.equal(q.updater, "gmk");
  assert.match(q.message, /gmk/);
  assert.match(q.message, /cd000000/);
  assert.match(q.message, /dd000000/);
  assert.doesNotMatch(q.message, /ee000000/);
});

test("no task: the question says so", () => {
  const q = updateQuestion(runners[0], runners, []);
  assert.match(q.message, /No task runs on its machine/);
});

test("no updater: no question, the server is asked and answers why", () => {
  const q = updateQuestion(runners[2], runners, tasks);
  assert.equal(q.updater, "");
  assert.equal(q.message, "");
});
