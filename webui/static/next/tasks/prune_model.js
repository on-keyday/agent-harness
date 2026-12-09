// The 整理 (prune) list: finished tasks a prune could forget, oldest end first.
// No DOM, no Preact: node --test drives it. The server refuses an active task
// whatever is sent (cli: "an active task is never forgotten"), so only
// finished ones are offered (the picker's filter); what the server forgets is
// decided there, not here. The rows, the search and the picks are
// kit/task_pick.js's.
import { isTerminal } from "./list_model.js";

// endedMs: a task's end as unix ms, 0 when it has none. The snapshot carries
// unix nanoseconds (a float, precise enough for an age).
export const endedMs = (t) => (t && t.endedAt > 0 ? Math.floor(t.endedAt / 1e6) : 0);

// pruneOrder: the tasks with the finished ones first, oldest end first (the
// ones most worth forgetting come first); the rest after, in their order.
export function pruneOrder(tasks) {
  const list = tasks || [];
  const done = list.filter(isTerminal).sort((a, b) => endedMs(a) - endedMs(b));
  return [...done, ...list.filter((t) => !isTerminal(t))];
}

// pruneOffered: what 整理 offers — a finished task.
export const pruneOffered = isTerminal;

// olderThan: the ids of finished tasks that ended more than days ago. A task
// with no end time is never selected by age.
export function olderThan(tasks, days, nowMs) {
  const cut = nowMs - days * 86400_000;
  return (tasks || []).filter((t) => isTerminal(t) && endedMs(t) > 0 && endedMs(t) < cut).map((t) => t.id);
}

// pruneSummary: the confirm text.
export const pruneSummary = (n) =>
  `${n} 件の終了済み task を忘れます。「🗑 削除済み」から復元できます(worktree は消えません)。`;
