// TaskRowBody: one task as the task tab draws it (IA §4.1) — the state,
// lifecycle and program badges, the title, activity and agent; then what it
// is doing now and since when; then id8, kind, from, tok, held_for and err. r is
// kit/task_row_model.js rowModel's answer. The caller wraps it: the task list
// in a button that opens the task, kit/task_pick.js in a checkbox or radio.
//
// compact drops the middle line (what the task is doing now), for a list
// nested where the height is short; the state badges and the id line stay.
import { html } from "./html.js";
import { Badge } from "./badge.js";

export function TaskRowBody({ r, compact = false }) {
  return html`<div class=${`kit-taskrow${compact ? " kit-taskrow-compact" : ""}`}>
    <div class="kit-taskrow-line kit-taskrow-line1">
      <${Badge} tone=${r.status}>${r.status}<//>
      ${r.lifecycle ? html`<${Badge} tone=${r.lifecycle.tone} title=${r.lifecycle.title}>${r.lifecycle.text}<//>` : null}
      ${r.program ? html`<${Badge} tone=${r.program.tone} title=${r.program.title}>${r.program.text}<//>` : null}
      <span class="kit-taskrow-title kit-taskrow-grow">${r.title}</span>
      ${r.activity ? html`<${Badge} tone="neutral">${r.activity}<//>` : null}
      ${r.agent ? html`<span class="kit-taskrow-agent">${r.agent}</span>` : null}
    </div>
    ${compact ? null : html`<div class="kit-taskrow-line kit-taskrow-line2">
      <span class=${`kit-taskrow-grow${r.line2Kind === "cleared" || r.line2Kind === "title" ? " kit-taskrow-dim" : ""}`}>${r.line2}</span>
      ${r.age ? html`<span class="kit-taskrow-dim">${r.age}</span>` : null}
    </div>`}
    <div class="kit-taskrow-line kit-taskrow-line3">
      <span>${r.id8}</span><span>${r.kind}</span><span>from=${r.origin}</span>
      ${r.owner ? html`<span>user=${r.owner}</span>` : null}
      ${r.tokens ? html`<span title="使った token の合計">tok=${r.tokens}</span>` : null}
      ${r.heldFor ? html`<span class="kit-taskrow-warn">held_for=${r.heldFor}</span>` : null}
      ${r.err ? html`<span class="kit-taskrow-err kit-taskrow-grow">err=${r.err}</span>` : null}
    </div>
  </div>`;
}
