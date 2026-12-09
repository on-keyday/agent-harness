// The task list (IA §4): search and chips, the order, the state groups, the
// 3-line rows that hold still until the operator re-sorts (§4.3, DECIDED U2 =
// A), the tree, and — on a wide screen — the detail beside it (§9 W1,
// PROPOSED).
//
// Rows are drawn by key from the snapshot, so a poll changes a row's text in
// place and never rebuilds the list (the old page emptied it with innerHTML
// on every poll, main.js:8526).
import { knownRepoPaths } from "../kernel/repo_label.js";
import { useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Badge } from "../kit/badge.js";
import { useStore, useSlice } from "../kernel/use_store.js";
import { invoke } from "../kernel/intents.js";
import { poll } from "../kernel/runtime.js";
import { RestoreDialog } from "./restore.js";
import { PruneDialog } from "./prune.js";
import { NARROW_QUERY } from "../kernel/views.js";
import { resolveTaskIdInput } from "../kernel/classic.js";
import { harness } from "./bridge.js";
import { uiSlice, setUi, listMemory, ORDERS } from "./state.js";
import {
  CHIPS, NEEDS_GROUP, searchTerms, filterTasks, chipCounts, groupsFrom, pinGroups, rowModel, historyNote,
} from "./list_model.js";
import { TreePanel } from "./tree.js";
import { TaskDetail } from "./detail.js";

export function useNarrow() {
  const mq = globalThis.matchMedia ? matchMedia(NARROW_QUERY) : null;
  const [narrow, setNarrow] = useState(mq ? mq.matches : false);
  useEffect(() => {
    if (!mq) return undefined;
    const on = () => setNarrow(mq.matches);
    mq.addEventListener("change", on);
    return () => mq.removeEventListener("change", on);
  }, []);
  return narrow;
}

const CHIP_LABEL = { needs: "needs you", active: "Active", finished: "Finished", all: "All" };

// order: harness.orderTasks over ids, as groups. null (wasm not ready, an
// unknown mode) keeps the ids' order.
function order(mode, tasks) {
  let answer = null;
  try { answer = harness.orderTasks(mode, tasks.map((t) => t.id)); } catch (_) { answer = null; }
  return groupsFrom(answer, tasks);
}

function TaskRow({ r, selected, out }) {
  const cls = `tasks-row${selected ? " tasks-row-selected" : ""}${out ? " tasks-row-out" : ""}`;
  return html`<button type="button" class=${cls} title=${r.tooltip} data-task-id=${r.id}
      aria-current=${selected ? "true" : undefined} onClick=${() => invoke("navigate", "task", r.id)}>
    <div class="tasks-line">
      <${Badge} tone=${r.status}>${r.status}<//>
      ${r.lifecycle ? html`<${Badge} tone=${r.lifecycle.tone} title=${r.lifecycle.title}>${r.lifecycle.text}<//>` : null}
      ${r.program ? html`<${Badge} tone=${r.program.tone} title=${r.program.title}>${r.program.text}<//>` : null}
      <span class="tasks-title tasks-grow">${r.title}</span>
      ${r.activity ? html`<${Badge} tone="neutral">${r.activity}<//>` : null}
      ${r.agent ? html`<span class="tasks-agent">${r.agent}</span>` : null}
    </div>
    <div class="tasks-line tasks-line2">
      <span class=${`tasks-grow${r.line2Kind === "cleared" || r.line2Kind === "title" ? " tasks-dim" : ""}`}>${r.line2}</span>
      ${r.age ? html`<span class="tasks-dim">${r.age}</span>` : null}
    </div>
    <div class="tasks-line tasks-line3">
      <span>${r.id8}</span><span>${r.kind}</span><span>from=${r.origin}</span>
      ${r.heldFor ? html`<span class="tasks-warn">held_for=${r.heldFor}</span>` : null}
      ${r.err ? html`<span class="tasks-err tasks-grow">err=${r.err}</span>` : null}
    </div>
  </button>`;
}

function Toolbar({ ui, counts, snap, tasks, allFinished }) {
  const hit = ui.search.trim() ? resolveTaskIdInput(ui.search, tasks) : { kind: "empty" };
  const looksId = /^[0-9a-f]{4,32}$/i.test(ui.search.trim());
  // Not listed is not "no such task" while the bound cuts the history
  // (main.js:7523-7528).
  const canWiden = hit.kind === "none" && looksId && !allFinished && (snap.finishedOmitted || 0) > 0;
  const [restoreOpen, setRestoreOpen] = useState(false);
  const [pruneOpen, setPruneOpen] = useState(false);
  const onKey = (e) => {
    if (e.key === "Enter" && hit.kind === "one") { e.preventDefault(); invoke("navigate", "task", hit.task.id); }
  };
  return html`<div class="tasks-toolbar">
    <div class="tasks-toolbar-line">
      <input class="tasks-search" type="search" placeholder="検索 / id(空白区切りで AND)" value=${ui.search}
        aria-label="タスクを検索" onInput=${(e) => setUi({ search: e.currentTarget.value })} onKeyDown=${onKey} />
      <${Button} variant="primary" title="新規作成" onClick=${() => invoke("navigate", "compose")}>＋ 新規<//>
    </div>
    ${hit.kind === "one" ? html`<div class="tasks-open-id">id が一致:
        <${Button} size="sm" onClick=${() => invoke("navigate", "task", hit.task.id)}>開く ${hit.task.id.slice(0, 8)}<//></div>` : null}
    ${hit.kind === "many" && looksId ? html`<div class="tasks-open-id">${hit.tasks.length} 件の id が一致(下の一覧)</div>` : null}
    ${canWiden ? html`<div class="tasks-open-id">一覧に無い。終了 task は新しい 100 件まで:
        <${Button} size="sm" onClick=${() => poll.setAllFinished(true)}>終了 task をすべて読んで探す<//></div>` : null}
    <div class="tasks-toolbar-line" role="group" aria-label="状態で絞り込み">
      ${CHIPS.map((c) => html`<${Button} key=${c} size="sm" pressed=${ui.chip === c}
          onClick=${() => setUi({ chip: c })}>${CHIP_LABEL[c]} ${counts[c]}<//>`)}
    </div>
    <div class="tasks-toolbar-line">
      <${Button} size="sm" pressed=${!ui.tree} onClick=${() => setUi({ tree: false, reach: null, whatIf: null })}>一覧<//>
      <${Button} size="sm" pressed=${ui.tree} onClick=${() => setUi({ tree: true })}>🌳 ツリー<//>
      <select class="tasks-order" value=${ui.order} aria-label="並び" title="並べ方 (state / repo / live は見出しで分ける)"
          onChange=${(e) => setUi({ order: e.currentTarget.value })}>
        ${ORDERS.map((o) => html`<option key=${o.value} value=${o.value}>${o.label}</option>`)}
      </select>
      <${Button} size="sm" title="live な session をグリッドで見る" onClick=${() => invoke("openGridSet", { mode: "all" }).catch(() => {})}>▦ グリッド<//>
      <${Button} size="sm" title="prune で忘れた task を見て、戻す" onClick=${() => setRestoreOpen(true)}>🗑 削除済み<//>
      <${Button} size="sm" title="終了済みの task を選んで忘れる" onClick=${() => setPruneOpen(true)}>🧹 整理<//>
    </div>
    <${PruneDialog} open=${pruneOpen} onClose=${() => setPruneOpen(false)} />
    <${RestoreDialog} open=${restoreOpen} onClose=${() => setRestoreOpen(false)} />
  </div>`;
}

function Groups({ groups, byId, admitted, selectedId, ui, nowMs }) {
  const toggle = (label) => setUi({ collapsed: { ...ui.collapsed, [label]: !ui.collapsed[label] } });
  return groups.map((g) => {
    const closed = !!(g.label && ui.collapsed[g.label]);
    return html`<section key=${g.label || "-"} class="tasks-group">
      ${g.label ? html`<button type="button" class="tasks-group-head" aria-expanded=${String(!closed)} onClick=${() => toggle(g.label)}>
        <span aria-hidden="true">${closed ? "▶" : "▼"}</span>${g.label} (${g.ids.length})</button>` : null}
      ${closed ? null : g.ids.map((id) => {
        const t = byId.get(id);
        return t ? html`<${TaskRow} key=${id} r=${rowModel(t, nowMs, knownRepoPaths())} selected=${id === selectedId} out=${!admitted.has(id)} />` : null;
      })}
    </section>`;
  });
}

// ListPane: everything above the rows, and the rows.
export function ListPane({ selectedId, narrow }) {
  const snap = useStore((s) => s.snap);
  const allFinished = useStore((s) => s.allFinished);
  const ui = useSlice(uiSlice);
  const [, force] = useState(0);
  const pane = useRef(null);

  // Return to where the list was (IA §4.3: back from a detail keeps the
  // order and the scroll).
  useLayoutEffect(() => {
    if (!snap) return undefined;
    const el = narrow ? document.scrollingElement : pane.current;
    if (el) el.scrollTop = listMemory.scroll;
    return () => { if (el) listMemory.scroll = el.scrollTop; };
  }, [!!snap, narrow]);

  if (!snap) return html`<p class="tasks-empty">読み込み中…</p>`;
  const tasks = snap.tasks || [];
  const nowMs = Date.now();
  const byId = new Map(tasks.map((t) => [t.id, t]));
  const state = order("state", tasks);
  const needsIds = new Set((state.find((g) => g.label === NEEDS_GROUP) || { ids: [] }).ids);
  const admittedList = filterTasks(tasks, { chip: ui.chip, terms: searchTerms(ui.search), needsIds });
  const admitted = new Set(admittedList.map((t) => t.id));
  const fresh = ui.order === "state" ? groupsFrom(state.map((g) => ({ group: g.label, ids: g.ids })), admittedList) : order(ui.order, admittedList);

  // Re-sort only on an explicit act (IA §4.3): the page's first draw, a
  // change of order / chip / search, or the bar below.
  const key = `${ui.order}|${ui.chip}|${ui.search}|${allFinished}`;
  if (!listMemory.pin || listMemory.pin.key !== key) listMemory.pin = { key, groups: fresh };
  const pinned = pinGroups(listMemory.pin.groups, fresh, new Set(tasks.map((t) => t.id)));
  listMemory.shown = pinned.groups.flatMap((g) => g.ids).map((id) => rowModel(byId.get(id), nowMs, knownRepoPaths()));
  const resort = () => { listMemory.pin = { key, groups: fresh }; force((n) => n + 1); };
  const note = historyNote(allFinished, snap.finishedOmitted || 0);

  return html`<div class="tasks-list-pane" ref=${pane}>
    <${Toolbar} ui=${ui} counts=${chipCounts(tasks, needsIds)} snap=${snap} tasks=${tasks} allFinished=${allFinished} />
    ${ui.tree
      ? html`<${TreePanel} narrow=${narrow} />`
      : html`
        ${pinned.moved || pinned.added ? html`<${Button} class="tasks-resort" onClick=${resort}>
          ▲ 並べ直す — 移動 ${pinned.moved} 件・新しい task ${pinned.added} 件<//>` : null}
        ${!tasks.length ? html`<p class="tasks-empty">(none)</p>`
          : !listMemory.shown.length ? html`<p class="tasks-empty">(no matching tasks)</p>`
          : html`<${Groups} groups=${pinned.groups} byId=${byId} admitted=${admitted} selectedId=${selectedId} ui=${ui} nowMs=${nowMs} />`}
        <div class="tasks-note"><span>${note.text}</span>
          <${Button} size="sm" onClick=${() => poll.setAllFinished(!allFinished)}>${note.button}<//></div>`}
  </div>`;
}

// TasksScreen: the list alone, the detail alone (narrow), or both (wide).
export function TasksScreen({ taskId }) {
  const narrow = useNarrow();
  const ui = useSlice(uiSlice);
  if (narrow) {
    return taskId ? html`<${TaskDetail} taskId=${taskId} />` : html`<${ListPane} narrow />`;
  }
  // The tree wants the width, not a 420px list column: with the tree on it
  // takes the left (all of it until a task is picked) and the detail is 420px.
  const tree = !!ui.tree;
  const cls = `tasks-screen tasks-screen-wide${tree ? (taskId ? " tasks-screen-tree" : " tasks-screen-tree-alone") : ""}`;
  return html`<div class=${cls}>
    <${ListPane} selectedId=${taskId} narrow=${false} />
    ${taskId ? html`<${TaskDetail} taskId=${taskId} />` : tree ? null : html`<p class="tasks-pick">タスクを選ぶと、ここに詳細と操作が出る</p>`}
  </div>`;
}
