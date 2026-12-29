// Actions (manage:#32-35, grant conditions spec C8): the rows of `action ls`,
// the define / edit form (its rules are Go's, through harness.actionFormCheck,
// asked on every edit; a submit goes through the funnel `action new` / `action
// edit` use), Delete, and running an action against one task (exec --action:
// one control per param, the values checked by Go's token rule before
// anything is sent).
import { useState } from "preact/hooks";
import { isKey } from "../kit/keys.js";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Row } from "../kit/row.js";
import { Dialog } from "../kit/dialog.js";
import { askConfirm } from "../kit/dialog.js";
import { invoke } from "../kernel/intents.js";
import { echo, echoCommand } from "../kernel/command.js";
import { execLine } from "../kernel/exec_line.js";
import {
  actionFormModel, actionFormToObject, actionFormRenameParam, actionFormRemoveParam, actionFormErrors,
  actionFormSetElementIx, actionRunModel, actionRunValueSpecs,
} from "../kernel/classic.js";
import { harness } from "./bridge.js";
import { report, errorText } from "./state.js";
import { MasterDetail, ListHead, Loading, useLoad } from "./screen.js";
import { openManageDialog, registerDialogKind } from "./layer.js";
import { reloadActionList } from "./authority.js";

const paramLine = (p) => (p.type === "choice" ? `param ${p.name}: choice ${p.choices.map((c) => JSON.stringify(c)).join(" ")}` : `param ${p.name}: ${p.type}`);

function ActionList({ st, current }) {
  const views = (st.data && st.data.views) || [];
  const del = async (v) => {
    if (!await askConfirm({ title: "action を削除", danger: true, confirmLabel: "🗑 Delete", message: `Delete action ${v.name}?\nA grant naming it then runs nothing.` })) return;
    try { report((await harness.actionRemove(v.id)).text); } catch (e) { report(errorText(e), "error"); }
    st.reload();
    reloadActionList();
    if (current === v.id) invoke("navigate", "actions", "");
  };
  return html`<div>
    <${ListHead} title="Actions" count=${st.data ? views.length : undefined} newNeeds="ActionPut" onNew=${() => invoke("navigate", "actions", "new")} onReload=${st.reload} />
    <${Loading} st=${st} />
    ${st.data && !views.length ? html`<p class="manage-note">no actions — ＋ 新規 defines one</p>` : null}
    <div class="manage-list">
      ${views.map((v) => html`<div key=${v.id} class=${`manage-card-row${v.id === current ? " manage-row-current" : ""}`}>
        <${Row} title=${v.name}
          meta=${[`rev=${v.revision}`, `run: ${v.templateText}`, ...v.params.map(paramLine), `by=${v.editedBy}`,
            ...(v.description ? [`description: ${v.description}`] : [])].map((t, i) => html`<span key=${i}>${t}</span>`)} />
        <div class="manage-actions">
          <${Button} size="sm" needs="ActionPut" onClick=${() => invoke("navigate", "actions", v.id)}>✎ Edit<//>
          <${Button} size="sm" variant="danger" needs="ActionRemove" onClick=${() => del(v)}>🗑 Delete<//>
        </div>
      </div>`)}
    </div>
  </div>`;
}

// ActionForm: New (view null) and Edit. The model is admin_models.js's; an
// argument refers to its param by position, so a rename keeps every reference.
function ActionForm({ view, onSaved }) {
  const [form, setForm] = useState(() => actionFormModel(view));
  const [sendErr, setSendErr] = useState("");
  const edit = (fn) => setForm((f) => { const c = structuredClone(f); fn(c); return c; });
  const errs = actionFormErrors(form);
  const submit = async () => {
    setSendErr("");
    try {
      const r = await harness.actionPutForm(actionFormToObject(form));
      echo(r.text);
      if (r.ok) { report(r.text.split("\n")[0]); onSaved(); return; }
      setSendErr(r.text);
    } catch (e) { setSendErr(errorText(e)); }
  };
  const text = (value, placeholder, onInput) => html`<input type="text" value=${value} placeholder=${placeholder}
    autocomplete="off" spellcheck="false" onInput=${(e) => onInput(e.currentTarget.value)} />`;
  return html`<div class="manage-detail manage-form">
    <h2 class="manage-h">${view ? `action edit ${view.name} (rev ${view.revision})` : "action new"}</h2>
    <label class="manage-inline-field">name ${text(form.name, "[a-z0-9][a-z0-9._-]{0,63}", (v) => edit((f) => { f.name = v; }))}</label>
    <label class="manage-inline-field">description ${text(form.description, "optional, shown by action ls", (v) => edit((f) => { f.description = v; }))}</label>
    <p class="manage-note">params — a value is always ONE argument: choice (one of the listed values) or token ([0-9A-Za-z._-], not starting with -)</p>
    ${form.params.map((p, pi) => html`<div key=${pi} class="manage-override">
      <div class="manage-row-inline">
        <span class="manage-label">param ${pi + 1}</span>
        ${text(p.name, "[a-z][a-z0-9_]{0,31}", (v) => edit((f) => actionFormRenameParam(f, pi, v)))}
        <select value=${p.type} aria-label="type" onChange=${(e) => { const t = e.currentTarget.value; edit((f) => { f.params[pi].type = t; if (t === "choice" && !f.params[pi].choices.length) f.params[pi].choices = [""]; }); }}>
          <option value="choice">choice</option><option value="token">token</option>
        </select>
        <${Button} size="sm" variant="danger" onClick=${() => edit((f) => actionFormRemoveParam(f, pi))}>✕<//>
      </div>
      ${p.type === "choice" ? html`${p.choices.map((c, ci) => html`<div key=${ci} class="manage-row-inline">
          <span class="manage-label">choice</span>
          ${text(c, "a value (no ',')", (v) => edit((f) => { f.params[pi].choices[ci] = v; }))}
          <${Button} size="sm" onClick=${() => edit((f) => { f.params[pi].choices.splice(ci, 1); })}>✕<//>
        </div>`)}
        <${Button} size="sm" onClick=${() => edit((f) => { f.params[pi].choices.push(""); })}>＋ choice<//>` : null}
    </div>`)}
    <${Button} onClick=${() => edit((f) => { f.params.push({ name: "", type: "token", choices: [] }); })}>＋ param<//>
    <p class="manage-note">command — one row per argument; the first is the program and is always written out</p>
    ${form.template.map((e, ei) => html`<div key=${ei} class="manage-row-inline">
      <span class="manage-label">arg ${ei}</span>
      <select value=${String(e.ix)} disabled=${ei === 0} aria-label="kind"
        onChange=${(ev) => { const ix = Number(ev.currentTarget.value); edit((f) => actionFormSetElementIx(f, ei, ix)); }}>
        <option value="-1">literal</option>
        ${form.params.map((p, pi) => html`<option key=${pi} value=${String(pi)}>{${p.name}}</option>`)}
      </select>
      ${e.ix < 0 ? text(e.literal, ei === 0 ? "the program, e.g. ./deploy.sh" : "an argument", (v) => edit((f) => { f.template[ei].literal = v; })) : null}
      ${ei > 0 ? html`<${Button} size="sm" onClick=${() => edit((f) => { f.template.splice(ei, 1); })}>✕<//>` : null}
    </div>`)}
    <${Button} onClick=${() => edit((f) => { f.template.push({ literal: "", ix: -1 }); })}>＋ argument<//>
    ${errs.length || sendErr ? html`<p class="manage-warn" role="alert">${sendErr || errs.join(" / ")}</p>` : null}
    <div class="manage-actions">
      <${Button} variant="primary" needs="ActionPut" disabled=${errs.length > 0} onClick=${submit}>${view ? "保存" : "作成"}<//>
      <${Button} onClick=${() => invoke("navigate", "actions", "")}>キャンセル<//>
    </div>
  </div>`;
}

export function ActionsView({ param }) {
  const st = useLoad(() => harness.actionViews(), []);
  const views = (st.data && st.data.views) || [];
  const view = param && param !== "new" ? views.find((v) => v.id === param) : null;
  const saved = () => { st.reload(); reloadActionList(); invoke("navigate", "actions", ""); };
  let detail = null;
  if (param === "new") detail = html`<${ActionForm} key="new" view=${null} onSaved=${saved} />`;
  else if (param && view) detail = html`<${ActionForm} key=${view.id + ":" + view.revision} view=${view} onSaved=${saved} />`;
  else if (param && st.data) detail = html`<p class="manage-warn">action ${param.slice(0, 8)} is not listed</p>`;
  return html`<${MasterDetail} view="actions" detailId=${param}
    list=${html`<${ActionList} st=${st} current=${param} />`} detail=${detail} />`;
}

// ActionRun: run an action against one task (manage:#35).
function ActionRun({ task, onClose }) {
  const st = useLoad(() => harness.actionViews(), []);
  const [pick, setPick] = useState(0);
  const [values, setValues] = useState({});
  const [err, setErr] = useState("");
  // Where it runs: the task's own environment (exec_run) unless ticked, then
  // the runner's host (exec_host).
  const [host, setHost] = useState(false);
  const m = st.data ? actionRunModel(st.data.views) : null;
  const a = m && !m.empty ? m.actions[Math.min(pick, m.actions.length - 1)] : null;
  const vals = a ? Object.fromEntries(a.params.map((p) => [p.name, values[p.name] !== undefined ? values[p.name] : (p.kind === "select" ? p.choices[0] : undefined)])) : {};
  const run = async () => {
    const r = actionRunValueSpecs(a, vals);
    if (r.error) { setErr(r.error); return; }
    onClose();
    echoCommand(execLine(task.id, { action: a.name, valueSpecs: r.specs, host }));
    try {
      const out = await invoke("execToOutput", task.id, [], { action: a.name, valueSpecs: r.specs, host });
      if (typeof out === "string") report(out);
    } catch (e) {
      report(`exec error: ${errorText(e)}`, "error");
    }
    invoke("refreshSnapshot").catch(() => {});
  };
  return html`<${Dialog} open size="md" form title=${`action を実行 — ${task.id.slice(0, 12)}…`} onClose=${onClose}
      actions=${[html`<${Button} key="c" onClick=${onClose}>閉じる<//>`,
        html`<${Button} key="r" variant="primary" needs="OpenExecRun" disabled=${!a} onClick=${run}>▶ 実行<//>`]}>
    <${Loading} st=${st} />
    ${m && m.empty ? html`<p class="manage-note">no actions — define one in ⚙ Actions</p>` : null}
    ${a ? html`<div class="manage-form">
      <label class="manage-inline-field">action
        <select value=${String(pick)} onChange=${(e) => { setPick(Number(e.currentTarget.value)); setValues({}); setErr(""); }}>
          ${m.actions.map((x, i) => html`<option key=${x.id} value=${String(i)}>${x.name}</option>`)}
        </select></label>
      <p class="manage-note">run: ${a.templateText}</p>
      ${a.params.map((p) => html`<label key=${p.name} class="manage-inline-field">${p.name}
        ${p.kind === "select"
          ? html`<select value=${vals[p.name]} onChange=${(e) => setValues({ ...values, [p.name]: e.currentTarget.value })}>
              ${p.choices.map((c) => html`<option key=${c} value=${c}>${c}</option>`)}</select>`
          : html`<input type="text" value=${values[p.name] || ""} placeholder="token: [0-9A-Za-z._-], not starting with -"
              autocomplete="off" spellcheck="false" onInput=${(e) => { setValues({ ...values, [p.name]: e.currentTarget.value }); setErr(""); }}
              onKeyDown=${(e) => { if (isKey(e)) { e.preventDefault(); run(); } }} />`}
      </label>`)}
      <label class="manage-inline-field">
        <input type="checkbox" checked=${host} onChange=${(e) => setHost(e.currentTarget.checked)} />
        runner のホストで実行 (exec_host; 既定は task の環境 = exec_run)</label>
      ${err ? html`<p class="manage-warn" role="alert">${err}</p>` : null}
    </div>` : null}
  <//>`;
}
registerDialogKind("actionRun", ActionRun);

export function openActionRun(task) {
  return openManageDialog("actionRun", { task });
}
