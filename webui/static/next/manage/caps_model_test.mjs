// node --test webui/static/next/manage/caps_model_test.mjs
import "../kernel/testing/classic_env.mjs";
import { goSource } from "../kernel/testing/source.mjs";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  PRESETS, capsLabelOf, maskOfNames, presetHeld, togglePreset, toggleBit, withoutNames,
  scopeArgs, overrideSpecs, grantConditionSpecs, parseOverride, claimedByOthers,
  newAuthority, authorityFlags, applyParsedDefaults, newOverride, conditionKindOf, capsEditRefusal, allMaskOf, groupCaps,
  isSpawnRow, normalOverride, notWithSpawn, overrideLimits, chipBlock, allChips,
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

test("the view-only preset does not carry board_observe", () => {
  assert.ok(!PRESETS.find((p) => p.key === "view").caps.includes("board_observe"));
});

// maskOfNames drops a name the catalog does not have, so a misspelled preset
// would silently grant fewer bits. The names are read from the Capability enum
// in message.bgn, never restated here.
test("every preset names only capabilities the catalog has", () => {
  const bgn = goSource("runner/protocol/message.bgn");
  const body = bgn.slice(bgn.indexOf("\nenum Capability:"), bgn.indexOf("\nenum ScopeBase:"));
  const names = new Set([...body.matchAll(/^\s+[a-z_]+\s*=\s*0x[0-9a-f]+,\s*"([a-z_]+)"/gm)].map((m) => m[1]));
  assert.ok(names.has("runner_admin") && names.has("spawn"), "the enum was found");
  for (const p of PRESETS) for (const c of p.caps) assert.ok(names.has(c), `${p.key}: ${c} is not a capability`);
});

test("the runner preset holds the runner bits only; 子を管理する adds what creates or resumes the task", () => {
  assert.deepEqual([...PRESETS.find((p) => p.key === "runner").caps].sort(), ["runner_admin", "runner_enroll"]);
  const both = PRESETS.filter((p) => p.key === "runner" || p.key === "children").flatMap((p) => p.caps);
  assert.equal(new Set(both).size, both.length, "the two presets share no bit, so either toggles off without taking the other's");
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
  assert.equal(conditionKindOf(defs, r), "to");
});

test("a capability edit never loses a row's condition", () => {
  const m = (...n) => maskOfNames(defs, n);
  const row = parseOverride(defs, "forward_local=subtree", ["forward_local=to:db:5432"]);
  assert.match(capsEditRefusal(defs, row, m("forward_local", "file_read")), /to:db:5432.*先に条件を外す/);
  assert.match(capsEditRefusal(defs, row, allChips(defs, overrideLimits(defs, [row], 0))), /先に条件を外す/, "[all] on the row");
  assert.equal(capsEditRefusal(defs, row, m("forward_local", "forward_remote")), "", "a bit of the same kind");
  assert.equal(capsEditRefusal(defs, row, 0), "", "[none] on the row");
  assert.equal(capsEditRefusal(defs, { ...row, cond: "" }, m("forward_local", "file_read")), "", "no condition");
  // Behind the refusal: the row keeps the condition, which the parser refuses.
  assert.equal(normalOverride(defs, { ...row, caps: m("forward_local", "file_read") }).cond, "to:db:5432");
  assert.equal(normalOverride(defs, { ...row, caps: 0 }).cond, "");
});

test("claimedByOthers is every other row's caps", () => {
  const rows = [{ caps: 1 }, { caps: 2 ** 35 }, { caps: 4 }];
  assert.equal(claimedByOthers(rows, 1), 5);
});

test("[all] on an override row takes only the chips that can be picked", () => {
  const m = (...n) => maskOfNames(defs, n);
  const all = (rows, i, d = defs) => allChips(d, overrideLimits(d, rows, i));
  const less = (mask, ...n) => withoutNames(defs, mask, n);
  const every = allMaskOf(defs);
  const claimed = [{ caps: m("file_read", "issue_edit") }, { caps: m("cancel") }];
  assert.equal(all(claimed, 1), less(every, "file_read", "issue_edit", "spawn"), "not another row's, past bit 31 too");
  assert.equal(all([{ caps: 0 }], 0), less(every, "spawn"), "an empty row: spawn cannot stand beside the rest");
  assert.equal(all([{ caps: m("spawn") }], 0), m("spawn"), "a spawn row stays spawn");
  assert.equal(all([{ caps: m("spawn") }, { caps: 0 }], 1), less(every, "spawn"), "spawn claimed by another row");
  assert.equal(all([{ caps: less(every, "spawn") }, { caps: 0 }], 1), m("spawn"), "only spawn is left");
  assert.equal(all([{ caps: every }, { caps: 0 }], 1), 0, "nothing is left");
  // What [all] gives never holds a chip the row then disables.
  for (const [rows, i] of [[claimed, 1], [[{ caps: 0 }], 0], [[{ caps: m("spawn") }], 0]]) {
    const next = rows.map((r, j) => (j === i ? { caps: all(rows, i) } : r));
    const limits = overrideLimits(defs, next, i);
    for (const c of defs) if (Math.floor(next[i].caps / c.bit) % 2) assert.equal(chipBlock(limits, c.bit), "", c.name);
  }
});

test("chipBlock names the reason; without limits [all] is every chip, spawn included", () => {
  const m = (...n) => maskOfNames(defs, n);
  const limits = overrideLimits(defs, [{ caps: m("file_read") }, { caps: m("cancel") }], 1);
  assert.deepEqual(["file_read", "spawn", "cancel", "resume"].map((n) => chipBlock(limits, m(n))), ["claimed", "alone", "", ""]);
  assert.equal(chipBlock(null, m("spawn")), "");
  assert.equal(allChips(defs, null), allMaskOf(defs));
});

// The wiring no model test reaches: the chips' [all] and an override row's limits.
test("CapsChips takes [all] from allChips, and an override row passes its limits", () => {
  const src = readFileSync(new URL("./authority.js", import.meta.url), "utf8");
  assert.match(src, /onChange\(allChips\(defs, limits\)\)\}>\[all\]/);
  assert.match(src, /<\$\{CapsChips\} mask=\$\{r\.caps\} limits=\$\{overrideLimits\(defs, rows, i\)\}/);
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

test("groupCaps: groups in catalog order, items in the order given, nothing dropped", () => {
  const d = [{ name: "a", group: "G1" }, { name: "b", group: "G2" }, { name: "c", group: "G1" }];
  assert.deepEqual(groupCaps(d, d).map((g) => [g.group, g.items.map((x) => x.name)]), [["G1", ["a", "c"]], ["G2", ["b"]]]);
  const rows = [{ cap: "c" }, { cap: "zz" }, { cap: "a" }];
  assert.deepEqual(groupCaps(d, rows, (r) => r.cap).map((g) => [g.group, g.items.map((x) => x.cap)]), [["G1", ["c", "a"]], ["その他", ["zz"]]]);
  assert.deepEqual(groupCaps(d, null), []);
});

test("an override of spawn stands alone, on base none with no ids", () => {
  const spawn = maskOfNames(defs, ["spawn"]), resume = maskOfNames(defs, ["resume"]);
  assert.ok(isSpawnRow(defs, { caps: spawn }) && !isSpawnRow(defs, { caps: spawn + resume }) && !isSpawnRow(defs, { caps: resume }));
  const row = { caps: spawn, base: "global", excludeSelf: true, ids: ["a"], cond: "agents:bash" };
  const n = normalOverride(defs, row);
  assert.deepEqual([n.base, n.excludeSelf, n.ids, n.cond], ["none", false, [], "agents:bash"]);
  // The control: another bit keeps its scope, and the condition, which is never
  // dropped from a row that still grants something (capsEditRefusal).
  const c = normalOverride(defs, { ...row, caps: maskOfNames(defs, ["cancel"]) });
  assert.deepEqual([c.base, c.excludeSelf, c.ids, c.cond], ["global", true, ["a"], "agents:bash"]);
  assert.equal(notWithSpawn(defs, { caps: resume }), spawn, "spawn cannot join another bit");
  assert.equal(notWithSpawn(defs, { caps: 0 }), 0, "an empty row takes any bit");
  assert.equal(capsLabelOf(defs, notWithSpawn(defs, { caps: spawn })).split(",").includes("spawn"), false);
  assert.equal(notWithSpawn(defs, { caps: spawn }), defs.reduce((m, d) => m + d.bit, 0) - spawn, "nothing joins spawn");
});
