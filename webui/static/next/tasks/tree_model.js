// The creator tree's model (tasks:F1-F4, IA §4.5): the narrow outline, the
// marks reach / what-if / 権限で強調 put on it, and the reach banner's text.
// The wide SVG is the classic renderTaskTreeGraph (graph.js); both read the
// same nodes and the same answers, so the two cannot disagree on what is
// marked.
import { capHas } from "../kernel/classic.js";

// The id a spawn what-if's phantom child carries (graph.js WHATIF_PHANTOM,
// authority.PhantomID).
export const PHANTOM = "new";

// markOf: the one mark a node carries, in the order graph.js draws them.
//   reach (harness.reachOf): act / see / dim; a global answer marks nothing
//     (the banner says global);
//   what-if: changed;
//   権限で強調: holds / dim.
export function markOf(id, task, { reach, reachSel, whatIf, markBit } = {}) {
  if (reach) {
    const all = reachSel === "view" ? reach.seeAll : reach.actAll;
    if (all) return "";
    if ((reach.act || []).includes(id)) return "act";
    if (reach.seeAll || (reach.see || []).includes(id)) return "see";
    return "dim";
  }
  if (whatIf) return whatIf.has(id) ? "changed" : "";
  if (markBit) return task && capHas(task.capsBits, markBit) ? "holds" : "dim";
  return "";
}

// outlineRows: the tree as indented rows (IA §4.5, DECIDED U4 = A). Nodes
// come from the wasm in pre-order (cli.TaskTreeLayout walks BuildTaskTree's
// rows), so depth alone indents them.
export function outlineRows(nodes, tasks, opts = {}) {
  const byId = new Map((tasks || []).map((t) => [t.id, t]));
  return (nodes || []).map((n) => {
    const t = byId.get(n.id) || null;
    return {
      id: n.id,
      depth: n.depth || 0,
      orphan: !!n.orphan,
      phantom: n.id === PHANTOM,
      task: t,
      mark: markOf(n.id, t, opts),
      focus: n.id === opts.focusId,
      global: n.global || "",
      offscreen: n.offscreen || 0,
      undrawn: n.undrawn || 0,
    };
  });
}

// reachBanner: the line reach mode shows (main.js:691-696), the same words
// `caps reach` prints.
export function reachBanner(taskId, sel, reach) {
  const all = sel === "view" ? reach.seeAll : reach.actAll;
  const head = `caps reach ${String(taskId).slice(0, 8)} ${sel}: `;
  if (all) return head + "global (+ tasks you cannot list)";
  const act = sel === "view" ? "" : `act ${(reach.act || []).length}  `;
  const see = reach.seeAll ? "see global (+ tasks you cannot list)" : `see ${sel === "view" ? "" : "+"}${(reach.see || []).length}`;
  return head + act + see;
}

// reachSelection: the selector's entries (the task's exercised bits, then
// view and delegate) and the one in force — the first when the chosen one was
// taken away by a caps set while the mode was on (main.js:685-689).
export function reachSelection(reach, sel) {
  const names = ((reach && reach.bits) || []).map((b) => b.name);
  return { names, sel: names.includes(sel) ? sel : (names[0] || "view") };
}

// treeUsesSvg: which tree TreePanel draws. A wide screen always gets the SVG;
// a narrow one gets the outline unless the operator chose 図で表示 (IA §4.5,
// L5 as amended 2026-12-22: the outline does not show who granted what to
// whom, the SVG's grant edges do).
export function treeUsesSvg(narrow, diagram) {
  return !narrow || !!diagram;
}

// treeDrawDeps: what the wide SVG is drawn from — the snapshot and the ui
// fields TreePanel turns into its nodes and marks. A render that changes none
// of them (a keystroke in the search, the chip row) does not redraw.
export function treeDrawDeps(snap, ui) {
  return [snap, ui.whatIf, ui.reach, ui.markBit, ui.focusId, ui.parents];
}

// treeSource: the nodes and grant edges TreePanel draws. A what-if brings its
// own tree; 親のみ takes the one Go laid out without the childless roots, but
// not under a what-if or reach mode, which answer about every task.
export function treeSource(snap, ui) {
  const wi = ui.whatIf && ui.whatIf.result;
  const base = ui.parents && !wi && !ui.reach && snap.parentTree ? snap.parentTree : snap;
  return { taskTree: (wi && wi.tree) || base.taskTree, grantEdges: (wi && wi.grantEdges) || base.grantEdges };
}

// The wide tree's sideways scroll across a remount. Every route change mounts
// the view afresh (kernel/shell.js ViewHost keys it by route), so opening a
// node gives the tree a new host at scrollLeft 0. Its vertical scroll is the
// list pane's, kept by ListPane in listMemory.scroll; the narrow outline
// scrolls the page, kept there too.
export function saveTreeScroll(memory, host) {
  if (host) memory.left = host.scrollLeft;
}
export function restoreTreeScroll(memory, host) {
  if (host) host.scrollLeft = memory.left;
}

// whatIfLines: the diff block of a what-if (main.js:622-630).
export function whatIfLines(result) {
  const lines = [];
  for (const d of (result && result.diffs) || []) {
    lines.push(`  ${d.head}`);
    for (const b of d.bits || []) lines.push(`      ${b.line}`);
  }
  return lines.length ? lines : ["  nothing changes"];
}
