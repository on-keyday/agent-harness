// node --test webui/static/next/manage/maint_model_test.mjs
import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { maintChoices } from "./maint_model.js";

// Maintenance operations from a card (maintenance-operations spec §4.7): the
// machine's operations, each with the one confirmation a restarting one asks
// (listing the tasks that end) and none for one that does not restart.

const ops = [{ name: "update", restarts: true }, { name: "helpers", restarts: false }];
const runners = [
  { id: "aa000000000000000000000000000000", hostname: "lab", key: "07", maint: { text: "update,helpers@gmk", ops, records: [] } },
  { id: "ab000000000000000000000000000000", hostname: "lab", key: "07", maint: { text: "update,helpers@gmk", ops, records: [] } },
  { id: "ac000000000000000000000000000000", hostname: "gmk", key: "08", maint: null },
  // reached through a runner of key 07: its tasks end with that machine's runners
  { id: "ad000000000000000000000000000000", hostname: "guest", key: "09", maint: null, linkVia: "ab000000000000000000000000000000" },
];
const tasks = [
  { id: "cd000000000000000000000000000000", assignedTo: "ab000000000000000000000000000000", status: "Running" },
  { id: "ee000000000000000000000000000000", assignedTo: "ac000000000000000000000000000000", status: "Running" },
  { id: "dd000000000000000000000000000000", assignedTo: "ad000000000000000000000000000000", status: "Running" },
];

test("a runner machine: only the restarting operation asks, listing its machine's tasks", () => {
  const c = maintChoices({ runner: runners[0] }, runners, tasks);
  assert.equal(c.ops.length, 2);
  assert.equal(c.ops[0].name, "update");
  assert.match(c.ops[0].question, /cd000000/);
  assert.match(c.ops[0].question, /dd000000/);
  assert.doesNotMatch(c.ops[0].question, /ee000000/);
  assert.match(c.ops[0].question, /gmk/);
  assert.equal(c.ops[1].question, null);
});

test("the server: a restarting operation lists every live task", () => {
  const c = maintChoices({ server: { text: "update", ops: [{ name: "update", restarts: true }], records: [] } }, runners, tasks);
  for (const id of ["cd000000", "ee000000", "dd000000"]) assert.match(c.ops[0].question, new RegExp(id));
  assert.match(c.ops[0].question, /server/);
});

// The operation is sent forced after this one question, so a task the session
// may not see, or one behind several relays, must be in it.
test("tasks the list does not hold are counted, over any number of relays", () => {
  const far = [...runners.map((r) => (r.id.startsWith("ab") ? { ...r, tasks: 3 } : r)),
    { id: "ae000000000000000000000000000000", hostname: "far", key: "0a", maint: null, tasks: 1, linkVia: "ad000000000000000000000000000000" }];
  assert.match(maintChoices({ runner: far[0] }, far, tasks).ops[0].question, /These tasks end: cd000000 dd000000 and 3 task\(s\) you may not see$/);
  const unseen = maintChoices({ runner: far[0] }, far, []).ops[0].question;
  assert.match(unseen, /These tasks end: 4 task\(s\) you may not see$/);
  assert.match(maintChoices({ runner: runners[0] }, runners, []).ops[0].question, /No task runs there/);
});

test("nothing offered: no operation, and the reason", () => {
  const none = maintChoices({ runner: runners[2] }, runners, tasks);
  assert.deepEqual(none.ops, []);
  assert.match(none.reason, /none offered/);
  const broken = maintChoices({ server: { text: "none", ops: [], records: [], error: "maintenance.json: unexpected EOF" } }, runners, tasks);
  assert.deepEqual(broken.ops, []);
  assert.match(broken.reason, /unexpected EOF/);
});
