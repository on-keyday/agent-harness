// The influence view: what acts on one task above it, what it acts on below.
// It takes the tree's place while ui.around is set. A tap on a task puts it in
// the middle; its detail opens from the middle card.
import { useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Badge } from "../kit/badge.js";
import { rowModel } from "../kit/task_row_model.js";
import { knownRepoPaths } from "../kernel/repo_label.js";
import { invoke } from "../kernel/intents.js";
import { harness } from "./bridge.js";
import { setUi } from "./state.js";
import { sideRows, recenter, goBack } from "./influence_model.js";

function TaskLine({ task, id }) {
  const r = task ? rowModel(task, Date.now(), knownRepoPaths()) : null;
  return html`<span class="tasks-inf-task">
    ${r ? html`<${Badge} tone=${r.status}>${r.status}<//>` : null}
    <span class="tasks-inf-title">${r ? r.title : "(gone)"}</span>
    <span class="tasks-inf-id">${id.slice(0, 8)}${r && r.agent ? ` ${r.agent}` : ""}</span>
  </span>`;
}

function Side({ name, side, tasks, open, toggle, onPick }) {
  const rows = sideRows(name, side, open);
  if (!rows.length) return html`<p class="tasks-empty">なし</p>`;
  const pick = (id) => html`<button type="button" key=${id} class="tasks-inf-pick" title="このタスクを中心にする"
      onClick=${() => onPick(id)}><${TaskLine} task=${tasks.get(id)} id=${id} /></button>`;
  const head = { finished: "終了済み", see: name === "by" ? "このタスクが見えるだけ" : "見えるだけで操作できない" };
  return html`<div class="tasks-inf-side">
    ${rows.map((r) => html`<div key=${r.key} class=${`tasks-inf-card tasks-inf-${r.kind}`}>
      ${r.kind === "task" ? null : html`<button type="button" class="tasks-inf-fold" aria-expanded=${String(r.open)}
          onClick=${() => toggle(r.key)}>${r.open ? "▾" : "▸"} ${head[r.kind]} ${r.ids.length} 件</button>`}
      ${r.open ? r.ids.map(pick) : null}
      ${r.links.map((l) => html`<div key=${l} class="tasks-inf-link">${l}</div>`)}
    </div>`)}
  </div>`;
}

export function InfluenceView({ around, snap }) {
  const [open, setOpen] = useState({});
  const inf = harness.influenceOf({ taskId: around.taskId });
  const tasks = new Map((snap.tasks || []).map((t) => [t.id, t]));
  const toggle = (key) => setOpen((o) => ({ ...o, [key]: !o[key] }));
  const onPick = (id) => { setOpen({}); setUi({ around: recenter(around, id) }); };
  const bar = html`<div class="tasks-tree-bar" role="status">
    <${Button} size="sm" disabled=${!around.trail.length} onClick=${() => { setOpen({}); setUi({ around: goBack(around) }); }}>← 前の中心<//>
    <span>影響の上下</span>
    <${Button} variant="ghost" size="sm" title="ツリーに戻る (Esc)" onClick=${() => setUi({ around: null })}>✕<//>
  </div>`;
  if (!inf) return html`<div>${bar}<p class="tasks-empty">${around.taskId.slice(0, 8)} は一覧に無い</p></div>`;
  return html`<div class="tasks-inf">
    ${bar}
    <h3 class="tasks-section-title">このタスクに影響を与える側 (${inf.by.count})</h3>
    <${Side} name="by" side=${inf.by} tasks=${tasks} open=${open} toggle=${toggle} onPick=${onPick} />
    <div class="tasks-inf-arrow" aria-hidden="true">▼</div>
    <div class="tasks-inf-card tasks-inf-center">
      <${TaskLine} task=${tasks.get(around.taskId)} id=${around.taskId} />
      ${inf.untargeted ? html`<div class="tasks-inf-link">相手がタスクでない権限: ${inf.untargeted}</div>` : null}
      <${Button} size="sm" onClick=${() => invoke("navigate", "task", around.taskId)}>詳細を開く<//>
    </div>
    <div class="tasks-inf-arrow" aria-hidden="true">▼</div>
    <h3 class="tasks-section-title">このタスクが影響を与える側 (${inf.on.count})</h3>
    <${Side} name="on" side=${inf.on} tasks=${tasks} open=${open} toggle=${toggle} onPick=${onPick} />
    ${snap.finishedOmitted ? html`<p class="tasks-note">一覧に読んでいない終了済みタスク ${snap.finishedOmitted} 件は含まない</p>` : null}
  </div>`;
}
