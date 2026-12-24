// 範囲を指定して承認… (`caps approve --scope-for`): the 権限 card's dialog that
// approves a task's bits with a range picked in the same act — the task's
// whole scope, ids picked from the task list, or its descendants — and, where
// the bits take one, a grant condition. The choice becomes the verb's
// argument line (approve_scope_model.js), parsed by the CLI's grammar in the
// bridge, so the browser holds no copy of the scope grammar. The task list is
// the listing as it was when the dialog opened.
import { useMemo, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Dialog } from "../kit/dialog.js";
import { getState } from "../kernel/store.js";
import { harness } from "./bridge.js";
import { capDefs } from "./state.js";
import { capsLabelOf } from "./caps_model.js";
import { TaskChecklist, ActionCondition, ToCondition, RunnerCondition, ShownRunnersCondition, AgentsCondition, StoresCondition } from "./authority.js";
import { APPROVE_RANGES, claimedByTask, approveScopeProblem, approveScopeTokens, approveConditionKind, rangeMask, approvesSpawn } from "./approve_scope_model.js";

const listedTasks = () => ((getState().snap && getState().snap.tasks) || []);

// ApproveScope: task (hex), mask (the bits approved), onDone(line) with the
// result line or the refusal, onClose.
export function ApproveScope({ task, mask, onDone, onClose }) {
  const defs = capDefs();
  const frozen = useMemo(listedTasks, []);
  const row = frozen.find((t) => t.id === task) || null;
  const claimed = useMemo(() => claimedByTask(defs, row), []);
  const [choice, setChoice] = useState({ range: "ids", ids: [], cond: "" });
  const set = (patch) => setChoice({ ...choice, ...patch });
  const problem = approveScopeProblem(defs, mask, claimed, choice);
  const kind = approveConditionKind(defs, rangeMask(defs, mask, claimed));
  const spawn = approvesSpawn(defs, rangeMask(defs, mask, claimed));
  const bits = capsLabelOf(defs, mask);
  const apply = async () => {
    if (problem) return;
    const tokens = approveScopeTokens(defs, task, mask, choice, claimed);
    onClose();
    let line;
    try {
      line = await harness.capsRequestDecide(tokens, true);
    } catch (e) {
      line = `caps approve ${task.slice(0, 8)}: ${(e && e.message) || e}`;
    }
    onDone(line);
  };
  return html`<${Dialog} open form size="lg" title=${`範囲を指定して承認 ${task.slice(0, 8)}`} onClose=${onClose}
      actions=${[
        html`<${Button} key="c" onClick=${onClose}>キャンセル<//>`,
        html`<${Button} key="a" variant="primary" disabled=${!!problem} onClick=${apply}>承認<//>`,
      ]}>
    <p>承認する bit: <code>${bits}</code></p>
    <p class="manage-note">task の今の scope: <code>${row ? row.scope : "(一覧にない)"}</code>${row && (row.scopeForSpecs || []).length ? html` +<code>${row.scopeForSpecs.join(" ")}</code>` : null}
      — 範囲は task の scope に絞り込みとして足される(task のほかの権限は変わらない)。</p>
    <div class="manage-radios" role="radiogroup" aria-label="承認する範囲">
      ${APPROVE_RANGES.map((r) => html`<label key=${r.key} class="manage-choice">
        <input type="radio" name="manage-approve-range" checked=${choice.range === r.key} onChange=${() => set({ range: r.key })} /><span>${r.label}</span></label>`)}
    </div>
    ${choice.range === "ids" && !spawn ? html`<${TaskChecklist} ids=${choice.ids} excludeId=${task} taskList=${frozen} onChange=${(ids) => set({ ids })} />` : null}
    ${choice.range !== "task" && kind === "to" ? html`<${ToCondition} cond=${choice.cond} onChange=${(cond) => set({ cond })} />` : null}
    ${choice.range !== "task" && kind === "runners" ? html`<${RunnerCondition} cond=${choice.cond} onChange=${(cond) => set({ cond })} />` : null}
    ${choice.range !== "task" && kind === "shown" ? html`<${ShownRunnersCondition} cond=${choice.cond} onChange=${(cond) => set({ cond })} />` : null}
    ${choice.range !== "task" && kind === "agents" ? html`<${AgentsCondition} cond=${choice.cond} spawn=${spawn} onChange=${(cond) => set({ cond })} />` : null}
    ${choice.range !== "task" && kind === "stores" ? html`<${StoresCondition} cond=${choice.cond} onChange=${(cond) => set({ cond })} />` : null}
    ${choice.range !== "task" && kind === "actions" ? html`<${ActionCondition} cond=${choice.cond} onChange=${(cond) => set({ cond })} />` : null}
    <p class="manage-echo"><code>caps approve ${approveScopeTokens(defs, task, mask, choice, claimed).join(" ")}</code></p>
    ${problem ? html`<p class="manage-warn" role="alert">${problem}</p>` : null}
  <//>`;
}
