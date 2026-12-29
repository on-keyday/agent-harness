// The tasks unit's view state that outlives a view: the order, the chip, the
// search text, the collapsed groups, the tree's modes. The shell mounts a view
// afresh on every route change (kernel/shell.js ViewHost keys it by route), so
// what must survive going to a detail and back lives here, in one slice.
//
// The pinned order and the list's and the tree's scroll are kept here too, as
// plain module values: they are read during the list's render and must not
// re-render it when written.
import { defineSlice } from "../kernel/store.js";
import { prefFor } from "../kernel/prefs.js";
import { DEFAULT_TASK_ORDER } from "../kernel/views.js";

const prefs = prefFor("tasks");

function readCollapsed() {
  try { return JSON.parse(prefs.get("collapsed", "")) || { finished: true }; } catch (_) { return { finished: true }; }
}

// The 5 cli.OrderTasks modes (cli/task_order.go:18-24), in the TUI's order.
export const ORDERS = [
  { value: "state", label: "並び: 状態ごと" },
  { value: "activity", label: "並び: 最近の動き" },
  { value: "created", label: "並び: 作成順" },
  { value: "live", label: "並び: 動いているもの優先" },
  { value: "repo", label: "並び: リポジトリごと" },
];

const savedOrder = prefs.get("order", DEFAULT_TASK_ORDER);

const ui = defineSlice("tasks", "ui", {
  order: ORDERS.some((o) => o.value === savedOrder) ? savedOrder : DEFAULT_TASK_ORDER,
  chip: "active",
  search: "",
  // Collapsed group labels; "finished" starts collapsed (IA §4.2).
  collapsed: readCollapsed(),
  tree: false,
  // 親のみ: the list's parents with a child, the tree's whole trees of them.
  parents: false,
  // user: whose tasks the list shows: "" everyone's, "operator", or a user's id.
  user: "",
  // 図で表示 on a narrow screen (tree_model.js treeUsesSvg); kept in the browser.
  treeDiagram: prefs.get("treeDiagram", "off") === "on",
  reach: null,     // {taskId, sel}
  whatIf: null,    // {result, reopen, what}
  around: null,    // {taskId, trail}: the influence view, in the tree's place
  markBit: 0,      // 権限で強調: the capability whose holders are marked
  focusId: "",     // the node the caps audit pointed at, pulsed 2s
});
export const uiSlice = { id: ui.id, get: ui.get };

export function setUi(patch) {
  const cur = ui.get();
  const next = { ...cur, ...patch };
  if (patch.order && patch.order !== cur.order) prefs.set("order", patch.order);
  if (patch.collapsed) prefs.set("collapsed", JSON.stringify(patch.collapsed));
  if ("treeDiagram" in patch) prefs.set("treeDiagram", patch.treeDiagram ? "on" : "off");
  ui.set(next);
}

// pin: the rows the list shows and the key they were sorted under (IA §4.3).
// scroll: where the list was when it was left, so a return from a detail
// lands on the same row.
export const listMemory = { pin: null, scroll: 0, shown: [] };

// left: the wide tree's sideways scroll when it was left (tree_model.js
// saveTreeScroll / restoreTreeScroll). Its vertical scroll is listMemory.scroll.
export const treeMemory = { left: 0 };

let focusTimer = 0;
export function focusNode(id) {
  clearTimeout(focusTimer);
  setUi({ focusId: id });
  focusTimer = setTimeout(() => setUi({ focusId: "" }), 2000);
}
