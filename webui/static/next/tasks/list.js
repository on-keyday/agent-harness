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
import { isKey } from "../kit/keys.js";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { TaskRowBody } from "../kit/task_row.js";
import { rowModel } from "../kit/task_row_model.js";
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
  CHIPS, NEEDS_GROUP, searchTerms, filterTasks, parentCount, userOptions, chipCounts, chipLabelCount, capsRequestRows, groupsFrom, pinGroups, historyNote,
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

// TaskRow: the row (kit/task_row.js, the same one every task picker draws) as
// a button that opens the task.
function TaskRow({ r, selected, out }) {
  const cls = `tasks-row${selected ? " tasks-row-selected" : ""}${out ? " tasks-row-out" : ""}`;
  return html`<button type="button" class=${cls} title=${r.tooltip} data-task-id=${r.id}
      aria-current=${selected ? "true" : undefined} onClick=${() => invoke("navigate", "task", r.id)}>
    <${TaskRowBody} r=${r} />
    ${r.descendants ? html`<div class="tasks-descendants">└ 子孫 ${r.descendants} 件</div>` : null}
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
  const users = userOptions(tasks, ui.user);
  const onKey = (e) => {
    if (isKey(e) && hit.kind === "one") { e.preventDefault(); invoke("navigate", "task", hit.task.id); }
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
          title=${c === "needs" ? "介入待ちの task と、承認待ちの caps request(権限)の数" : undefined}
          onClick=${() => setUi({ chip: c })}>${CHIP_LABEL[c]} ${chipLabelCount(c, counts)}<//>`)}
      <${Button} size="sm" pressed=${ui.parents} title="親がいなくて子がいる task だけにする。一覧は親の行だけ、ツリーはその配下も出す"
          onClick=${() => setUi({ parents: !ui.parents })}>親のみ ${parentCount(tasks)}<//>
      ${users.length ? html`<select class="tasks-order" value=${ui.user} aria-label="ユーザーで絞り込み" onChange=${(e) => setUi({ user: e.currentTarget.value })}>
        ${users.map((u) => html`<option key=${u.value} value=${u.value}>${u.label}</option>`)}
      </select>` : null}
    </div>
    <div class="tasks-toolbar-line">
      <${Button} size="sm" pressed=${!ui.tree} onClick=${() => setUi({ tree: false, reach: null, whatIf: null, around: null })}>一覧<//>
      <${Button} size="sm" pressed=${ui.tree} onClick=${() => setUi({ tree: true })}>🌳 ツリー<//>
      <select class="tasks-order" value=${ui.order} aria-label="並び" title="並べ方 (state / repo / live は見出しで分ける)"
          onChange=${(e) => setUi({ order: e.currentTarget.value })}>
        ${ORDERS.map((o) => html`<option key=${o.value} value=${o.value}>${o.label}</option>`)}
      </select>
      <${Button} size="sm" needs="AttachSession" title="live な session をグリッドで見る" onClick=${() => invoke("openGridSet", { mode: "all" }).catch(() => {})}>▦ グリッド<//>
      <${Button} size="sm" needs="RestoreTasks" title="prune で忘れた task を見て、戻す" onClick=${() => setRestoreOpen(true)}>🗑 削除済み<//>
      <${Button} size="sm" needs="PruneTasks" title="終了済みの task を選んで忘れる" onClick=${() => setPruneOpen(true)}>🧹 整理<//>
    </div>
    <${PruneDialog} open=${pruneOpen} onClose=${() => setPruneOpen(false)} />
    <${RestoreDialog} open=${restoreOpen} onClose=${() => setRestoreOpen(false)} />
  </div>`;
}

// CapsRequestGroup heads the "needs you" list: the tasks waiting on a caps
// request, each opening 権限, where the request is approved or rejected.
function CapsRequestGroup({ rows, unread }) {
  if (unread) return html`<p class="tasks-note" role="status">caps request: 読めなかった(${unread}) — 権限 で確認</p>`;
  if (!rows.length) return null;
  return html`<section class="tasks-group tasks-capsreq">
    <div class="tasks-group-head">caps request (${rows.length} task)</div>
    ${rows.map((r) => html`<button key=${r.task} type="button" class="tasks-row tasks-capsreq-row" title=${`${r.task}: 権限 で承認 / 却下`}
        onClick=${() => invoke("navigate", "perms")}>
      🛡 <strong>${r.short}</strong> ${r.title} — 承認待ち <code>${r.bits}</code> → 権限
    </button>`)}
  </section>`;
}

// listRow: the row's model, with the descendant count 親のみ shows in place of
// the rows it hides.
function listRow(t, ui, nowMs) {
  const r = rowModel(t, nowMs, knownRepoPaths());
  return ui.parents ? { ...r, descendants: t.parentDescendants || 0 } : r;
}

function Groups({ groups, byId, admitted, selectedId, ui, nowMs }) {
  const toggle = (label) => setUi({ collapsed: { ...ui.collapsed, [label]: !ui.collapsed[label] } });
  const model = (t) => listRow(t, ui, nowMs);
  return groups.map((g) => {
    const closed = !!(g.label && ui.collapsed[g.label]);
    return html`<section key=${g.label || "-"} class="tasks-group">
      ${g.label ? html`<button type="button" class="tasks-group-head" aria-expanded=${String(!closed)} onClick=${() => toggle(g.label)}>
        <span aria-hidden="true">${closed ? "▶" : "▼"}</span>${g.label} (${g.ids.length})</button>` : null}
      ${closed ? null : g.ids.map((id) => {
        const t = byId.get(id);
        return t ? html`<${TaskRow} key=${id} r=${model(t)} selected=${id === selectedId} out=${!admitted.has(id)} />` : null;
      })}
    </section>`;
  });
}

// ListPane: everything above the rows, and the rows.
export function ListPane({ selectedId, narrow }) {
  const snap = useStore((s) => s.snap);
  const asks = useStore((s) => s.capsReq);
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
  const admittedList = filterTasks(tasks, { chip: ui.chip, terms: searchTerms(ui.search), needsIds, parents: ui.parents, user: ui.user });
  const admitted = new Set(admittedList.map((t) => t.id));
  const fresh = ui.order === "state" ? groupsFrom(state.map((g) => ({ group: g.label, ids: g.ids })), admittedList) : order(ui.order, admittedList);

  // Re-sort only on an explicit act (IA §4.3): the page's first draw, a
  // change of order / chip / search / 親のみ, or the bar below.
  const key = `${ui.order}|${ui.chip}|${ui.search}|${ui.parents}|${ui.user}|${allFinished}`;
  if (!listMemory.pin || listMemory.pin.key !== key) listMemory.pin = { key, groups: fresh };
  const pinned = pinGroups(listMemory.pin.groups, fresh, new Set(tasks.map((t) => t.id)));
  listMemory.shown = pinned.groups.flatMap((g) => g.ids).map((id) => listRow(byId.get(id), ui, nowMs));
  const resort = () => { listMemory.pin = { key, groups: fresh }; force((n) => n + 1); };
  const note = historyNote(allFinished, snap.finishedOmitted || 0);
  const capsRows = ui.chip === "needs" ? capsRequestRows(asks, byId, (t) => rowModel(t, nowMs, knownRepoPaths()).title) : [];
  const capsUnread = ui.chip === "needs" && asks?.known === false ? asks.error : "";

  return html`<div class="tasks-list-pane" ref=${pane}>
    <${Toolbar} ui=${ui} counts=${chipCounts(tasks, needsIds, asks)} snap=${snap} tasks=${tasks} allFinished=${allFinished} />
    ${ui.tree
      ? html`<${TreePanel} narrow=${narrow} />`
      : html`
        ${pinned.moved || pinned.added ? html`<${Button} class="tasks-resort" onClick=${resort}>
          ▲ 並べ直す — 移動 ${pinned.moved} 件・新しい task ${pinned.added} 件<//>` : null}
        <${CapsRequestGroup} rows=${capsRows} unread=${capsUnread} />
        ${!tasks.length ? html`<p class="tasks-empty">(none)</p>`
          : !listMemory.shown.length ? (capsRows.length ? null : html`<p class="tasks-empty">(no matching tasks)</p>`)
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
  // With no task picked there is no detail to place, so the list takes the
  // whole width instead of leaving a column that says "pick a task". The tree
  // wants the width too, not a 420px list column: with the tree on it takes
  // the left and the detail is 420px.
  const tree = !!ui.tree;
  const cls = `tasks-screen tasks-screen-wide${!taskId ? " tasks-screen-alone" : tree ? " tasks-screen-tree" : ""}`;
  return html`<div class=${cls}>
    <${ListPane} selectedId=${taskId} narrow=${false} />
    ${taskId ? html`<${TaskDetail} taskId=${taskId} onClose=${() => invoke("navigate", "tasks")} />` : null}
  </div>`;
}
