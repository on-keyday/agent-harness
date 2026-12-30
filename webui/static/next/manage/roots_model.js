// A runner's roots and max tasks from its card
// (docs/superpowers/specs/2026-12-24-runner-roots-remote-edit-design.md §7).
import { runnerTasks } from "../kernel/classic.js";

export const MAX_TASKS = 8192; // protocol.MaxRunnerTasks
const onOff = (b) => (b ? "on" : "off");

// rootRows is r's roots with their switches and the live tasks in each: the
// ones this session lists.
export function rootRows(r, tasks) {
  const live = runnerTasks(tasks, r.id);
  return (r.rootModes || []).map((x) => ({
    ...x,
    text: x.known ? `worktree=${onOff(x.worktree)} inject=${onOff(x.inject)}` : "modes not reported",
    live: live.filter((t) => t.repoPath === x.path).length,
  }));
}

// removeQuestion is what removing a root asks.
export function removeQuestion(host, row) {
  return `Remove ${row.path} from ${host}?\n${row.live} live task(s) there go on; no new one opens. The directory is not touched.`;
}

// addSwitches is a new root's two switches after a click: until inject is
// chosen (injectSet) it follows worktree, as the file's default does.
export function addSwitches(s, name, on) {
  if (name === "inject") return { ...s, inject: on, injectSet: true };
  return { ...s, worktree: on, inject: s.injectSet ? s.inject : on };
}

// changedSwitches is what a change sends: "on" / "off" for a switch that
// differs from the root as the form was opened, "" for one that does not, so
// one somebody else changed meanwhile is not put back.
export function changedSwitches(was, now) {
  return {
    worktree: now.worktree === was.worktree ? "" : onOff(now.worktree),
    inject: now.inject === was.inject ? "" : onOff(now.inject),
  };
}

// DATA_ROUTES are the settings of file_and_forward_routes, as the runner's
// roots file spells them, with what each refuses.
export const DATA_ROUTES = [
  { value: "any", label: "any: splice, forwarded and direct are all taken" },
  { value: "no-direct", label: "no-direct: no client is given this runner's address" },
  { value: "no-splice", label: "no-splice: the server cannot read them (this page's file view, preview and pane use splice, and are refused)" },
];

// maxTasksError is why text is not a number of tasks, "" when it is one.
export function maxTasksError(text) {
  const t = String(text).trim();
  const n = Number(t);
  return /^\d+$/.test(t) && n >= 1 && n <= MAX_TASKS ? "" : `max tasks: 1-${MAX_TASKS}`;
}
