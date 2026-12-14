// The task detail's authority dialogs (manage:#49-52; tasks:C27-C30):
// 🔑 caps/scope 再付与 and 🔮 プレビュー (one dialog, two modes), ⇄ 親タスク変更,
// ✎ 名前を変える (kit's text dialog, in place of the old native prompt).
//
// The re-grant opens SEEDED with every half the task holds and writes back
// what it shows (regrant_model.js; architecture spec §8 item 9). Its task
// lists are the listing as it was when the dialog opened: a poll does not
// reorder rows under the operator's cursor (main.js:8503-8506).
import { useMemo, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Dialog, askText } from "../kit/dialog.js";
import { TaskPick } from "../kit/task_pick.js";
import { getState } from "../kernel/store.js";
import { invoke } from "../kernel/intents.js";
import { harness } from "./bridge.js";
import { report, errorText, capDefs, scopeSpec } from "./state.js";
import { regrantSeed, limitsNowLine, regrantRequest, regrantResultLine, regrantScheduleOpening, whatIfRequest, setParentLine } from "./regrant_model.js";
import { AuthorityBlock, Check } from "./authority.js";
import { levelView } from "../kernel/task_level.js";
import { openManageDialog, registerDialogKind } from "./layer.js";

const listedTasks = () => ((getState().snap && getState().snap.tasks) || []);

function Regrant({ task, whatIf, initial, onClose }) {
  const defs = capDefs();
  const opened = useMemo(() => regrantSeed(defs, task), []);
  const frozen = useMemo(listedTasks, []);
  // The level rides on the task row the dialog was opened with.
  const lv = useMemo(() => levelView(task), []);
  const nowLine = limitsNowLine(task, lv);
  const [edited, setEdited] = useState(() => (initial ? initial.edited : regrantSeed(defs, task)));
  const [cascade, setCascade] = useState(initial ? initial.cascade : false);
  const [keepConns, setKeepConns] = useState(initial ? initial.keepConns : false);
  const [mode, setMode] = useState(initial ? initial.mode : "set");
  // The schedule the task is bound to: "also" | "task" ("" when it is bound to
  // none). Shown only when something would be sent.
  const [schedule, setSchedule] = useState(initial && initial.schedule ? initial.schedule : regrantScheduleOpening(task));
  const [err, setErr] = useState("");
  const spawn = whatIf && mode === "spawn";

  const preview = () => {
    setErr("");
    let result;
    try {
      result = harness.whatIf(whatIfRequest(defs, task, opened, edited, { spawn, cascade }, scopeSpec));
    } catch (e) { setErr(errorText(e)); return; }
    onClose();
    // Looking before applying costs no re-entry: ↩ reopens this dialog as left.
    const reopen = () => openManageDialog("regrant", { task, whatIf, initial: { edited, cascade, keepConns, mode, schedule } });
    invoke("showWhatIf", result, { what: spawn ? "spawn" : "caps set", reopen }).catch((e) => report(errorText(e), "error"));
  };
  const apply = async () => {
    setErr("");
    let r;
    try {
      r = regrantRequest(defs, task, opened, edited, { cascade, keepConns, schedule: task.scheduleId ? schedule : "" }, scopeSpec);
    } catch (e) { setErr(errorText(e)); return; }
    onClose();
    try {
      const res = await harness.setCaps(r.req);
      report(regrantResultLine(defs, r, res));
      invoke("refreshSnapshot").catch(() => {});
    } catch (e) {
      report(`caps set failed: ${errorText(e)}`, "error");
    }
  };
  return html`<${Dialog} open form size="lg" title=${`${whatIf ? "プレビュー" : "caps/scope 再付与"} ${task.id.slice(0, 8)}`} onClose=${onClose}
      actions=${[
        html`<${Button} key="c" onClick=${onClose}>キャンセル<//>`,
        html`<${Button} key="p" title="ツリーに差分を描く。何も送らない" onClick=${preview}>プレビュー<//>`,
        ...(whatIf ? [] : [html`<${Button} key="a" variant="primary" onClick=${apply}>適用<//>`]),
      ]}>
    ${whatIf ? html`<div class="manage-radios" role="radiogroup" aria-label="プレビューの対象">
      <label class="manage-choice"><input type="radio" name="manage-regrant-mode" checked=${mode === "set"} onChange=${() => setMode("set")} /><span>このタスクに caps set</span></label>
      <label class="manage-choice"><input type="radio" name="manage-regrant-mode" checked=${mode === "spawn"} onChange=${() => { setMode("spawn"); setCascade(false); }} /><span>このタスクが子を spawn</span></label>
    </div>` : null}
    ${!whatIf && task.scheduleId ? html`<div class="manage-radios" role="radiogroup" aria-label="スケジュール">
      <p class="manage-note">スケジュール ${task.scheduleId.slice(0, 8)} に紐づいている(発火のたびにその grant で上書きされる):</p>
      <label class="manage-choice"><input type="radio" name="manage-regrant-sched" checked=${schedule === "also"} onChange=${() => setSchedule("also")} /><span>スケジュールの grant にも書く(--also-schedule)</span></label>
      <label class="manage-choice"><input type="radio" name="manage-regrant-sched" checked=${schedule === "task"} onChange=${() => setSchedule("task")} /><span>このタスクだけ(--task-only・次の発火で置き換わる)</span></label>
    </div>` : null}
    <${AuthorityBlock} value=${edited} onChange=${setEdited} excludeId=${task.id} taskList=${frozen} limitsNow=${nowLine ? { text: nowLine, help: lv.help } : null}
      parts=${{ overrides: true, deleg: true, limits: true }} />
    <p class="manage-note">絞り込みの行には今の設定が入っている。行を消すとその絞り込みも消える(scope と一緒に書き込まれるため)。委譲の上限と spawn の上限は、変えたときだけ送る。</p>
    <${Check} checked=${cascade} disabled=${spawn} onChange=${setCascade}>--cascade(子孫の caps/scope も締める)<//>
    ${whatIf ? null : html`<${Check} checked=${keepConns} onChange=${setKeepConns}>--keep-conns(対象の既存接続を切らない)<//>`}
    ${err ? html`<p class="manage-warn" role="alert">${err}</p>` : null}
  <//>`;
}
registerDialogKind("regrant", Regrant);

// Parent: root, swap, or a task picked from kit's task picker (radio), the
// listing frozen at open.
function Parent({ task, onClose }) {
  const current = task.createdById || "";
  const [pick, setPick] = useState(current || "root");
  const rows = useMemo(listedTasks, []);
  const apply = async () => {
    onClose();
    const req = { taskId: task.id };
    if (pick === "swap") req.swap = true;
    else if (pick !== "root") req.parentId = pick;
    try {
      report(setParentLine(task.id, req.swap === true, await harness.setParent(req)));
      invoke("refreshSnapshot").catch(() => {});
    } catch (e) {
      report(`set-parent failed: ${errorText(e)}`, "error");
    }
  };
  const radio = (value, text) => html`<label key=${value} class="manage-choice">
    <input type="radio" name="manage-parent" checked=${pick === value} onChange=${() => setPick(value)} /><span>${text}</span></label>`;
  return html`<${Dialog} open form size="md" title=${`親タスク変更 ${task.id.slice(0, 8)}`} onClose=${onClose}
      actions=${[html`<${Button} key="c" onClick=${onClose}>キャンセル<//>`, html`<${Button} key="a" variant="primary" onClick=${apply}>適用<//>`]}>
    <div class="manage-radios" role="radiogroup" aria-label="親を持たない">
      ${radio("root", "(root — 親から切り離す)")}
      ${current ? radio("swap", `(swap with ${current.slice(0, 8)} — 入れ替えて自分が親になる)`) : null}
    </div>
    <${TaskPick} tasks=${rows} mode="radio" exclude=${task.id} label="親にするタスクを検索"
      value=${pick === "root" || pick === "swap" ? [] : [pick]} onChange=${(ids) => setPick(ids[0] || "root")}
      marks=${current ? { [current]: "現在の親" } : {}} />
  <//>`;
}
registerDialogKind("parent", Parent);

export function openRegrant(task, opts) {
  return openManageDialog("regrant", { task, whatIf: !!(opts && opts.whatIf) });
}

export function openParent(task) {
  return openManageDialog("parent", { task });
}

// renameTask: `session rename` (empty clears the name).
export async function renameTask(task) {
  const name = await askText({ title: `名前 ${task.id.slice(0, 8)}`, message: "空にすると名前を消す", defaultValue: task.name || "", confirmLabel: "保存" });
  if (name === null) return;
  try {
    report(await harness.taskRename(task.id, name));
    invoke("refreshSnapshot").catch(() => {});
  } catch (e) {
    report(`session rename ${task.id.slice(0, 8)}: ${errorText(e)}`, "error");
  }
}
