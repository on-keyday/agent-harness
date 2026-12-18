// runner update from the runner card (docs/superpowers/specs/2026-12-19-runner-update-design.md §7):
// one confirmation that names the runner which runs the update and lists every
// task of the target's machine — the live tasks of every runner of its key —
// that ends. Confirming sends it forced; there is no second question.
import { runnerTasks } from "../kernel/classic.js";

// updateQuestion is the confirmation for r, runners and tasks being the
// snapshot's. No updater (update=none): no question — the server is asked
// anyway and its answer says why (the snapshot can be stale).
export function updateQuestion(r, runners, tasks) {
  const updater = (r && r.updaterHost) || "";
  if (!updater) return { updater: "", message: "" };
  // The machine's runners (the target's key), and the runners reached through
  // one of them (linkVia): the server counts both.
  const machine = new Set((runners || []).filter((x) => x.key === r.key).map((x) => x.id));
  const ids = [];
  for (const x of runners || []) {
    if (x.key !== r.key && !(x.linkVia && machine.has(x.linkVia))) continue;
    for (const t of runnerTasks(tasks, x.id)) ids.push(t.id.slice(0, 8));
  }
  const ends = ids.length > 0 ? `These tasks end: ${ids.join(" ")}` : "No task runs on its machine.";
  return {
    updater,
    message: `Update the machine of runner ${String(r.id).slice(0, 8)} (${r.hostname || "-"})?\n` +
      `${updater} runs the command its roots file names for it, and every runner of the machine restarts.\n${ends}`,
  };
}
