// node --test webui/static/next/manage/approve_scope_model_test.mjs
import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { claimedByTask, approveScopeProblem, approveScopeTokens, approveConditionKind } from "./approve_scope_model.js";

const DEFS = [
  { name: "exec_view", bit: 0x1000 },
  { name: "exec_cowrite", bit: 0x2000 },
  { name: "forward_local", bit: 0x10000 },
  { name: "exec_run", bit: 0x20 },
  { name: "runner_maint", bit: 0x100000000000 },
  { name: "spawn", bit: 0x1 },
];
const T = "a".repeat(32), B = "b".repeat(32), C = "c".repeat(32);
const plain = (v) => JSON.parse(JSON.stringify(v));

test("the whole scope sends the plain approval", () => {
  assert.deepEqual(plain(approveScopeTokens(DEFS, T, 0x2000, { range: "task", ids: [B] })), [T, "--caps", "exec_cowrite"]);
});

test("ids: sends one --scope-for on base none, the ids sorted", () => {
  assert.deepEqual(plain(approveScopeTokens(DEFS, T, 0x2000, { range: "ids", ids: [C, B] })),
    [T, "--caps", "exec_cowrite", "--scope-for", `exec_cowrite=ids:${B},${C}`]);
});

test("descendants, and a condition rides beside its override", () => {
  assert.deepEqual(plain(approveScopeTokens(DEFS, T, 0x10000, { range: "descendants", cond: " ports:8080 " })),
    [T, "--caps", "forward_local", "--scope-for", "forward_local=descendants", "--grant-condition", "forward_local=ports:8080"]);
  assert.equal(approveConditionKind(DEFS, 0x10000), "to");
  assert.equal(approveConditionKind(DEFS, 0x20), "actions");
  assert.equal(approveConditionKind(DEFS, 0x2000), "");
});

test("refused shapes cannot be sent: no ids, no bits, or only bits the task's own override holds", () => {
  const task = { scopeForSpecs: [`exec_cowrite=ids:${B}`] };
  const claimed = claimedByTask(DEFS, task);
  assert.equal(claimed, 0x2000);
  assert.notEqual(approveScopeProblem(DEFS, 0x2000, claimed, { range: "descendants" }), "");
  // positive controls: the whole scope is always sendable, another bit is free
  assert.equal(approveScopeProblem(DEFS, 0x2000, claimed, { range: "task" }), "");
  assert.equal(approveScopeProblem(DEFS, 0x1000, claimed, { range: "descendants" }), "");
  assert.notEqual(approveScopeProblem(DEFS, 0x1000, 0, { range: "ids", ids: [] }), "");
  assert.equal(approveScopeProblem(DEFS, 0x1000, 0, { range: "ids", ids: [B] }), "");
  // an empty mask would send `--caps none`, which approves every pending bit
  assert.notEqual(approveScopeProblem(DEFS, 0, 0, { range: "task" }), "");
  assert.equal(claimedByTask(DEFS, undefined), 0);
});

test("a bit the task already narrows stays out of the override and is approved on its scope", () => {
  const tokens = approveScopeTokens(DEFS, T, 0x3000, { range: "descendants" }, 0x2000);
  assert.deepEqual(plain(tokens), [T, "--caps", "exec_view,exec_cowrite", "--scope-for", "exec_view=descendants"]);
  assert.equal(approveScopeProblem(DEFS, 0x3000, 0x2000, { range: "descendants" }), "");
});

test("a runners: condition is sent with no task named: it reaches the machine by itself", () => {
  const bit = 0x100000000000;
  assert.equal(approveConditionKind(DEFS, bit), "runners");
  const choice = { range: "ids", ids: [], cond: `runners:${"ab".repeat(32)}:update` };
  assert.equal(approveScopeProblem(DEFS, bit, 0, choice), "");
  assert.deepEqual(plain(approveScopeTokens(DEFS, T, bit, choice)),
    [T, "--caps", "runner_maint", "--scope-for", "runner_maint=none", "--grant-condition", `runner_maint=${choice.cond}`]);
  assert.notEqual(approveScopeProblem(DEFS, bit, 0, { ...choice, cond: "" }), "");
});

test("a runners: condition on any runner alone names no machine: a task is still needed", () => {
  const maint = DEFS.find((c) => c.name === "runner_maint").bit;
  const problem = (cond) => approveScopeProblem(DEFS, maint, 0, { range: "ids", ids: [], cond });
  assert.notEqual(problem("runners:*:update"), "");
  assert.equal(problem(`runners:*:update,${"ab".repeat(32)}:update`), "");
});

test("a runner_view condition names the runners shown: sent with no task named", () => {
  const def = DEFS.find((c) => c.name === "runner_view");
  const defs = def ? DEFS : [...DEFS, { name: "runner_view", bit: 0x2000000000 }];
  const bit = defs.find((c) => c.name === "runner_view").bit;
  assert.equal(approveConditionKind(defs, bit), "shown");
  const choice = { range: "ids", ids: [], cond: `runners:${"ab".repeat(32)}` };
  assert.equal(approveScopeProblem(defs, bit, 0, choice), "");
  assert.deepEqual(plain(approveScopeTokens(defs, T, bit, choice)),
    [T, "--caps", "runner_view", "--scope-for", "runner_view=none", "--grant-condition", `runner_view=${choice.cond}`]);
  assert.notEqual(approveScopeProblem(defs, bit, 0, { ...choice, cond: "" }), "");
});

test("spawn is approved within a range only by its agents condition, alone", () => {
  assert.equal(approveConditionKind(DEFS, 0x1), "agents");
  assert.notEqual(approveScopeProblem(DEFS, 0x1, 0, { range: "descendants" }), "");
  assert.notEqual(approveScopeProblem(DEFS, 0x1, 0, { range: "ids", ids: [] }), "", "no agent chosen");
  assert.notEqual(approveScopeProblem(DEFS, 0x1001, 0, { range: "ids", ids: [B], cond: "agents:bash" }), "", "beside another bit");
  assert.equal(approveScopeProblem(DEFS, 0x1, 0, { range: "task" }), "");
  const choice = { range: "ids", ids: [], cond: "agents:bash" };
  assert.equal(approveScopeProblem(DEFS, 0x1, 0, choice), "");
  assert.deepEqual(plain(approveScopeTokens(DEFS, T, 0x1, choice)),
    [T, "--caps", "spawn", "--scope-for", "spawn=none", "--grant-condition", "spawn=agents:bash"]);
});
