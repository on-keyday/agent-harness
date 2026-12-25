// The creator tree (tasks:F1-F4, IA §4.5, DECIDED U4 = A, amended 2026-12-22):
// on a wide screen the classic SVG (graph.js renderTaskTreeGraph), on a narrow
// one an indented outline of the same nodes, or the SVG when 図で表示 is on.
// Reach mode, a what-if and 権限で強調 mark both.
import { knownRepoPaths } from "../kernel/repo_label.js";
import { useEffect, useLayoutEffect, useRef } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Badge } from "../kit/badge.js";
import { writeText } from "../kit/clipboard.js";
import { pushNotice } from "../kit/notice.js";
import { useStore, useSlice } from "../kernel/use_store.js";
import { invoke } from "../kernel/intents.js";
import { renderTaskTreeGraph } from "../kernel/classic.js";
import { harness } from "./bridge.js";
import { uiSlice, setUi, treeMemory } from "./state.js";
import {
  outlineRows, reachBanner, reachSelection, whatIfLines, treeDrawDeps, treeSource, saveTreeScroll, restoreTreeScroll, treeUsesSvg, PHANTOM,
} from "./tree_model.js";
import { rowModel } from "../kit/task_row_model.js";
import { InfluenceView } from "./influence.js";

const STATUS_ROLE = {
  Running: "--status-running",
  Detached: "--status-detached",
  Failed: "--status-failed",
  Succeeded: "--muted",
  Cancelled: "--muted",
};
// statusColor: graph.js asks the caller for a node's fill (its palette is the
// list's, graph.js:446-449); here it is the role, not a value.
const statusColor = (status) => `var(${STATUS_ROLE[status] || "--status-other"})`;

const openTask = (id) => { if (id !== PHANTOM) invoke("navigate", "task", id); };

// Esc leaves reach mode / a what-if / the influence view — unless a dialog is open or the key
// belongs to a field or a terminal (main.js:725-733).
function useEscape(active) {
  useEffect(() => {
    if (!active) return undefined;
    const onKey = (e) => {
      if (e.key !== "Escape" || document.querySelector("dialog[open]")) return;
      const el = e.target;
      if (el && el.closest && el.closest("input, textarea, select, [contenteditable], .xterm")) return;
      setUi({ reach: null, whatIf: null, around: null });
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [active]);
}

function MarkSelect({ value }) {
  const order = harness.capsAuditOrder();
  return html`<select class="tasks-order" title="ツリー上でこの権限を持つタスクを強調" value=${String(value || 0)}
      onChange=${(e) => setUi({ markBit: Number(e.currentTarget.value) || 0 })}>
    <option value="0">権限で強調: なし</option>
    ${order.map((c) => html`<option key=${c.name} value=${String(c.bit)}>${c.name} (${c.tier})</option>`)}
  </select>`;
}

function ReachBar({ reachMode, reach }) {
  const { names, sel } = reachSelection(reach, reachMode.sel);
  return html`<div class="tasks-tree-bar" role="status">
    <select value=${sel} title="caps reach" onChange=${(e) => setUi({ reach: { ...reachMode, sel: e.currentTarget.value } })}>
      ${names.map((n) => html`<option key=${n} value=${n}>${n}</option>`)}
    </select>
    <span>${reachBanner(reachMode.taskId, sel, reach)}</span>
    <${Button} variant="ghost" size="sm" title="Esc" onClick=${() => setUi({ reach: null })}>✕<//>
  </div>`;
}

function WhatIfPanel({ wi }) {
  const r = wi.result || {};
  const copy = async () => {
    const ok = await writeText(r.command || "");
    pushNotice({ level: ok ? "info" : "warn", text: ok ? "コピーした(送信はしない)" : "copy failed" });
  };
  return html`<div class="tasks-whatif" role="status">
    <div class="tasks-whatif-head">
      <span>プレビュー: ${wi.what || "caps what-if"}(未送信)</span>
      ${wi.reopen ? html`<${Button} size="sm" title="入力したままのダイアログを開き直す" onClick=${() => wi.reopen()}>↩ ダイアログに戻る<//>` : null}
      <${Button} variant="ghost" size="sm" title="Esc" onClick=${() => setUi({ whatIf: null })}>✕<//>
    </div>
    ${r.error
      ? html`<div class="tasks-err">${r.error}</div>`
      : html`<pre class="tasks-whatif-diff">${whatIfLines(r).join("\n")}</pre>
        ${(r.diffs || []).length ? html`<div class="tasks-whatif-cmd">
          <span>${r.runBy ? `command (run by ${r.runBy.slice(0, 8)}):` : "command:"}</span>
          <code>${r.command}</code>
          <${Button} size="sm" title="コピー(送信はしない)" onClick=${copy}>📋 コピー<//>
        </div>` : null}`}
  </div>`;
}

// The wide tree: graph.js draws into a div Preact gives no children to
// (architecture spec §16: the renderer and Preact must not share a node).
// graph.js finds its host by id (graph.js:244).
const TREE_MAX_ZOOM = 1.75;
// A wide tree (many tasks) is NOT shrunk to the pane: that put its 9px labels at
// 3-4px. It keeps TREE_MIN_ZOOM and the host scrolls sideways (overflow-x).
const TREE_MIN_ZOOM = 1.25;
// Drawn in a layout effect, before ListPane's (a parent's runs after its
// child's) puts the pane back at listMemory.scroll: drawn later, the pane held
// only the toolbar when its scroll was restored, and the restore came to 0.
function SvgTree({ snap, opts, deps }) {
  const host = useRef(null);
  useLayoutEffect(() => {
    renderTaskTreeGraph(snap.taskTree || [], snap.grantEdges || [], snap.tasks || [], statusColor, openTask, opts);
    // graph.js draws at 1:1 with 9-11px text. Grow it to the pane, between
    // TREE_MIN_ZOOM and TREE_MAX_ZOOM, so a desktop does not show a postage stamp.
    const svg = host.current && host.current.querySelector("svg");
    if (svg) {
      const w = Number(svg.getAttribute("width")) || 0;
      if (w) { svg.style.width = `max(${Math.round(w * TREE_MIN_ZOOM)}px, min(100%, ${Math.round(w * TREE_MAX_ZOOM)}px))`; svg.style.height = "auto"; }
    }
  }, deps);
  useLayoutEffect(() => {
    const el = host.current;
    restoreTreeScroll(treeMemory, el);
    return () => saveTreeScroll(treeMemory, el);
  }, []);
  // After every layout effect, so the node the caps audit points at wins over
  // the restored scroll.
  useEffect(() => {
    if (!opts.focusId || !host.current) return;
    const node = host.current.querySelector(`.tt-node[data-task-id="${opts.focusId}"]`);
    if (node) node.scrollIntoView({ block: "center", inline: "center" });
  }, [opts.focusId]);
  return html`<div id="task-tree-graph" class="tasks-tree-svg-host" ref=${host} aria-label="Task creator tree"></div>`;
}

function OutlineTree({ snap, opts }) {
  const nowMs = Date.now();
  const rows = outlineRows(snap.taskTree, snap.tasks, opts);
  useEffect(() => {
    if (!opts.focusId) return;
    const el = document.querySelector(`[data-tree-id="${opts.focusId}"]`);
    if (el) el.scrollIntoView({ block: "center" });
  }, [opts.focusId]);
  if (!rows.length) return html`<p class="tasks-empty">(no tasks)</p>`;
  return html`<div class="tasks-outline">
    ${rows.map((n) => {
      const r = n.task ? rowModel(n.task, nowMs, knownRepoPaths()) : null;
      const cls = `tasks-row tasks-outline-row${n.mark ? ` tasks-mark-${n.mark}` : ""}${n.focus ? " tasks-focus" : ""}`;
      return html`<button type="button" key=${n.id} class=${cls} data-tree-id=${n.id} style=${`--tasks-depth:${n.depth}`}
          onClick=${() => openTask(n.id)} disabled=${n.phantom}>
        <div class="kit-taskrow-line kit-taskrow-line1">
          ${n.depth ? html`<span aria-hidden="true">└</span>` : null}
          ${r ? html`<${Badge} tone=${r.status}>${r.status}<//>` : html`<${Badge} tone="info">${n.phantom ? "spawn される子" : "(gone)"}<//>`}
          ${r && r.lifecycle ? html`<${Badge} tone=${r.lifecycle.tone}>${r.lifecycle.text}<//>` : null}
          <span class="kit-taskrow-title kit-taskrow-grow">${n.orphan ? "† " : ""}${r ? r.title : ""}</span>
          ${n.mark ? html`<${Badge} tone=${n.mark === "dim" ? "muted" : "info"}>${n.mark}<//>` : null}
        </div>
        <div class="kit-taskrow-line kit-taskrow-line3">
          <span>${n.id.slice(0, 8)}</span>
          ${r && r.agent ? html`<span class="kit-taskrow-agent">${r.agent}</span>` : null}
          ${n.global ? html`<span class="kit-taskrow-warn">global ${n.global}</span>` : null}
          ${n.undrawn ? html`<span class="kit-taskrow-warn" title="id 指定の対象のうち「親のみ」で隠れているもの">+${n.undrawn} 非表示</span>` : null}
          ${n.offscreen ? html`<span class="kit-taskrow-warn">+${n.offscreen} 一覧外</span>` : null}
        </div>
      </button>`;
    })}
  </div>`;
}

// TreePanel: the controls and the tree. narrow picks the outline, unless the
// operator turned 図で表示 on (treeUsesSvg); the toggle shows only when narrow.
export function TreePanel({ narrow }) {
  const snap = useStore((s) => s.snap);
  const ui = useSlice(uiSlice);
  useEscape(!!(ui.reach || ui.whatIf || ui.around));
  if (!snap) return html`<p class="tasks-empty">読み込み中…</p>`;
  if (ui.around) return html`<div class="tasks-tree"><${InfluenceView} around=${ui.around} snap=${snap} /></div>`;
  let reach = null;
  if (ui.reach) {
    if (!(snap.tasks || []).some((t) => t.id === ui.reach.taskId)) {
      // A task that left the listing has no reach to draw (main.js:559-564).
      queueMicrotask(() => setUi({ reach: null }));
    } else {
      reach = harness.reachOf(ui.reach);
    }
  }
  const wi = ui.whatIf && ui.whatIf.result;
  const opts = {
    markBit: reach || wi ? 0 : ui.markBit,
    focusId: ui.focusId,
    reach,
    reachSel: ui.reach && reachSelection(reach, ui.reach.sel).sel,
    whatIf: wi && !wi.error ? new Set((wi.diffs || []).map((d) => d.id)) : null,
  };
  const view = { ...snap, ...treeSource(snap, ui) };
  const showMark = !reach && !wi;
  return html`<div class="tasks-tree">
    ${showMark || narrow ? html`<div class="tasks-tree-bar">
      ${showMark ? html`<${MarkSelect} value=${ui.markBit} />` : null}
      ${narrow ? html`<${Button} size="sm" pressed=${!!ui.treeDiagram} title="権限の付与の矢印も見るなら図で(横にスクロール)"
          onClick=${() => setUi({ treeDiagram: !ui.treeDiagram })}>🌳 図で表示<//>` : null}
    </div>` : null}
    ${reach ? html`<${ReachBar} reachMode=${ui.reach} reach=${reach} />` : null}
    ${ui.whatIf ? html`<${WhatIfPanel} wi=${ui.whatIf} />` : null}
    ${treeUsesSvg(narrow, ui.treeDiagram)
      ? html`<${SvgTree} snap=${view} opts=${opts} deps=${treeDrawDeps(snap, ui)} />`
      : html`<${OutlineTree} snap=${view} opts=${opts} />`}
  </div>`;
}
