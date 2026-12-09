// node --test webui/static/next/manage/caps_model_test.mjs
import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  PRESETS, capsLabelOf, maskOfNames, presetHeld, togglePreset, toggleBit, withoutNames,
  scopeArgs, filterChecklistTasks, overrideSpecs, grantConditionSpecs, parseOverride, claimedByOthers,
  newAuthority, authorityFlags, applyParsedDefaults, newOverride, conditionKindOf,
} from "./caps_model.js";

// The real catalog's shape: 37 capabilities, bit i = 2^i. issue_edit is 2^35
// (IA §17.4-3), well past JavaScript's 32-bit operators.
const NAMES = ["spawn", "resume", "cancel", "exec_view", "file_read", "file_write", "transcript_read", "exec_run",
  "board_observe", "forward_local", "forward_remote"];
const defs = [];
for (let i = 0; i < 37; i++) defs.push({ name: NAMES[i] || `cap${i}`, bit: 2 ** i });
defs[35].name = "issue_edit";
defs[36].name = "issue_decide";
const scopeSpec = (a) => JSON.stringify(a);

test("labels: all, none, and the names in catalog order", () => {
  const all = defs.reduce((m, c) => m + c.bit, 0);
  assert.equal(capsLabelOf(defs, all), "all");
  assert.equal(capsLabelOf(defs, 0), "none");
  assert.equal(capsLabelOf(defs, maskOfNames(defs, ["file_read", "spawn"])), "spawn,file_read");
});

test("IA §17.4-2: the 作業する preset is file_read,file_write,exec_view,exec_run in catalog order", () => {
  const work = PRESETS.find((p) => p.key === "work");
  assert.equal(capsLabelOf(defs, togglePreset(defs, 0, work)), "exec_view,file_read,file_write,exec_run");
});

test("IA §17.4-3: a preset with a bit past 2^32 keeps it (issue_edit = 2^35)", () => {
  const issue = PRESETS.find((p) => p.key === "issue");
  const m = togglePreset(defs, maskOfNames(defs, ["spawn"]), issue);
  assert.equal(m, 2 ** 35 + 1);
  assert.equal(capsLabelOf(defs, m), "spawn,issue_edit");
  assert.ok(presetHeld(defs, m, issue));
  assert.equal(togglePreset(defs, m, issue), 1, "toggling a held preset takes only its bits away");
});

test("a held preset is the whole preset; part of one is not held", () => {
  const view = PRESETS.find((p) => p.key === "view");
  assert.ok(!presetHeld(defs, maskOfNames(defs, ["exec_view"]), view));
  assert.ok(presetHeld(defs, maskOfNames(defs, view.caps), view));
});

test("toggleBit / withoutNames work past bit 31", () => {
  assert.equal(toggleBit(2 ** 36, 2 ** 36), 0);
  assert.equal(withoutNames(defs, 2 ** 36 + 2 ** 35 + 1, ["issue_decide"]), 2 ** 35 + 1);
});

test("scopeArgs: the spawn default collapses to null; global drops action ids but keeps see-only ids", () => {
  assert.equal(scopeArgs({ base: "subtree" }, true), null);
  assert.deepEqual(scopeArgs({ base: "subtree" }, false), { base: "subtree", excludeSelf: false, ids: [], visBase: "", visIds: [] });
  assert.deepEqual(scopeArgs({ base: "global", ids: ["b", "a"], visIds: ["d", "c"] }),
    { base: "global", excludeSelf: false, ids: [], visBase: "", visIds: ["c", "d"] });
  assert.notEqual(scopeArgs({ base: "subtree", visBase: "global" }, true), null, "a stated visibility is not the default");
});

test("overrides: the six base spellings, ids, and a row with no caps skipped", () => {
  const fr = maskOfNames(defs, ["file_read"]);
  const rows = [
    { caps: fr, base: "subtree", excludeSelf: true, ids: [], cond: "" },
    { caps: maskOfNames(defs, ["spawn"]), base: "none", excludeSelf: false, ids: ["b", "a"], cond: "" },
    { caps: maskOfNames(defs, ["cancel"]), base: "global", excludeSelf: true, ids: ["x"], cond: "" },
    { caps: maskOfNames(defs, ["resume"]), base: "subtree", excludeSelf: false, ids: ["c"], cond: "" },
    newOverride(),
  ];
  assert.deepEqual(overrideSpecs(defs, rows), ["file_read=descendants", "spawn=ids:a,b", "cancel=global-self", "resume=subtree+ids:c"]);
});

test("parseOverride inverts overrideSpecs and finds its grant condition", () => {
  for (const spec of ["file_read=descendants", "spawn=ids:a,b", "cancel=global-self", "resume=subtree+ids:c", "exec_run=none-self"]) {
    const r = parseOverride(defs, spec, []);
    assert.deepEqual(overrideSpecs(defs, [r]), [spec]);
  }
  const r = parseOverride(defs, "forward_local=none", ["forward_local=ports:8000-8100"]);
  assert.equal(r.cond, "ports:8000-8100");
  assert.deepEqual(grantConditionSpecs(defs, [r]), ["forward_local=ports:8000-8100"]);
  assert.equal(conditionKindOf(defs, r), "ports");
});

test("claimedByOthers is every other row's caps", () => {
  const rows = [{ caps: 1 }, { caps: 2 ** 35 }, { caps: 4 }];
  assert.equal(claimedByOthers(rows, 1), 5);
});

test("a fresh authority is default-deny and the spawn default scope", () => {
  const f = authorityFlags(defs, newAuthority(), scopeSpec);
  assert.equal(f.caps, "none");
  assert.equal(f.capsMask, 0);
  assert.equal(f.scope, "");
  assert.deepEqual(f.scopeFor, []);
  assert.equal(f.delegateCaps, "none");
});

test("caps set-defaults: only the fields present change", () => {
  const a = { ...newAuthority(), caps: 7 };
  const b = applyParsedDefaults(a, { spawnDepth: "3" });
  assert.equal(b.caps, 7, "an omitted --caps leaves the chips alone");
  assert.equal(b.limits.depth, "3");
  const c = applyParsedDefaults(b, { caps: 0, scopeBase: "global", scopeVisBase: "none", maxDescendants: "unbounded" });
  assert.equal(c.caps, 0);
  assert.equal(c.scope.base, "global");
  assert.equal(c.scope.visBase, "none");
  assert.equal(c.limits.max, "");
});

test("filterChecklistTasks: every term must hit; a checked task stays listed", () => {
  const T = (id, o = {}) => ({ id: id.padEnd(32, "0"), status: "Running", repoPath: "/w/alpha", prompt: "", ...o });
  const tasks = [T("aa", { prompt: "fix login" }), T("bb", { repoPath: "/w/beta", status: "Succeeded" }), T("cc", { name: "Login docs" })];
  const ids = (xs) => xs.map((t) => t.id.slice(0, 2));
  assert.deepEqual(ids(filterChecklistTasks(tasks, "", new Set())), ["aa", "bb", "cc"]);
  assert.deepEqual(ids(filterChecklistTasks(tasks, "  LOGIN ", new Set())), ["aa", "cc"]);
  assert.deepEqual(ids(filterChecklistTasks(tasks, "login alpha", new Set())), ["aa", "cc"]);
  assert.deepEqual(ids(filterChecklistTasks(tasks, "beta login", new Set())), []);
  assert.deepEqual(ids(filterChecklistTasks(tasks, "login", new Set([tasks[1].id]))), ["aa", "bb", "cc"]);
  assert.deepEqual(filterChecklistTasks(undefined, "x"), []);
});
