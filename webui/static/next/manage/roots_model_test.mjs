// node --test webui/static/next/manage/roots_model_test.mjs
import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { rootRows, removeQuestion, addSwitches, changedSwitches, maxTasksError, DATA_ROUTES } from "./roots_model.js";

const r = {
  id: "aa000000000000000000000000000000", hostname: "gate",
  rootModes: [
    { path: "/srv/repo", worktree: true, inject: true, known: true },
    { path: "/srv/data", worktree: false, inject: true, known: true },
    { path: "/srv/old", worktree: false, inject: false, known: false },
  ],
};
const task = (id, repoPath, status, assignedTo) => ({ id, repoPath, status, assignedTo: assignedTo || r.id });
const tasks = [
  task("01", "/srv/repo", "Running"),
  task("02", "/srv/repo", "Succeeded"),
  task("03", "/srv/data", "Running", "bb000000000000000000000000000000"),
];

test("rows carry both switches and the live tasks of that root on that runner", () => {
  const rows = rootRows(r, tasks);
  assert.deepEqual(rows.map((x) => x.text), ["worktree=on inject=on", "worktree=off inject=on", "modes not reported"]);
  assert.deepEqual(rows.map((x) => x.live), [1, 0, 0]);
  assert.deepEqual(rootRows({ id: r.id }, tasks), []);
});

test("removing says how many live tasks go on", () => {
  const q = removeQuestion("gate", rootRows(r, tasks)[0]);
  assert.match(q, /\/srv\/repo from gate/);
  assert.match(q, /1 live task\(s\) there go on/);
});

test("a new root's inject follows worktree until it is chosen", () => {
  let s = { worktree: true, inject: true, injectSet: false };
  s = addSwitches(s, "worktree", false);
  assert.equal(s.inject, false);
  s = addSwitches(s, "inject", true);
  s = addSwitches(s, "worktree", true);
  s = addSwitches(s, "worktree", false);
  assert.deepEqual([s.worktree, s.inject], [false, true]);
});

test("a change sends only the switch that was changed", () => {
  const was = { worktree: true, inject: true };
  assert.deepEqual(changedSwitches(was, { worktree: false, inject: true }), { worktree: "off", inject: "" });
  assert.deepEqual(changedSwitches(was, was), { worktree: "", inject: "" });
});

test("max tasks takes 1-8192 only", () => {
  for (const ok of ["1", " 8 ", "8192"]) assert.equal(maxTasksError(ok), "");
  for (const bad of ["", "0", "8193", "-1", "1.5", "1e2", "x"]) assert.notEqual(maxTasksError(bad), "", bad);
});

test("the routes offered are the words a roots file takes, and say what each refuses", () => {
  const go = readFileSync(new URL("../../../../runner/protocol/data_routes.go", import.meta.url), "utf8");
  const words = [...go.matchAll(/case DataRoutes\w+:\s*return "([\w-]+)"/g)].map((m) => m[1]);
  assert.equal(words.length, 3);
  assert.deepEqual(DATA_ROUTES.map((o) => o.value), words);
  for (const o of DATA_ROUTES) assert.ok(o.label.startsWith(`${o.value}: `), o.label);
});
