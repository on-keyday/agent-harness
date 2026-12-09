// The 削除済み list's rows (what a prune forgot and a restore could put back).
// No DOM, no Preact: node --test drives it. The list and the words for an empty
// one come from Go (harness.restorable: cli.Restorable / WriteRestorable); this
// only arranges a row.
import { repoLabelIn } from "../kernel/classic.js";
import { searchTerms } from "./list_model.js";

// ageLabel: "3 分前" for a past instant; the list is read, not sorted, by it.
export function ageLabel(thenMs, nowMs) {
  const s = Math.max(0, Math.round((nowMs - thenMs) / 1000));
  if (s < 60) return `${s} 秒前`;
  if (s < 3600) return `${Math.floor(s / 60)} 分前`;
  if (s < 86400) return `${Math.floor(s / 3600)} 時間前`;
  return `${Math.floor(s / 86400)} 日前`;
}

// firstLine: the prompt's first non-empty line, cut to max characters.
export function firstLine(text, max = 90) {
  const line = String(text || "").split(/\r?\n/).map((l) => l.trim()).find(Boolean) || "";
  return line.length > max ? `${line.slice(0, max)}…` : line;
}

// restoreHit: every search term hits the task's id, repo path or prompt (the
// keys a pruned task still has; the task list's rule, list_model.js).
export function restoreHit(r, terms) {
  if (!terms.length) return true;
  const keys = [r.taskId, r.repo, r.prompt].map((v) => String(v || "").toLowerCase());
  return terms.every((term) => keys.some((k) => k.includes(term)));
}

// restoreRows: one display row per restorable task matching the search text,
// in the order Go gave (newest prune first). repoPaths are the paths the page
// knows, so two repos with the same last segment are told apart (repoLabelIn).
export function restoreRows(rows, nowMs, repoPaths, text = "") {
  const terms = searchTerms(text);
  return (rows || []).filter((r) => restoreHit(r, terms)).map((r) => ({
    id: r.taskId,
    id8: String(r.taskId).slice(0, 8),
    repo: repoLabelIn(r.repo, repoPaths),
    repoFull: r.repo || "",
    prompt: firstLine(r.prompt),
    pruned: ageLabel(r.prunedAtMs, nowMs),
    created: ageLabel(r.createdAtMs, nowMs),
  }));
}

// emptyTone: an empty list whose WAL was read (status ok) is a measurement and
// reads as plain information; every other status is a failure to measure.
export const emptyTone = (status) => (status === "ok" ? "info" : "warn");
