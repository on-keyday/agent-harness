// `caps approve --scope-for` from the 権限 card's 範囲を指定して承認… dialog,
// as plain data: the bits the task's own overrides already narrow, what the
// dialog may send, and the verb's argument line (the bridge parses it with
// the verb table's grammar, so the browser holds no copy of it). node --test
// drives it (approve_scope_model_test.mjs).
//
// The three ranges (operator, 2026-12-20): the task's whole scope (no
// override: what ✓ 承認 does), ids picked from the task list (`ids:`, base
// none: those tasks and the task itself), or the task's descendants. The
// override is ADDED to the task's scope beside its own overrides; the server
// refuses one meeting those, so a bit they already narrow is left out of it
// and approved on the task's scope (as the TUI's approve picker does).
import { capHas, capOr } from "../kernel/classic.js";
import { capsLabelOf, overrideSpecs, parseOverride, conditionKindOf, overrideCapNames, isSpawnRow } from "./caps_model.js";

export const APPROVE_RANGES = [
  { key: "task", label: "task 全体(今の scope のまま)" },
  { key: "ids", label: "ids: — 選んだタスクと自分だけ" },
  { key: "descendants", label: "descendants — 子孫だけ" },
];

// claimedByTask: the mask the task's own overrides narrow (its scopeForSpecs).
export function claimedByTask(defs, task) {
  return ((task && task.scopeForSpecs) || [])
    .map((s) => parseOverride(defs, s, []))
    .filter((r) => r !== null)
    .reduce((m, r) => capOr(m, r.caps), 0);
}

// approvesSpawn: the range's override is spawn alone. It names no task: only its
// condition can narrow it.
export function approvesSpawn(defs, ranged) {
  return isSpawnRow(defs, { caps: ranged });
}

// approveConditionKind: "to" | "runners" | "shown" | "actions" | "agents" | "stores" | "" — the condition the
// approved bits may take (only with an override).
export function approveConditionKind(defs, mask) {
  return conditionKindOf(defs, { caps: mask });
}

// rangeMask: the bits the range's override carries — the approved ones
// the task's own overrides do not already narrow.
export function rangeMask(defs, mask, claimed) {
  return (defs || []).filter((c) => capHas(mask, c.bit) && !capHas(claimed, c.bit)).reduce((m, c) => capOr(m, c.bit), 0);
}

// namesRunner: whether a condition names a machine, which is reached (or, for
// runner_view, shown) without a task. The any-runner entry (*) reaches only what the range does.
function namesRunner(cond) {
  const s = String(cond || "").trim();
  return s.startsWith("runners:") && s.slice("runners:".length).split(",").some((p) => p && !p.startsWith("*:"));
}

// approveScopeProblem: why the choice cannot be sent, "" when it can. An
// empty mask is never sendable: `--caps none` would read as "every pending
// bit".
export function approveScopeProblem(defs, mask, claimed, choice) {
  if (!mask) return "承認する bit がない";
  if (choice.range === "task") return "";
  if (!rangeMask(defs, mask, claimed)) {
    return "task 自身の絞り込みがこの bit にある: 範囲は caps set で書き換える(task 全体なら承認できる)";
  }
  const ranged = rangeMask(defs, mask, claimed);
  if (approvesSpawn(defs, ranged)) {
    if (choice.range !== "ids") return "spawn はタスクを対象にしない: 「ids:」で agent の条件を付けるか、task 全体で承認する";
    return String(choice.cond || "").trim() ? "" : "起動できる agent を 1 つ以上選ぶ";
  }
  if (overrideCapNames(defs, { caps: ranged }).includes("spawn")) {
    return "spawn はほかの bit と一緒に範囲を指定できない: task 全体で承認するか、spawn だけを分けて承認する";
  }
  if (choice.range === "ids" && !(choice.ids || []).length && !namesRunner(choice.cond)) return "対象のタスクを 1 つ以上選ぶ";
  return "";
}

// approveScopeTokens: `caps approve`'s argument line for the choice — the
// task, --caps, and with a range other than the whole scope one --scope-for
// over rangeMask (and its --grant-condition when one was given).
export function approveScopeTokens(defs, task, mask, choice, claimed = 0) {
  const out = [task, "--caps", capsLabelOf(defs, mask)];
  const ranged = rangeMask(defs, mask, claimed);
  if (choice.range === "task" || !ranged) return out;
  const row = approvesSpawn(defs, ranged)
    ? { caps: ranged, base: "none", excludeSelf: false, ids: [] }
    : choice.range === "ids"
    ? { caps: ranged, base: "none", excludeSelf: false, ids: choice.ids || [] }
    : { caps: ranged, base: "subtree", excludeSelf: true, ids: [] };
  out.push("--scope-for", overrideSpecs(defs, [row])[0]);
  const cond = String(choice.cond || "").trim();
  if (cond) out.push("--grant-condition", `${capsLabelOf(defs, ranged)}=${cond}`);
  return out;
}
