// The 整理 (prune) list's rows: finished tasks a prune could forget. No DOM, no
// Preact: node --test drives it. The server refuses an active task whatever is
// sent (cli: "an active task is never forgotten"), so only finished ones are
// offered; what the server forgets is decided there, not here.
import { repoLabelIn } from "../kernel/classic.js";
import { isTerminal, searchTerms, searchKeys } from "./list_model.js";
import { ageLabel, firstLine } from "./restore_model.js";

// endedMs: a task's end as unix ms, 0 when it has none. The snapshot carries
// unix nanoseconds (a float, precise enough for an age).
export const endedMs = (t) => (t && t.endedAt > 0 ? Math.floor(t.endedAt / 1e6) : 0);

// pruneRows: the finished tasks matching the search text, oldest end first (the
// ones most worth forgetting come first).
export function pruneRows(tasks, text, nowMs, repoPaths) {
  const terms = searchTerms(text);
  return (tasks || [])
    .filter(isTerminal)
    .filter((t) => {
      if (!terms.length) return true;
      const keys = searchKeys(t);
      return terms.every((term) => keys.some((k) => k.includes(term)));
    })
    .map((t) => ({
      id: t.id,
      id8: String(t.id).slice(0, 8),
      status: t.status,
      repo: repoLabelIn(t.repoPath, repoPaths),
      title: t.name || firstLine(t.prompt),
      ended: endedMs(t),
      age: endedMs(t) ? ageLabel(endedMs(t), nowMs) : "",
    }))
    .sort((a, b) => a.ended - b.ended);
}

// olderThan: the ids of rows that ended more than days ago. A row with no end
// time is never selected by age.
export function olderThan(rows, days, nowMs) {
  const cut = nowMs - days * 86400_000;
  return rows.filter((r) => r.ended > 0 && r.ended < cut).map((r) => r.id);
}

// pruneSummary: the confirm text.
export const pruneSummary = (n) =>
  `${n} 件の終了済み task を忘れます。「🗑 削除済み」から復元できます(worktree は消えません)。`;
