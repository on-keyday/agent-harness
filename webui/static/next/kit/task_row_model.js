// One task as a row: the task tab's 3 lines (IA §4.1) and the keys a search
// matches it by. Every place a task is listed or picked draws this row
// (kit/task_row.js), so a task reads the same in the list, in 整理 and in an
// authority's target list. No DOM, no Preact: node --test drives it.
//
// A feature unit's model may not import this file (kernel/structure_test.mjs
// §9.2: a model imports only kernel/classic.js and its own unit's models), so
// tasks/list_model.js keeps its own TERMINAL and searchKeys for the list's
// chips and search; they must stay equal to these.
import {
  agentLabel, repoLabelIn, taskLifecycleModel, taskProgramModel, taskNowModel,
} from "../kernel/classic.js";

export const TERMINAL = ["Succeeded", "Failed", "Cancelled"];
export const isTerminal = (t) => TERMINAL.includes(t && t.status);

// searchTerms: whitespace-split, lowercased; every term must hit a key
// (main.js:8475-8482).
export function searchTerms(text) {
  return String(text || "").trim().toLowerCase().split(/\s+/).filter(Boolean);
}

// searchKeys: the old page's five keys (main.js:8479) plus the task's name,
// its progress line and its window title (IA §4.4).
export function searchKeys(t) {
  return [t.id, t.repoPath, t.status, t.agentProfile, t.prompt, t.name, t.owner, t.progress, t.title]
    .map((v) => String(v || "").toLowerCase());
}

// termsHit: every term hits some key. No terms hits everything.
export function termsHit(t, terms) {
  if (!terms.length) return true;
  const keys = searchKeys(t);
  return terms.every((term) => keys.some((k) => k.includes(term)));
}

// activityBadge: busy under 3s of output silence, else idle with the age
// (main.js:8452-8456; 3s mirrors cli.ActivityBusyThreshold). null when the
// task has no live output (-1).
export function activityBadge(idleMs) {
  if (typeof idleMs !== "number" || idleMs < 0) return null;
  if (idleMs < 3000) return "busy";
  if (idleMs >= 60000) return `idle:${Math.floor(idleMs / 60000)}m`;
  return `idle:${Math.floor(idleMs / 1000)}s`;
}

// heldFor: a held task's remaining window, "" when there is no hold
// (main.js:8638-8641: present only when there IS a hold). nowMs is Date.now().
export function heldFor(t, nowMs) {
  if (!t.holdDeadline) return "";
  const left = t.holdDeadline / 1e6 - nowMs;
  return left > 0 ? `${Math.ceil(left / 1000)}s` : "expired";
}

// badgeOf turns a lifecycle / program badge (task_models.js:48-86) into a
// kit tone: attention → danger, quiet (working) → muted, else info — the
// three tiers stateBadgeColor draws.
export function badgeOf(b) {
  if (!b) return null;
  return { text: b.text, tone: b.attention ? "danger" : b.quiet ? "muted" : "info", title: b.tooltip || "" };
}

// taskTag: a task in one short text, for a dialog's title: id8 and the row's
// title (its name, else its repo). "" without an id.
export function taskTag(id, tasks) {
  if (!id) return "";
  const t = (tasks || []).find((x) => x.id === id);
  const paths = (tasks || []).map((x) => x.repoPath).filter(Boolean);
  return `${id.slice(0, 8)} ${t ? rowModel(t, 0, paths).title : ""}`.trim();
}

// rowModel: the 3 fixed lines of one row (IA §4.1). Every line is one line
// (the view clips it), so a row is the same height whatever it holds.
// repoPaths: every task's repo path, so a name two repos share reads with its
// parent (C:/workspace, user/workspace) — omitted, the last segment alone.
export function rowModel(t, nowMs, repoPaths) {
  const now = taskNowModel(t);
  let line2 = "";
  let line2Kind = "";
  if (now.progress !== null && now.progress !== "") { line2 = `${now.progress}`; line2Kind = "progress"; }
  else if (now.progress !== null) { line2 = "(cleared)"; line2Kind = "cleared"; }
  else if (now.title) { line2 = now.title; line2Kind = "title"; }
  else if (t.prompt) { line2 = t.prompt.split("\n")[0]; line2Kind = "prompt"; }
  const name = String(t.name || "").trim();
  return {
    id: t.id,
    status: t.status,
    lifecycle: badgeOf(taskLifecycleModel(t)),
    program: badgeOf(taskProgramModel(t)),
    title: name || (t.kind === "Credential" ? "(credential)" : repoLabelIn(t.repoPath, repoPaths)),
    activity: activityBadge(t.outputIdleMs),
    agent: agentLabel(t.agentProfile, t.skillsInjected),
    line2,
    line2Kind,
    age: line2Kind === "progress" || line2Kind === "cleared" ? now.age : "",
    id8: String(t.id || "").slice(0, 8),
    kind: t.kindLabel || t.kind || "",
    origin: t.origin || "-",
    owner: t.ownerId ? t.owner || "" : "", // the user it belongs to; the operator's says nothing
    tokens: t.tokens || "",
    heldFor: heldFor(t, nowMs),
    err: t.errorMsg || "",
    tooltip: `${t.id}\n${t.repoPath || ""}`,
  };
}
