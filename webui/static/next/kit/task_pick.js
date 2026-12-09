// TaskPick: every place a task is picked — an authority's target tasks, a
// runner's bind, 整理, a new parent — picks through this one part, with the
// task tab's row (kit/task_row.js), a search box and the state chips
// (kit/task_pick_model.js holds the rules).
//
// Props:
//   tasks    — the listing (snapshot tasks), in the order to draw
//   value    — the picked ids; onChange(ids) gets the next array
//   mode     — "check" (any number) or "radio" (one)
//   exclude  — an id never offered
//   filter   — optional predicate: what this place offers at all. With one,
//              the state chips are not drawn (the place already chose).
//   frozen   — draw the listing as it was when the part was mounted (a dialog
//              opens it): a poll does not move rows under the cursor
//              (main.js:8503-8506)
//   compact  — the row without its middle line (kit/task_row.js)
//   boxed    — the rows scroll in a box of their own (a list nested in a form)
//   marks    — {id: text}: a badge after that task's row ("現在の親")
//   tools    — more buttons for the bar (整理's 「7 日より前を選ぶ」)
//   label    — what the search box searches, for its aria-label
import { useId, useMemo, useState } from "preact/hooks";
import { html } from "./html.js";
import { Button } from "./button.js";
import { Badge } from "./badge.js";
import { TaskRowBody } from "./task_row.js";
import { rowModel } from "./task_row_model.js";
import { PICK_CHIPS, PICK_CHIP_LABEL, pickModel, togglePick, addPicks } from "./task_pick_model.js";

export function TaskPick({
  tasks, value, onChange, mode = "check", exclude = "", filter = null, frozen = false,
  compact = false, boxed = false, marks = {}, tools = null, label = "タスクを検索",
}) {
  const name = useId();
  const fixed = useMemo(() => tasks || [], []);
  const list = frozen ? fixed : (tasks || []);
  const [text, setText] = useState("");
  const [chip, setChip] = useState("all");
  const m = pickModel({ tasks: list, value, text, chip, exclude, filter });
  const picked = new Set(value || []);
  const nowMs = Date.now();
  const repoPaths = list.map((t) => t.repoPath).filter(Boolean);
  const set = (id, on) => onChange(togglePick(value, id, on, mode));
  const type = mode === "radio" ? "radio" : "checkbox";
  const control = (id) => html`<input type=${type} name=${mode === "radio" ? name : undefined}
    checked=${picked.has(id)} onChange=${(e) => set(id, e.currentTarget.checked)} />`;
  const nothing = !m.rows.length && !m.unknown.length;

  return html`<div class="kit-pick">
    <input class="kit-pick-search" type="search" placeholder="検索 / id(空白区切りで AND)" value=${text}
      aria-label=${label} onInput=${(e) => setText(e.currentTarget.value)} />
    <div class="kit-pick-bar">
      ${filter ? null : html`<span class="kit-pick-chips" role="group" aria-label="状態で絞り込み">
        ${PICK_CHIPS.map((c) => html`<${Button} key=${c} size="sm" pressed=${chip === c}
          onClick=${() => setChip(c)}>${PICK_CHIP_LABEL[c]} ${m.counts[c]}<//>`)}
      </span>`}
      ${mode === "check" ? html`<${Button} size="sm" disabled=${!m.shownIds.length} onClick=${() => onChange(addPicks(value, m.shownIds))}>表示中をすべて選ぶ<//>
        <${Button} size="sm" disabled=${!picked.size} onClick=${() => onChange([])}>選択を外す<//>` : null}
      ${tools}
    </div>
    ${m.narrowed ? html`<p class="kit-pick-note">${m.rows.length} 件 / 全 ${m.counts.all} 件(選択済みは常に表示)</p>` : null}
    ${nothing ? html`<p class="kit-pick-note">${m.counts.all ? "一致するタスクはありません" : "(タスクなし)"}</p>` : null}
    <div class=${`kit-pick-list${boxed ? " kit-pick-list-boxed" : ""}`} role=${mode === "radio" ? "radiogroup" : "group"} aria-label=${label}>
      ${m.rows.map((t) => html`<label key=${t.id} class=${`kit-pick-row${picked.has(t.id) ? " kit-pick-row-on" : ""}`} title=${`${t.id}\n${t.repoPath || ""}`}>
        ${control(t.id)}
        <${TaskRowBody} r=${rowModel(t, nowMs, repoPaths)} compact=${compact} />
        ${marks[t.id] ? html`<span class="kit-pick-mark"><${Badge} tone="info">${marks[t.id]}<//></span>` : null}
      </label>`)}
      ${m.unknown.map((id) => html`<label key=${id} class="kit-pick-row kit-pick-row-on" title=${id}>
        ${control(id)}
        <div class="kit-taskrow"><div class="kit-taskrow-line">
          <code>${id.slice(0, 8)}</code> <span class="kit-taskrow-warn">(不明なタスク)</span>
        </div></div>
      </label>`)}
    </div>
  </div>`;
}
