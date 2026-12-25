// The authority (caps, scope, per-capability overrides, delegation bound,
// spawn limits) as plain data, and its serialization to the flag grammar the
// bridge parses. No DOM, no Preact: node --test drives it (caps_model_test.mjs).
//
// Every operation on a capability mask goes through capHas / capOr / capXor
// (task_models.js): a mask is a Number exact to 2^53, and JavaScript's bit
// operators truncate to 32 bits (architecture spec §8 item 7).
//
// The --scope grammar itself is Go's (cli.ScopeSpec through harness.scopeSpec):
// functions here build scopeSpec's ARGUMENT, and a caller that holds the bridge
// passes `scopeSpec` in. The browser holds no copy of the grammar.
import { capHas, capOr, capXor, conditionKindForCaps, conditionEditRefusal, conditionForOverride } from "../kernel/classic.js";

// The purpose presets (IA §17.3, U11 = A, DECIDED operator 2026-12-09; the
// bits in each are the IA spec's proposal, meant to be edited later; the fifth,
// runner, operator 2026-12-21). A preset only picks caps bits: scope and
// scope-for stay their own controls (§17.2).
export const PRESETS = [
  // No board_observe: it reads other tasks' direct messages, which is not
  // "only looking" at this task. A holder that needs it is granted it by hand.
  { key: "view", label: "見るだけ", caps: ["exec_view", "file_read", "transcript_read"] },
  { key: "work", label: "作業する(ファイル + 実行)", caps: ["file_read", "file_write", "exec_run", "exec_view"] },
  { key: "children", label: "子を管理する", caps: ["spawn", "resume", "cancel"] },
  // A watcher files what it finds, which is issue_edit (it also reads). A
  // grant that only reads issues is issue_view, a chip of its own; this preset
  // was chosen when issue_edit was the narrowest bit that read, and it is the
  // IA spec's to change.
  { key: "issue", label: "issue を見張る", caps: ["issue_edit"] },
  // The runner half of renting a runner for one of its own tasks: enroll the
  // runner's key bound to the task, add the dial record (docs/operations.md,
  // "runner_admin is scoped by the record's key"). Under the default subtree
  // scope both bits reach only keys bound to its own tasks. Whether the task
  // is created or resumed is 子を管理する's, picked beside it. No runner_view:
  // a rental waits on `runner dial ls`, not `ls`.
  { key: "runner", label: "runner を用意する", caps: ["runner_enroll", "runner_admin"] },
];

// allMaskOf: every grantable capability of defs ([{name, bit}], harness.capList).
export function allMaskOf(defs) {
  return (defs || []).reduce((m, c) => capOr(m, c.bit), 0);
}

// capsLabelOf: a mask as the --caps value: "all", "none", or the names in
// capList order (the old page's capsLabelFor, main.js:5893-5898).
export function capsLabelOf(defs, mask) {
  const all = allMaskOf(defs);
  if (mask === all && (defs || []).length) return "all";
  if (!mask) return "none";
  return defs.filter((c) => capHas(mask, c.bit)).map((c) => c.name).join(",");
}

// groupCaps: items under their capability's group (Go's verb.CapGroup, on
// harness.capList), as [{group, items}]: groups in the order defs first name
// them, items in the order given. nameOf gives an item's capability name.
export function groupCaps(defs, items, nameOf = (x) => x.name) {
  const groupOf = new Map((defs || []).map((c) => [c.name, c.group]));
  const by = new Map([...groupOf.values()].map((g) => [g, []]));
  for (const it of items || []) {
    const g = groupOf.get(nameOf(it)) || "その他"; // never drop an item for want of a group
    if (!by.has(g)) by.set(g, []);
    by.get(g).push(it);
  }
  return [...by].filter(([, list]) => list.length).map(([group, list]) => ({ group, items: list }));
}

// maskOfNames: the mask of the named capabilities (unknown names ignored).
export function maskOfNames(defs, names) {
  const want = new Set(names || []);
  return (defs || []).filter((c) => want.has(c.name)).reduce((m, c) => capOr(m, c.bit), 0);
}

// presetHeld: every bit of the preset is in the mask.
export function presetHeld(defs, mask, preset) {
  const p = maskOfNames(defs, preset.caps);
  return p !== 0 && capHas(mask, p);
}

// togglePreset: with the preset fully held, its bits leave the mask; otherwise
// they all join it.
export function togglePreset(defs, mask, preset) {
  if (presetHeld(defs, mask, preset)) {
    let m = mask;
    for (const c of defs) if (preset.caps.includes(c.name) && capHas(m, c.bit)) m = capXor(m, c.bit);
    return m;
  }
  return capOr(mask, maskOfNames(defs, preset.caps));
}

// toggleBit flips one capability.
export function toggleBit(mask, bit) { return capXor(mask, bit); }

// withoutNames: mask minus the named capabilities (a credential never holds
// credential_issue / schedule_edit, main.js:1635-1639).
export function withoutNames(defs, mask, names) {
  let m = mask;
  for (const c of defs || []) if ((names || []).includes(c.name) && capHas(m, c.bit)) m = capXor(m, c.bit);
  return m;
}

// ---- scope ------------------------------------------------------------------

// A scope state: base "subtree" | "none" | "global", excludeSelf, the
// visibility rank visBase ("" = unstated, follows the base — the default, a
// value of its own), the action ids and the see-only ids.
export function newScope() {
  return { base: "subtree", excludeSelf: false, visBase: "", ids: [], visIds: [] };
}

export function scopeOf({ base, excludeSelf, visBase, ids, visIds } = {}) {
  return {
    base: ["subtree", "none", "global"].includes(base) ? base : "subtree",
    excludeSelf: !!excludeSelf,
    visBase: visBase || "",
    ids: [...(ids || [])],
    visIds: [...(visIds || [])],
  };
}

// scopeArgs: harness.scopeSpec's argument for a state, or null for the spawn
// default ("--scope not named"): sessionMode collapses plain subtree to it
// (main.js:6281-6292). The action ids die at global (`global+ids:` does not
// parse); the see-only ids do not (main.js:6284-6287).
export function scopeArgs(st, sessionMode = false) {
  const s = scopeOf(st);
  const ids = s.base === "global" ? [] : [...s.ids].sort();
  const visIds = [...s.visIds].sort();
  if (sessionMode && s.base === "subtree" && !s.excludeSelf && !ids.length && !s.visBase && !visIds.length) return null;
  return { base: s.base, excludeSelf: s.excludeSelf, ids, visBase: s.visBase, visIds };
}

// scopeText: the spec string, "" for the spawn default.
export function scopeText(st, scopeSpec, sessionMode = false) {
  const a = scopeArgs(st, sessionMode);
  return a === null ? "" : scopeSpec(a);
}

// ---- per-capability overrides (--scope-for) and grant conditions -------------

// An override row: {caps (mask), base, excludeSelf, ids, cond}. A new row
// starts at `none` with self kept, so it narrows from the moment it exists
// (fails closed while the operator picks; main.js:6249-6262).
export function newOverride() {
  return { caps: 0, base: "none", excludeSelf: false, ids: [], cond: "" };
}

export function overrideCapNames(defs, row) {
  return (defs || []).filter((c) => capHas(row.caps, c.bit)).map((c) => c.name);
}

// overrideSpecs: the rows as `CAPS=SCOPE` strings, a row with no capability
// skipped. base x excludeSelf is spelled subtree / descendants / none /
// none-self / global / global-self, with ids: / +ids: (main.js:5989-6008).
export function overrideSpecs(defs, rows) {
  const out = [];
  for (const r of rows || []) {
    if (!r.caps) continue;
    let base = r.base;
    if (r.excludeSelf) base = r.base === "subtree" ? "descendants" : r.base + "-self";
    let scope = base;
    const ids = r.base === "global" ? [] : [...(r.ids || [])].sort();
    if (ids.length) scope = (r.base === "none" && !r.excludeSelf) ? "ids:" + ids.join(",") : base + "+ids:" + ids.join(",");
    out.push(capsLabelOf(defs, r.caps) + "=" + scope);
  }
  return out;
}

// grantConditionSpecs: each row's condition as `CAPS=to:…` / `CAPS=runners:…` / `CAPS=actions:…`.
export function grantConditionSpecs(defs, rows) {
  const out = [];
  for (const r of rows || []) {
    if (!r.caps || !r.cond || !String(r.cond).trim()) continue;
    out.push(capsLabelOf(defs, r.caps) + "=" + String(r.cond).trim());
  }
  return out;
}

// parseOverride: a stored `CAPS=SCOPE` back into a row, its condition found in
// grantSpecs by the override's own capability text (main.js:6031-6054, 6648-6656).
export function parseOverride(defs, spec, grantSpecs) {
  const eq = spec.indexOf("=");
  if (eq < 0) return null;
  const caps = maskOfNames(defs, spec.slice(0, eq).split(",").map((x) => x.trim()));
  const rest = spec.slice(eq + 1).trim();
  const ids = [];
  let base = rest;
  const i = rest.indexOf("ids:");
  if (i >= 0) {
    base = rest.slice(0, i).replace(/\+$/, "").trim() || "none";
    for (const id of rest.slice(i + 4).split(",")) { const t = id.trim(); if (t) ids.push(t); }
  }
  let excludeSelf = false;
  if (base === "descendants") { base = "subtree"; excludeSelf = true; }
  else if (base.endsWith("-self")) { base = base.slice(0, -5); excludeSelf = true; }
  if (!["subtree", "none", "global"].includes(base)) base = "subtree";
  return { caps, base, excludeSelf, ids, cond: conditionForOverride(spec.slice(0, eq), grantSpecs) };
}

// conditionKindOf: "to" | "runners" | "shown" | "actions" | "agents" | "stores" | "" — which condition the row may take.
export function conditionKindOf(defs, row) {
  return conditionKindForCaps(overrideCapNames(defs, row));
}

// isSpawnRow: an override of spawn alone. It names no task: it only carries its
// condition, so it is written spawn=none and its base and ids are not edited.
export function isSpawnRow(defs, row) {
  const n = overrideCapNames(defs, row);
  return n.length === 1 && n[0] === "spawn";
}

// capsEditRefusal: why the row may not take the mask caps, "" when it may: its
// condition would be lost and the grant would widen (conditionEditRefusal).
export function capsEditRefusal(defs, row, caps) {
  return conditionEditRefusal(overrideCapNames(defs, row), overrideCapNames(defs, { caps }), row.cond);
}

// normalOverride: a row as edited, with what it cannot hold dropped: the
// condition of a row emptied of capabilities, and a spawn row's base and ids. A
// condition is never dropped from a row that still grants something.
export function normalOverride(defs, row) {
  const next = { ...row };
  if (!next.caps) next.cond = "";
  if (isSpawnRow(defs, next)) Object.assign(next, { base: "none", excludeSelf: false, ids: [] });
  return next;
}

// notWithSpawn: the mask row index cannot take because spawn stands alone in
// its override: spawn beside another bit, any other bit beside spawn.
export function notWithSpawn(defs, row) {
  const spawn = maskOfNames(defs, ["spawn"]);
  if (!spawn || !row.caps) return 0;
  if (!capHas(row.caps, spawn)) return spawn;
  return isSpawnRow(defs, row) ? capXor(allMaskOf(defs), spawn) : 0;
}

// claimedByOthers: the mask every OTHER row holds; a chip claimed elsewhere is
// disabled, since the server refuses overlapping overrides (main.js:6056-6062).
export function claimedByOthers(rows, index) {
  return (rows || []).reduce((m, r, i) => (i === index ? m : capOr(m, r.caps)), 0);
}

// overrideLimits: what row index's chips may not take, for chipBlock and
// allChips. spawnAlone: spawn and the other bits exclude each other here, also
// while the row is empty and either may still be picked.
export function overrideLimits(defs, rows, index) {
  return { claimed: claimedByOthers(rows, index), alone: notWithSpawn(defs, rows[index]), spawnAlone: true };
}

// chipBlock: why a chip cannot be picked under limits ("claimed" | "alone"),
// "" when it can. A disabled chip and [all] both read it.
export function chipBlock(limits, bit) {
  if (!limits) return "";
  if (capHas(limits.claimed, bit)) return "claimed";
  return capHas(limits.alone, bit) ? "alone" : "";
}

// allChips: the mask [all] gives: every chip that can be picked, without spawn
// where it could not stand beside the others.
export function allChips(defs, limits) {
  const free = (defs || []).filter((c) => !chipBlock(limits, c.bit));
  const others = free.filter((c) => c.name !== "spawn");
  return allMaskOf(limits && limits.spawnAlone && others.length ? others : free);
}

// ---- the whole authority ---------------------------------------------------

// An authority: what a spawn (or a schedule, a decision) requests.
export function newAuthority() {
  return {
    caps: 0, // default-deny: nothing on until the operator picks (main.js:5958)
    scope: newScope(),
    overrides: [],
    deleg: { caps: 0, scope: newScope() },
    limits: { depth: "", max: "" }, // "" = unbounded
  };
}

// authorityFlags: the authority in the flags' spellings, as composeForm() and
// sessionReq read the panel (main.js:5856-5863): caps label, scope ("" = the
// spawn default), scope-for, grant conditions, delegation, limits.
export function authorityFlags(defs, a, scopeSpec) {
  return {
    caps: capsLabelOf(defs, a.caps),
    capsMask: a.caps,
    scope: scopeText(a.scope, scopeSpec, true),
    scopeFor: overrideSpecs(defs, a.overrides),
    grantConditions: grantConditionSpecs(defs, a.overrides),
    delegateCaps: capsLabelOf(defs, a.deleg.caps),
    delegateCapsMask: a.deleg.caps,
    delegateScope: scopeText(a.deleg.scope, scopeSpec, false),
    spawnDepth: a.limits.depth,
    maxDescendants: a.limits.max,
  };
}

// applyParsedDefaults: a parsed `caps set-defaults` (harness.parseAuthority)
// over an authority. Only the fields present change: an omitted --caps leaves
// the chips alone — "I did not say" is not "I said none" (main.js:6365-6400).
export function applyParsedDefaults(a, d) {
  const next = { ...a, scope: { ...a.scope }, deleg: { ...a.deleg }, limits: { ...a.limits } };
  if (typeof d.caps === "number") next.caps = d.caps;
  if (typeof d.scopeBase === "string") {
    next.scope = scopeOf({ base: d.scopeBase, excludeSelf: d.scopeExcludeSelf, visBase: d.scopeVisBase, ids: d.scopeIds, visIds: d.scopeVisIds });
  }
  if (typeof d.delegateCaps === "number") next.deleg.caps = d.delegateCaps;
  if (typeof d.delegateScopeBase === "string") {
    next.deleg.scope = scopeOf({ base: d.delegateScopeBase, excludeSelf: d.delegateScopeExcludeSelf, visBase: d.delegateScopeVisBase, ids: d.delegateScopeIds, visIds: d.delegateScopeVisIds });
  }
  if (typeof d.spawnDepth === "string") next.limits.depth = d.spawnDepth === "unbounded" ? "" : d.spawnDepth;
  if (typeof d.maxDescendants === "string") next.limits.max = d.maxDescendants === "unbounded" ? "" : d.maxDescendants;
  return next;
}

// authoritySummary: the closed block's one line (composeAuthoritySummary's words).
export function authoritySummary(defs, a, scopeSpec) {
  const f = authorityFlags(defs, a, scopeSpec);
  let line = `caps: ${f.caps} · scope: ${f.scope || "subtree"}`;
  if (f.scopeFor.length) line += "  +scope-for " + f.scopeFor.join(" ");
  if (f.grantConditions.length) line += "  +grant-condition " + f.grantConditions.join(" ");
  return line;
}
