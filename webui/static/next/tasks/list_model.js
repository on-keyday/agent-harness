// The task list's model (IA §4): filtering, the pinned order and the text
// `ls --filtered` prints. No DOM, no Preact: node --test drives it.
//
// A row's three lines are kit/task_row_model.js rowModel: every place that
// lists or picks a task draws the same row. TERMINAL and searchKeys are
// restated here because a unit's model may not import kit's (§9.2); they
// must stay equal to kit/task_row_model.js's.
//
// The ORDER itself is not here. It is Go's cli.OrderTasks through
// harness.orderTasks (the view calls it and passes the groups in), so no
// surface restates the rules (cli/task_order.go:13-15).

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
  return [t.id, t.repoPath, t.status, t.agentProfile, t.prompt, t.name, t.owner, t.progress, t.title]
    .map((v) => String(v || "").toLowerCase());
}

// filterTasks: chip then terms. needsIds is the set of ids Go put in the
// "needs you" group (used only by the "needs" chip). parents is 親のみ: the
// roots of the creator tree that have a child, which Go counted
// (parentDescendants, cli.ParentRoots).
export function filterTasks(tasks, { chip = "active", terms = [], needsIds = new Set(), parents = false, user = "" } = {}) {
  return (tasks || []).filter((t) => {
    if (chip === "active" && isTerminal(t)) return false;
    if (chip === "finished" && !isTerminal(t)) return false;
    if (chip === "needs" && !needsIds.has(t.id)) return false;
    if (parents && !(t.parentDescendants > 0)) return false;
    if (user && (t.ownerId || "operator") !== user) return false;
    if (!terms.length) return true;
    const keys = searchKeys(t);
    return terms.every((term) => keys.some((k) => k.includes(term)));
  });
}

// userOptions: the choices of the user filter, none while nobody was added.
// picked stays listed though its row left the snapshot.
export function userOptions(tasks, picked = "") {
  const users = (tasks || []).filter((t) => t.isUser).map((t) => ({ value: t.id, label: t.name })).sort((a, b) => a.label.localeCompare(b.label));
  if (picked && picked !== "operator" && !users.some((u) => u.value === picked)) users.push({ value: picked, label: picked.slice(0, 8) });
  return users.length ? [{ value: "", label: "全員" }, { value: "operator", label: "operator" }, ...users] : [];
}

// parentCount: the count on 親のみ, from the whole snapshot like the chips'.
export function parentCount(tasks) {
  return (tasks || []).filter((t) => t.parentDescendants > 0).length;
}

// chipCounts: the counts on the chips, always from the whole fresh snapshot
// (never pinned), so "needs you" tells the truth while the rows hold still.
// "needs you" also counts the pending caps requests (asks: the store's capsReq,
// kernel/caps_requests.js; caps-request spec D13): an entry waits on the
// operator as a task in that group does. Unread, they add nothing and
// needsUnknown says so.
export function chipCounts(tasks, needsIds, asks = null) {
  const all = (tasks || []).length;
  const finished = (tasks || []).filter(isTerminal).length;
  const waiting = asks?.known ? asks.pending : 0;
  return { needs: needsIds.size + waiting, active: all - finished, finished, all, needsUnknown: asks?.known === false };
}

// chipLabelCount is the count a chip shows: "+?" after needs while the
// caps-request list could not be read, so the number is not taken as whole.
export function chipLabelCount(chip, counts) {
  return chip === "needs" && counts.needsUnknown ? `${counts.needs}+?` : String(counts[chip]);
}

// capsRequestRows are the lines the "needs you" list starts with: one per
// task with pending caps requests, each leading to the 権限 screen where they
// are approved. title is the task's row title when the snapshot holds the
// task ("" otherwise: a task the listing's bound left out still waits).
export function capsRequestRows(capsReq, byId, titleOf) {
  if (!capsReq || !capsReq.known) return [];
  return capsReq.tasks.map((t) => {
    const task = byId.get(t.task);
    return { task: t.task, short: t.short, bits: t.bits.join(","), title: task ? titleOf(task) : "" };
  });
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

// rowText: one row (kit/task_row_model.js rowModel) as plain text, the way
// `ls --filtered` prints the rows the list shows (tasks:H3; the old page read
// the rows' textContent, main.js:4851-4852).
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
  if (r.descendants) parts.push(`descendants=${r.descendants}`);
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
