// Workspaces (server copy): the copies of a workspace config the SERVER keeps
// (`workspace ls --server`), and for one of them an editor — the workspace's
// keys, and per task `resume` / `runner` as selections, `resume-prompt` and
// `forward` as inputs, tasks added from the task list. Save is `workspace push`
// with the rev the copy was opened at; a refusal because the copy moved is
// shown, and Overwrite (`--force`) is a button of its own. New / Rename /
// Delete are `workspace new|rename|rm --server`.
//
// The browser has no .harness/config and binds no ports, so applying a
// workspace stays in the TUI (spec 2026-12-14-workspace-server-copy-design.md,
// Amendment 1). The page holds a workspace.Form and never builds or reads the
// config's text: every rule is Go's (harness.workspaceFormCheck is the check
// Save would refuse by, run on each edit).
import { useMemo, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Row } from "../kit/row.js";
import { Field } from "../kit/field.js";
import { askConfirm, askText } from "../kit/dialog.js";
import { TaskPickDialog } from "../kit/task_field.js";
import { TaskRowBody } from "../kit/task_row.js";
import { rowModel } from "../kit/task_row_model.js";
import { invoke } from "../kernel/intents.js";
import { useStore } from "../kernel/use_store.js";
import { harness } from "./bridge.js";
import { report, errorText } from "./state.js";
import { MasterDetail, ListHead, Loading, useLoad } from "./screen.js";

const snapTasks = (s) => (s.snap && s.snap.tasks) || [];

// A copy just created with ＋ 新規: held here until its first Save, because the
// route carries only the name. Cleared by a Save and by opening another copy.
let draft = null;

const clone = (v) => JSON.parse(JSON.stringify(v));

function WorkspaceList({ current }) {
  const st = useLoad(() => harness.workspaceCopies(), []);
  const rows = (st.data && st.data.rows) || [];
  const create = async () => {
    const name = await askText({
      title: "新しい workspace", message: "Name of the new workspace (kept on the server).", placeholder: "dev",
      validate: (v) => { const r = harness.workspaceBlank(v.trim()); return r.error || ""; },
    });
    if (name === null) return;
    const r = harness.workspaceBlank(name.trim());
    if (r.error) { report(`workspace new ${name}: ${r.error}`, "error"); return; }
    draft = { name: name.trim(), form: r.form };
    await invoke("navigate", "workspaces", draft.name);
  };
  return html`<div>
    <${ListHead} title="Workspaces (server copy)" count=${st.data ? rows.length : undefined} newNeeds="WorkspacePush" onNew=${create} onReload=${st.reload} />
    <${Loading} st=${st} />
    ${st.data && !rows.length ? html`<p class="manage-note">${st.data.text}</p>` : null}
    <div class="manage-list">
      ${rows.map((r) => html`<${Row} key=${r.name} class=${r.name === current ? "manage-row-current" : ""}
        title=${html`<code>${r.name}</code>`} meta=${[html`<span key="s">${r.summary}</span>`]}
        onOpen=${() => invoke("navigate", "workspaces", r.name)} />`)}
    </div>
  </div>`;
}

function TextField({ label, value, onChange, placeholder, disabled }) {
  return html`<${Field} label=${label}>
    <input type="text" value=${value} disabled=${disabled} placeholder=${placeholder || ""}
      onInput=${(e) => onChange(e.currentTarget.value)} />
  <//>`;
}

function Choice({ label, value, options, onChange }) {
  return html`<${Field} label=${label}>
    <select value=${value} onChange=${(e) => onChange(e.currentTarget.value)}>
      ${options.map((o) => html`<option key=${o} value=${o}>${o}</option>`)}
    </select>
  <//>`;
}

// An optional key: the box says whether the key is written at all (an empty
// `grid =` differs from no `grid`), the text is its value.
function OptionalKey({ label, form, field, setField }) {
  const setKey = field + "Set";
  return html`<${Field} label=${label}>
    <span class="manage-row-inline">
      <input type="checkbox" checked=${!!form[setKey]} aria-label=${`${label} を書く`}
        onChange=${(e) => setField({ [setKey]: e.currentTarget.checked })} />
      <input type="text" value=${form[field]} disabled=${!form[setKey]}
        onInput=${(e) => setField({ [field]: e.currentTarget.value })} />
    </span>
  <//>`;
}

function TaskBlock({ t, task, repoPaths, setTask, remove }) {
  return html`<div class="manage-picker-row">
    <div class="manage-ws-task" title=${t.id}>
      ${task ? html`<${TaskRowBody} r=${rowModel(task, Date.now(), repoPaths)} compact />`
        : html`<span><code>${t.id.slice(0, 8)}</code> (task list に無い)</span>`}
      <${Button} size="sm" variant="danger" title="この task を workspace から外す" onClick=${remove}>✕ task<//>
    </div>
    <${Choice} label="resume" value=${t.resume} options=${["no", "continue", "fresh"]} onChange=${(v) => setTask({ resume: v })} />
    <${Choice} label="runner" value=${t.runner} options=${["assigned", "any"]} onChange=${(v) => setTask({ runner: v })} />
    <${TextField} label="resume-prompt" value=${t.resumePrompt} placeholder="resume 時の最初の 1 行"
      onChange=${(v) => setTask({ resumePrompt: v })} />
    <${Field} label="forward">
      ${t.forwards.map((fw, i) => html`<div key=${i} class="manage-row-inline">
        <input type="text" value=${fw} placeholder="-L 3000:127.0.0.1:3000"
          onInput=${(e) => setTask({ forwards: t.forwards.map((x, j) => (j === i ? e.currentTarget.value : x)) })} />
        <${Button} size="sm" title="この forward を外す" onClick=${() => setTask({ forwards: t.forwards.filter((_, j) => j !== i) })}>✕<//>
      </div>`)}
      <${Button} size="sm" onClick=${() => setTask({ forwards: [...t.forwards, ""] })}>＋ forward<//>
    <//>
  </div>`;
}

function WorkspaceEditor({ name }) {
  const isNew = !!draft && draft.name === name;
  const st = useLoad(() => (isNew ? Promise.resolve(null) : harness.workspaceOpen(name)), [name]);
  if (!isNew && !st.data) return html`<${Loading} st=${st} />`;
  const base = isNew
    ? { rev: "0", summary: "", form: draft.form }
    : { rev: String(st.data.rev), summary: st.data.summary, form: st.data.form };
  // key: a reload (after a Save) re-opens the editor from the stored copy.
  return html`<${EditorBody} key=${`${name}@${base.rev}`} name=${name} isNew=${isNew} base=${base} reload=${st.reload} />`;
}

function EditorBody({ name, isNew, base, reload }) {
  const tasks = useStore(snapTasks);
  const [form, setForm] = useState(() => clone(base.form));
  const [dirty, setDirty] = useState(isNew);
  const [conflict, setConflict] = useState("");
  const [adding, setAdding] = useState(false);
  const problem = useMemo(() => harness.workspaceFormCheck(JSON.stringify(form)), [form]);
  const edit = (fn) => { setForm((f) => { const g = clone(f); fn(g); return g; }); setDirty(true); };
  const setField = (patch) => edit((g) => Object.assign(g, patch));
  const free = tasks.filter((t) => !form.tasks.some((x) => x.id === t.id));
  const repoPaths = tasks.map((t) => t.repoPath).filter(Boolean);
  const push = async (force) => {
    let offer;
    try { offer = await harness.workspacePush(JSON.stringify(form), base.rev, force); } catch (e) {
      report(`workspace push ${name}: ${errorText(e)}`, "error");
      return;
    }
    report(offer.text, offer.ok ? "info" : "error");
    if (offer.ok) { draft = null; invoke("navigate", "workspaces", name); reload(); setDirty(false); setConflict(""); return; }
    setConflict(offer.text);
  };
  const overwrite = async () => {
    if (!await askConfirm({ title: "server copy を上書き", danger: true, confirmLabel: "⚠ Overwrite",
      message: `Overwrite server copy ${name}?\nIt is replaced by what is on this screen; whatever was stored since you opened it is lost.` })) return;
    await push(true);
  };
  const rename = async () => {
    const to = await askText({ title: "名前を変える", message: `Rename server copy ${name} to:`, defaultValue: name,
      validate: (v) => { const r = harness.workspaceBlank(v.trim()); return r.error || ""; } });
    if (to === null || to.trim() === "" || to.trim() === name) return;
    try { report((await harness.workspaceRename(name, to.trim())).text); } catch (e) {
      report(`workspace rename --server ${name}: ${errorText(e)}`, "error");
      return;
    }
    await invoke("navigate", "workspaces", to.trim());
  };
  const del = async () => {
    if (!await askConfirm({ title: "server copy を削除", danger: true, confirmLabel: "🗑 Delete",
      message: `Delete server copy ${name}?\nOther PCs can no longer pull it until someone pushes it again. Local .harness/config files are not touched.` })) return;
    try { report((await harness.workspaceRm(name)).text); } catch (e) {
      report(`workspace rm --server ${name}: ${errorText(e)}`, "error");
      return;
    }
    await invoke("navigate", "workspaces", "");
  };
  return html`<div class="manage-detail">
    <h2 class="manage-h">workspace <code>${name}</code>${isNew ? " (new)" : ""}</h2>
    <p class="manage-note">${isNew ? "not on the server yet" : `server copy: ${base.summary}`}${dirty ? " — 未保存の変更あり" : ""}</p>
    <${TextField} label="server-cid" value=${form.serverCid} onChange=${(v) => setField({ serverCid: v })} />
    <${TextField} label="ws-path" value=${form.wsPath} onChange=${(v) => setField({ wsPath: v })} />
    <${TextField} label="repo" value=${form.repo} onChange=${(v) => setField({ repo: v })} />
    <${OptionalKey} label="grid" form=${form} field="grid" setField=${setField} />
    <${OptionalKey} label="ssh-gateway" form=${form} field="sshGateway" setField=${setField} />
    <h3 class="manage-h3">tasks (${form.tasks.length})</h3>
    ${form.tasks.map((t, i) => html`<${TaskBlock} key=${t.id} t=${t} task=${tasks.find((x) => x.id === t.id)} repoPaths=${repoPaths}
      setTask=${(patch) => edit((g) => Object.assign(g.tasks[i], patch))}
      remove=${() => edit((g) => g.tasks.splice(i, 1))} />`)}
    <div class="manage-row-inline"><${Button} size="sm" disabled=${!free.length} onClick=${() => setAdding(true)}>＋ task<//></div>
    <${TaskPickDialog} open=${adding} onClose=${() => setAdding(false)} tasks=${free} title="追加する task"
      onPick=${(id) => edit((g) => g.tasks.push({ id, resume: "no", runner: "assigned", resumePrompt: "", forwards: [] }))} />
    ${problem ? html`<p class="manage-warn" role="alert">${problem}</p>` : null}
    ${conflict ? html`<p class="manage-warn" role="alert">${conflict}</p>` : null}
    <div class="manage-actions">
      <${Button} variant="primary" needs="WorkspacePush" disabled=${!!problem} onClick=${() => push(false)}>💾 Save (push)<//>
      ${conflict ? html`<${Button} variant="danger" needs="WorkspacePush" disabled=${!!problem} onClick=${overwrite}>⚠ Overwrite<//>` : null}
      ${isNew ? null : html`<${Button} needs="WorkspaceRename" onClick=${rename}>✎ Rename<//>`}
      ${isNew ? null : html`<${Button} variant="danger" needs="WorkspaceRm" onClick=${del}>🗑 Delete<//>`}
    </div>
  </div>`;
}

export function WorkspacesView({ param }) {
  if (draft && param !== draft.name) draft = null; // left the new copy without saving it
  return html`<${MasterDetail} view="workspaces" detailId=${param}
    list=${html`<${WorkspaceList} current=${param} />`}
    detail=${param ? html`<${WorkspaceEditor} key=${param} name=${param} />` : null} />`;
}
