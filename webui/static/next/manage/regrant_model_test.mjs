// node --test webui/static/next/manage/regrant_model_test.mjs
// Architecture spec §8 item 9: the re-grant writes back everything it opened.
import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { limitsNowLine, regrantSeed, regrantRequest, regrantResultLine, regrantScheduleOpening, whatIfRequest, setParentLine } from "./regrant_model.js";
import { maskOfNames } from "./caps_model.js";

const defs = ["spawn", "file_read", "exec_run", "forward_local"].map((name, i) => ({ name, bit: 2 ** i }));
defs.push({ name: "issue_edit", bit: 2 ** 35 });
// A stand-in for cli.ScopeSpec: any injective spelling will do for equality.
const scopeSpec = (a) => `${a.base}${a.excludeSelf ? "-self" : ""}|${a.ids.join(",")}|${a.visBase}|${a.visIds.join(",")}`;

const task = {
  id: "0123456789abcdef0123456789abcdef",
  capsBits: 2 ** 35 + 1,
  scopeBase: "global", scopeExcludeSelf: true, scopeVisBase: "subtree", scopeIds: [], scopeVisIds: ["v1"],
  scopeForSpecs: ["exec_run=none", "forward_local=ids:t1"],
  grantConditionSpecs: ["exec_run=actions:a1", "forward_local=ports:22"],
  delegateCapsBits: 2, delegateScopeBase: "none", delegateScopeIds: ["d1"],
  spawnDepth: { limited: true, value: 2 }, maxDescendants: { limited: false, value: 0 },
};

test("an untouched dialog sends the task's own authority back, overrides and conditions included", () => {
  const opened = regrantSeed(defs, task);
  const edited = regrantSeed(defs, task);
  const { req, delegChanged, limitMsgs } = regrantRequest(defs, task, opened, edited, {}, scopeSpec);
  assert.equal(req.caps, 2 ** 35 + 1, "bit 35 survives");
  assert.equal(req.scope, scopeSpec({ base: "global", excludeSelf: true, ids: [], visBase: "subtree", visIds: ["v1"] }));
  assert.deepEqual(req.scopeFor, ["exec_run=none", "forward_local=ids:t1"]);
  assert.deepEqual(req.grantConditions, ["exec_run=actions:a1", "forward_local=ports:22"]);
  assert.equal(delegChanged, false);
  assert.ok(!("delegateCaps" in req) && !("delegateScope" in req), "the bound is not written when unchanged");
  assert.ok(!("spawnDepth" in req) && !("maxDescendants" in req), "the limits are not written when unchanged");
  assert.deepEqual(limitMsgs, []);
  assert.equal(req.cascade, false);
  assert.equal(req.keepConns, false);
});

test("removing an override row is what removes it (nothing else does)", () => {
  const opened = regrantSeed(defs, task);
  const edited = { ...regrantSeed(defs, task) };
  edited.overrides = edited.overrides.slice(1);
  const { req } = regrantRequest(defs, task, opened, edited, {}, scopeSpec);
  assert.deepEqual(req.scopeFor, ["forward_local=ids:t1"]);
  assert.deepEqual(req.grantConditions, ["forward_local=ports:22"]);
});

test("the bound and the limits join only when changed", () => {
  const opened = regrantSeed(defs, task);
  const edited = regrantSeed(defs, task);
  edited.deleg = { ...edited.deleg, caps: maskOfNames(defs, ["spawn", "file_read"]) };
  edited.limits = { depth: "", max: " 5 " };
  const r = regrantRequest(defs, task, opened, edited, { cascade: true }, scopeSpec);
  assert.equal(r.delegChanged, true);
  assert.equal(r.req.delegateCaps, 3);
  assert.equal(r.req.delegateScope, scopeSpec({ base: "none", excludeSelf: false, ids: ["d1"], visBase: "", visIds: [] }));
  assert.equal(r.req.spawnDepth, "unbounded", "cleared depth is sent as unbounded");
  assert.equal(r.req.maxDescendants, "5");
  assert.deepEqual(r.limitMsgs, ["spawn-depth=unbounded", "max-descendants=5"]);
  assert.equal(r.req.cascade, true);
});

test("what-if: caps set carries the bound only when changed; a spawn preview carries it always", () => {
  const opened = regrantSeed(defs, task);
  const set = whatIfRequest(defs, task, opened, regrantSeed(defs, task), { spawn: false, cascade: false }, scopeSpec);
  assert.equal(set.caps, "spawn,issue_edit");
  assert.ok(!("delegate-caps" in set));
  const spawn = whatIfRequest(defs, task, opened, regrantSeed(defs, task), { spawn: true }, scopeSpec);
  assert.equal(spawn.spawn, true);
  assert.equal(spawn["delegate-caps"], "file_read");
});

test("a task bound to a schedule: the dialog opens on also-schedule, and the choice is sent and said", () => {
  const bound = { ...task, scheduleId: "5c00000000000000000000000000000a" };
  assert.equal(regrantScheduleOpening(bound), "also");
  assert.equal(regrantScheduleOpening(task), "", "an unbound task has no choice to send");
  const opened = regrantSeed(defs, bound);
  // Untouched, the dialog sends what it opened on.
  const also = regrantRequest(defs, bound, opened, regrantSeed(defs, bound), { schedule: regrantScheduleOpening(bound) }, scopeSpec);
  assert.equal(also.req.alsoSchedule, true);
  assert.ok(!("taskOnly" in also.req));
  assert.match(regrantResultLine(defs, also, { affected: [bound.id], connsClosed: 0 }), /\(\+ the schedule's grant\)$/);
  const only = regrantRequest(defs, bound, opened, regrantSeed(defs, bound), { schedule: "task" }, scopeSpec);
  assert.equal(only.req.taskOnly, true);
  assert.ok(!("alsoSchedule" in only.req));
  const none = regrantRequest(defs, task, regrantSeed(defs, task), regrantSeed(defs, task), {}, scopeSpec);
  assert.ok(!("alsoSchedule" in none.req) && !("taskOnly" in none.req));
});

test("set-parent result lines", () => {
  assert.equal(setParentLine(task.id, false, { oldParent: "", newParent: "fedcba9876543210" }), "set-parent 01234567: parent=(root) → fedcba98");
  assert.equal(setParentLine(task.id, true, { newParent: "", swappedId: "aaaaaaaabbbb" }), "set-parent 01234567 --swap: 01234567 now under (root), aaaaaaaa now under 01234567");
});

test("limitsNowLine: current descendants and level, absent without a level", () => {
  const lv = { label: "1+", help: "h" };
  assert.equal(limitsNowLine({ descendants: 0 }, lv), "now: descendants 0, level 1+");
  assert.equal(limitsNowLine({ descendants: 3 }, null), "", "no level: no line, never level 0");
  assert.equal(limitsNowLine({}, lv), "", "no descendants count: no line");
});

test("a re-grant's line carries the warning, and what-if carries the conditions", () => {
  const r = regrantRequest(defs, task, regrantSeed(defs, task), regrantSeed(defs, task), {}, scopeSpec);
  const res = { affected: [task.id], connsClosed: 0 };
  assert.ok(!regrantResultLine(defs, r, res).includes("warn="));
  assert.match(regrantResultLine(defs, r, { ...res, warning: "warn=agents_unbound:resume" }), /^caps set \w{8}: warn=agents_unbound:resume  caps=/);
  const set = whatIfRequest(defs, task, regrantSeed(defs, task), regrantSeed(defs, task), { spawn: false, cascade: false }, scopeSpec);
  assert.deepEqual(set["grant-condition"], ["exec_run=actions:a1", "forward_local=ports:22"]);
});
