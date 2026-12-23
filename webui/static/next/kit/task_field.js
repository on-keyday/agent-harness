// TaskField: the one task a view works on (Files, Git, a raw connection),
// drawn as the task tab draws it (kit/task_row.js), so what is on screen says
// whose it is, with a button that opens kit/task_pick.js to change it.
// TaskPickDialog is that dialog alone, for a place that adds a task.
//
// A task is not offered as a <select> anywhere: an option holds one line of
// text, and each place wrote a different one (kernel/ratchet_test.mjs).
import { useState } from "preact/hooks";
import { html } from "./html.js";
import { Button } from "./button.js";
import { Dialog } from "./dialog.js";
import { TaskPick } from "./task_pick.js";
import { TaskRowBody } from "./task_row.js";
import { rowModel } from "./task_row_model.js";

// onPick(id): one tap picks and closes. filter / exclude: TaskPick's.
export function TaskPickDialog({ open, onClose, onPick, tasks, value = "", title = "タスクを選択", filter = null }) {
  return html`<${Dialog} open=${open} size="md" title=${title} onClose=${onClose}>
    <${TaskPick} tasks=${tasks} mode="radio" frozen filter=${filter} value=${value ? [value] : []}
      onChange=${(ids) => { onClose(); if (ids[0]) onPick(ids[0]); }} />
  <//>`;
}

export function TaskField({ tasks, value, onChange, label = "対象 task", filter = null }) {
  const [open, setOpen] = useState(false);
  const list = tasks || [];
  const t = value ? list.find((x) => x.id === value) : null;
  return html`<div class="kit-taskfield" role="group" aria-label=${label}>
    <span class="kit-field-label">${label}</span>
    <div class="kit-taskfield-box">
      <div class="kit-taskfield-task" title=${t ? `${t.id}\n${t.repoPath || ""}` : value || ""}>
        ${t ? html`<${TaskRowBody} r=${rowModel(t, Date.now(), list.map((x) => x.repoPath).filter(Boolean))} />`
          : value ? html`<span><code>${value.slice(0, 8)}</code> <span class="kit-taskrow-warn">(不明なタスク)</span></span>`
            : html`<span class="kit-pick-note">まだ選ばれていません</span>`}
      </div>
      <${Button} size="sm" variant=${value ? undefined : "primary"} onClick=${() => setOpen(true)}>${value ? "変更" : "タスクを選択"}<//>
    </div>
    <${TaskPickDialog} open=${open} onClose=${() => setOpen(false)} onPick=${onChange} tasks=${list} value=${value} filter=${filter} title=${label} />
  </div>`;
}
