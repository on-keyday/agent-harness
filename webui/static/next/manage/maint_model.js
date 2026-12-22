// Maintenance operations from a card (docs/superpowers/specs/2026-12-19-maintenance-operations-design.md §4.7):
// a machine's operations, each with what choosing it asks. Only one that
// restarts asks, once, listing the tasks that end, and is then sent forced;
// one that does not restart is sent as chosen.
import { runnerTasks } from "../kernel/classic.js";

const shortIds = (ts) => ts.map((t) => t.id.slice(0, 8));

// machineRunners is the runners a restart takes down: for the server every
// one; for a runner machine those of r's key and those reached through one of
// them, over any number of relays -- the server counts the same.
function machineRunners(machine, runners) {
  const all = runners || [];
  if (machine.server) return all;
  const on = new Set(all.filter((x) => x.key === machine.runner.key).map((x) => x.id));
  for (let size = -1; size !== on.size;) {
    size = on.size;
    for (const x of all) if (x.linkVia && on.has(x.linkVia)) on.add(x.id);
  }
  return all.filter((x) => on.has(x.id));
}

// machineTasksText is the live tasks on those runners, "" for none: the ids the
// task list holds, and the number a runner's own count (x.tasks) has beyond
// them, since the task list leaves out what this session may not see and the
// operation is sent forced.
function machineTasksText(on, tasks) {
  const ids = [];
  let hidden = 0;
  for (const x of on) {
    const seen = shortIds(runnerTasks(tasks, x.id));
    ids.push(...seen);
    hidden += Math.max(0, (x.tasks || 0) - seen.length);
  }
  if (hidden) ids.push(`${ids.length ? "and " : ""}${hidden} task(s) you may not see`);
  return ids.join(" ");
}

// maintChoices is machine's operations ({runner: r} or {server: maint}, the
// snapshot's maintenance object), runners and tasks being the snapshot's:
// {ops: [{name, restarts, question}], reason}. question is the confirmation
// text of a restarting operation, null for one that does not restart; reason
// says why there is no operation.
export function maintChoices(machine, runners, tasks) {
  const maint = machine.server || (machine.runner && machine.runner.maint) || null;
  const ops = (maint && maint.ops) || [];
  if (!ops.length) {
    const reason = maint && maint.error ? `maintenance.json does not read: ${maint.error}` : "none offered (maint=none)";
    return { ops: [], reason };
  }
  const running = machineTasksText(machineRunners(machine, runners), tasks);
  const what = machine.server ? "the server" : `the machine of runner ${String(machine.runner.id).slice(0, 8)} (${machine.runner.hostname || "-"})`;
  const by = machine.server ? "" : `\n${(maint.text || "").split("@")[1] || "its updater"} runs the command its roots file names for it.`;
  const ends = running === "" ? "No task runs there."
    : machine.server ? `These tasks pause (held, then re-adopted): ${running}` : `These tasks end: ${running}`;
  return {
    reason: "",
    ops: ops.map((o) => ({
      name: o.name,
      restarts: !!o.restarts,
      question: o.restarts ? `Run ${o.name} on ${what}? It restarts.${by}\n${ends}` : null,
    })),
  };
}
