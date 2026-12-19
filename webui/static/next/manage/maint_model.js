// Maintenance operations from a card (docs/superpowers/specs/2026-12-19-maintenance-operations-design.md §4.7):
// a machine's operations, each with what choosing it asks. Only one that
// restarts asks, once, listing the tasks that end, and is then sent forced;
// one that does not restart is sent as chosen.
import { runnerTasks } from "../kernel/classic.js";

const shortIds = (ts) => ts.map((t) => t.id.slice(0, 8));

// machineTaskIds is the live tasks a restart ends: for the server every
// runner's; for a runner machine those of every runner of r's key and of the
// runners reached through one of them (linkVia) -- the server counts the same.
function machineTaskIds(machine, runners, tasks) {
  if (machine.server) return (runners || []).flatMap((x) => shortIds(runnerTasks(tasks, x.id)));
  const r = machine.runner;
  const own = new Set((runners || []).filter((x) => x.key === r.key).map((x) => x.id));
  return (runners || []).filter((x) => x.key === r.key || (x.linkVia && own.has(x.linkVia)))
    .flatMap((x) => shortIds(runnerTasks(tasks, x.id)));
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
  const ids = machineTaskIds(machine, runners, tasks);
  const what = machine.server ? "the server" : `the machine of runner ${String(machine.runner.id).slice(0, 8)} (${machine.runner.hostname || "-"})`;
  const by = machine.server ? "" : `\n${(maint.text || "").split("@")[1] || "its updater"} runs the command its roots file names for it.`;
  const ends = ids.length === 0 ? "No task runs there."
    : machine.server ? `These tasks pause (held, then re-adopted): ${ids.join(" ")}` : `These tasks end: ${ids.join(" ")}`;
  return {
    reason: "",
    ops: ops.map((o) => ({
      name: o.name,
      restarts: !!o.restarts,
      question: o.restarts ? `Run ${o.name} on ${what}? It restarts.${by}\n${ends}` : null,
    })),
  };
}
