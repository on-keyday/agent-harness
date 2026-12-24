// The re-grant (caps set on a live task) as plain data: what the dialog opens
// with, and the request it sends (architecture spec §8 item 9).
//
// The dialog opens SEEDED with every half the task holds, and applying sends
// what it shows. The per-capability overrides travel with the scope under one
// presence bit, so applying with no override rows CLEARS them: seeding the
// rows (with each one's grant condition) is what makes dropping one the
// operator's choice rather than a silent erase (main.js:6645-6656). The
// delegation bound and the spawn limits are sent only when changed: with
// --cascade, writing the bound clamps every descendant to it (main.js:6595-
// 6600, 6775-6787).
import { scopeOf, parseOverride, overrideSpecs, grantConditionSpecs, scopeText, capsLabelOf } from "./caps_model.js";

const mask = (v) => (typeof v === "number" ? v : 0);
const limitText = (l) => (l && l.limited ? String(l.value) : "");

// regrantSeed: the dialog's starting state, from a snapshot task row.
export function regrantSeed(defs, t) {
  return {
    caps: mask(t.capsBits),
    scope: scopeOf({ base: t.scopeBase, excludeSelf: t.scopeExcludeSelf, visBase: t.scopeVisBase, ids: t.scopeIds, visIds: t.scopeVisIds }),
    overrides: (t.scopeForSpecs || []).map((s) => parseOverride(defs, s, t.grantConditionSpecs)).filter((r) => r !== null),
    deleg: {
      caps: mask(t.delegateCapsBits),
      scope: scopeOf({ base: t.delegateScopeBase, excludeSelf: t.delegateScopeExcludeSelf, visBase: t.delegateScopeVisBase, ids: t.delegateScopeIds, visIds: t.delegateScopeVisIds }),
    },
    limits: { depth: limitText(t.spawnDepth), max: limitText(t.maxDescendants) },
  };
}

const delegKey = (d, scopeSpec) => `${d.caps} ${scopeText(d.scope, scopeSpec, false)}`;

// limitsNowLine: the read-only "now:" line beside the spawn limits: the task's
// current descendants (the snapshot's own count) and its level. "" when either
// is not known — a task outside the snapshot has no level, and zero would read
// as a root. level is kernel/task_level.js levelView's answer.
export function limitsNowLine(t, level) {
  if (!level || typeof t.descendants !== "number") return "";
  return `now: descendants ${t.descendants}, level ${level.label}`;
}

// regrantScheduleOpening: the schedule choice the dialog opens on — "also"
// (--also-schedule) for a task bound to a schedule, so the edit outlives its
// next firing; "" for a task bound to none. "task" (--task-only) is the
// operator's one click. The server refuses a bound task with neither, so the
// dialog never opens without one.
export function regrantScheduleOpening(task) {
  return task && task.scheduleId ? "also" : "";
}

// regrantRequest: harness.setCaps's argument. opened is regrantSeed's answer for
// the same task; edited is the dialog's state now; flags {cascade, keepConns,
// schedule}, schedule being "also" (--also-schedule), "task" (--task-only) or
// "" (the task is bound to none).
// The answer also carries what changed beyond caps and scope, for the result
// line (limitMsgs, delegChanged).
export function regrantRequest(defs, task, opened, edited, flags, scopeSpec) {
  const req = {
    taskId: task.id,
    caps: edited.caps,
    scope: scopeText(edited.scope, scopeSpec, false),
    scopeFor: overrideSpecs(defs, edited.overrides),
    grantConditions: grantConditionSpecs(defs, edited.overrides),
    cascade: !!(flags && flags.cascade),
    keepConns: !!(flags && flags.keepConns),
  };
  const schedule = (flags && flags.schedule) || "";
  if (schedule === "also") req.alsoSchedule = true;
  if (schedule === "task") req.taskOnly = true;
  const delegChanged = delegKey(edited.deleg, scopeSpec) !== delegKey(opened.deleg, scopeSpec);
  if (delegChanged) {
    req.delegateCaps = edited.deleg.caps;
    req.delegateScope = scopeText(edited.deleg.scope, scopeSpec, false);
  }
  const limitMsgs = [];
  for (const [k, key, flag] of [["depth", "spawnDepth", "spawn-depth"], ["max", "maxDescendants", "max-descendants"]]) {
    const now = String(edited.limits[k] || "").trim();
    if (now === opened.limits[k]) continue;
    req[key] = now || "unbounded";
    limitMsgs.push(`${flag}=${req[key]}`);
  }
  return { req, delegChanged, limitMsgs };
}

// regrantResultLine: the command output's line for an applied re-grant, naming
// the target and the change (main.js:6792-6804).
export function regrantResultLine(defs, r, res) {
  const { req } = r;
  // The warning comes first: a notice shows one line, cut at 200 characters.
  const warn = res && res.warning ? `${res.warning}  ` : "";
  let msg = `caps set ${req.taskId.slice(0, 8)}: ${warn}caps=${capsLabelOf(defs, req.caps)}  scope=${req.scope}`;
  if (r.delegChanged) msg += `  delegate=${capsLabelOf(defs, req.delegateCaps)} delegate-scope=${req.delegateScope}`;
  if (r.limitMsgs.length) msg += "  " + r.limitMsgs.join(" ");
  if (req.alsoSchedule) msg += "  (+ the schedule's grant)";
  if (req.taskOnly) msg += "  (task only: the schedule's next firing replaces it)";
  const extra = ((res && res.affected) || []).length - 1;
  if (extra > 0) msg += `  (+${extra} descendant(s) clamped)`;
  if (res && res.connsClosed > 0) msg += `, ${res.connsClosed} connection(s) closed`;
  return msg;
}

// whatIfRequest: the dialog's state as `caps what-if` flags (harness.whatIf).
// spawn previews a child the task would create: every half as shown, as a
// spawn carries them. Otherwise the bound joins only when changed, as 適用
// sends it (main.js:6724-6748).
export function whatIfRequest(defs, task, opened, edited, { spawn, cascade }, scopeSpec) {
  const req = {
    taskId: task.id,
    caps: capsLabelOf(defs, edited.caps),
    scope: scopeText(edited.scope, scopeSpec, false),
    "scope-for": overrideSpecs(defs, edited.overrides),
    "grant-condition": grantConditionSpecs(defs, edited.overrides),
  };
  const delegate = () => {
    req["delegate-caps"] = capsLabelOf(defs, edited.deleg.caps);
    req["delegate-scope"] = scopeText(edited.deleg.scope, scopeSpec, false);
  };
  if (spawn) {
    req.spawn = true;
    delegate();
  } else {
    req.cascade = !!cascade;
    if (delegKey(edited.deleg, scopeSpec) !== delegKey(opened.deleg, scopeSpec)) delegate();
  }
  return req;
}

// setParentLine: cli.SetParentMessage's words ("" from the bridge is the root).
export function setParentLine(taskId, swap, r) {
  const s8 = (h) => (h ? h.slice(0, 8) : "(root)");
  const t8 = taskId.slice(0, 8);
  if (swap) return `set-parent ${t8} --swap: ${t8} now under ${s8(r.newParent)}, ${s8(r.swappedId)} now under ${t8}`;
  return `set-parent ${t8}: parent=${s8(r.oldParent)} → ${s8(r.newParent)}`;
}
