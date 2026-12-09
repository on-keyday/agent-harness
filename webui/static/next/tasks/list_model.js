// The task list's model (IA §4): filtering, the 3-line row, the pinned order
// and the text `ls --filtered` prints. No DOM, no Preact: node --test drives it.
//
// The ORDER itself is not here. It is Go's cli.OrderTasks through
// harness.orderTasks (the view calls it and passes the groups in), so no
// surface restates the rules (cli/task_order.go:13-15).
import {
  agentLabel, repoLabelIn, taskLifecycleModel, taskProgramModel, taskNowModel,
} from "../kernel/classic.js";

export const TERMINAL = ["Succeeded", "Failed", "Cancelled"];
export const isTerminal = (t) => TERMINAL.includes(t && t.status);
export const isLive = (t) => !!t && (t.status === "Running" || t.status === "Detached");
export const isPTYKind = (t) => !!t && (t.kind === "Interactive" || t.kind === "Oneshot");
export const isStreamKind = (t) => !!t && t.kind === "Stream";

// The status chips (tasks:A1, IA §4.4). "needs" is the state order's
// "needs you" group (cli/task_order.go:62), counted by Go, not judged here.
export const CHIPS = ["needs", "active", "finished", "all"];
export const NEEDS_GROUP = "needs you";

// searchTerms: whitespace-split, lowercased; every term must hit a key
// (main.js:8475-8482).
export function searchTerms(text) {
  return String(text || "").trim().toLowerCase().split(/\s+/).filter(Boolean);
}

// The keys a term may hit: the old page's five (main.js:8479) plus the
// task's name, its progress line and its window title (IA §4.4: a task could
// not be found by its name).
export function searchKeys(t) {
  return [t.id, t.repoPath, t.status, t.agentProfile, t.prompt, t.name, t.progress, t.title]
    .map((v) => String(v || "").toLowerCase());
}

// filterTasks: chip then terms. needsIds is the set of ids Go put in the
// "needs you" group (used only by the "needs" chip).
export function filterTasks(tasks, { chip = "active", terms = [], needsIds = new Set() } = {}) {
  return (tasks || []).filter((t) => {
    if (chip === "active" && isTerminal(t)) return false;
    if (chip === "finished" && !isTerminal(t)) return false;
    if (chip === "needs" && !needsIds.has(t.id)) return false;
    if (!terms.length) return true;
    const keys = searchKeys(t);
    return terms.every((term) => keys.some((k) => k.includes(term)));
  });
}

// chipCounts: the counts on the chips, always from the whole fresh snapshot
// (never pinned), so "needs you" tells the truth while the rows hold still.
export function chipCounts(tasks, needsIds) {
  const all = (tasks || []).length;
  const finished = (tasks || []).filter(isTerminal).length;
  return { needs: needsIds.size, active: all - finished, finished, all };
}

// groupsFrom: harness.orderTasks' answer ([{group, ids}] | null) → [{label,
// ids}] over the admitted tasks. An id Go did not name is kept, last and
// unlabelled (orderedRowsModel's rule, task_models.js:161-186); a null answer
// (unknown mode, wasm not ready) keeps the admitted order.
export function groupsFrom(answer, admitted) {
  const byId = new Set(admitted.map((t) => t.id));
  const seen = new Set();
  const out = [];
  for (const g of answer || []) {
    const ids = (g.ids || []).filter((id) => byId.has(id) && !seen.has(id));
    ids.forEach((id) => seen.add(id));
    if (ids.length) out.push({ label: g.group || "", ids });
  }
  const rest = admitted.map((t) => t.id).filter((id) => !seen.has(id));
  if (rest.length) out.push({ label: "", ids: rest });
  return out;
}

const flat = (groups) => groups.flatMap((g) => g.ids.map((id) => ({ id, label: g.label })));

// pinGroups keeps the rows where they are (IA §4.3, DECIDED U2 = A): the
// shown groups stay as they were, except that a task no longer in the
// snapshot at all is removed (it has nothing to draw). Rows that left the
// filter stay in place until a re-sort (§4.3 point 5). It answers the groups
// to draw and what a re-sort would change:
//   moved — rows whose group or relative order differs from the fresh order,
//           plus rows a re-sort would take away (they left the filter);
//   added — rows the fresh order has that are not shown (new tasks).
export function pinGroups(shown, fresh, presentIds) {
  const present = presentIds instanceof Set ? presentIds : new Set(presentIds);
  const kept = shown.map((g) => ({ label: g.label, ids: g.ids.filter((id) => present.has(id)) }))
    .filter((g) => g.ids.length);
  const freshFlat = flat(fresh);
  const freshPos = new Map(freshFlat.map((r, i) => [r.id, r]));
  const keptFlat = flat(kept);
  const shownIds = new Set(keptFlat.map((r) => r.id));
  const added = freshFlat.filter((r) => !shownIds.has(r.id)).length;
  // Order of the rows both sides have, compared position by position.
  const both = keptFlat.filter((r) => freshPos.has(r.id));
  const freshBoth = freshFlat.filter((r) => shownIds.has(r.id));
  let moved = keptFlat.length - both.length; // left the filter
  for (let i = 0; i < both.length; i++) {
    if (both[i].id !== freshBoth[i].id || both[i].label !== freshPos.get(both[i].id).label) moved++;
  }
  return { groups: kept, moved, added };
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
    heldFor: heldFor(t, nowMs),
    err: t.errorMsg || "",
    tooltip: `${t.id}\n${t.repoPath || ""}`,
  };
}

// rowText: one row as plain text, the way `ls --filtered` prints the rows the
// list shows (tasks:H3; the old page read the rows' textContent,
// main.js:4851-4852).
export function rowText(r) {
  const parts = [r.status];
  if (r.lifecycle) parts.push(r.lifecycle.text);
  if (r.program) parts.push(r.program.text);
  parts.push(r.title);
  if (r.activity) parts.push(r.activity);
  if (r.agent) parts.push(r.agent);
  parts.push("|", r.id8, r.kind, `from=${r.origin}`);
  if (r.heldFor) parts.push(`held_for=${r.heldFor}`);
  if (r.err) parts.push(`err=${r.err}`);
  if (r.line2) parts.push("|", r.age ? `${r.line2} ${r.age}` : r.line2);
  return parts.join(" ");
}

// filteredText: the shown rows in order; "(none)" when there are none
// (main.js:4852).
export function filteredText(rows) {
  return rows.length ? rows.map(rowText).join("\n") : "(none)";
}

// historyNote: the line under the list about the finished-task bound
// (main.js:2545-2565), shown with nothing left out too.
export function historyNote(allFinished, omitted) {
  if (allFinished) return { text: "終了したタスクをすべて表示中", button: "新しい 100 件だけにする" };
  if (omitted) return { text: `古い終了タスク ${omitted} 件は一覧にありません`, button: "すべて表示" };
  return { text: "終了したタスクは新しい 100 件まで表示(省いたものなし)", button: "すべて表示" };
}
