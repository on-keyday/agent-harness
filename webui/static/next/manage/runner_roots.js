// Roots… on a runner's card (runner roots edit spec §7): its roots with their
// two switches, max tasks, and which routes its file transfers and port forwards
// may take, changed in the runner's own roots file. The
// dialog shows the snapshot's rows, so a change is seen once the runner has
// taken it into use. A runner that takes no edits gets the list and what to do.
import { useEffect, useRef, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Dialog, askConfirm, askText } from "../kit/dialog.js";
import { Field } from "../kit/field.js";
import { invoke } from "../kernel/intents.js";
import { harness } from "./bridge.js";
import { report, errorText } from "./state.js";
import { rootRows, removeQuestion, addSwitches, changedSwitches, maxTasksError, DATA_ROUTES } from "./roots_model.js";

const refresh = () => invoke("refreshSnapshot").catch(() => {});

function Switch({ label, hint, on, onChange }) {
  return html`<label class="manage-row-inline manage-switch"><input type="checkbox" checked=${on} onChange=${(e) => onChange(e.currentTarget.checked)} />
    <strong>${label}</strong> <span class="manage-note">${hint}</span></label>`;
}

// RootForm adds a root (row null) or changes the switches of row.
function RootForm({ r, row, onClose }) {
  const [path, setPath] = useState("");
  const [sw, setSw] = useState(row ? { worktree: row.worktree, inject: row.inject, injectSet: true } : { worktree: true, inject: true, injectSet: false });
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  // Cancelled while the runner was asked: its answer closes no later form.
  const up = useRef(true);
  useEffect(() => { up.current = true; return () => { up.current = false; }; }, []);
  const send = async () => {
    if (busy) return;
    setBusy(true);
    setErr("");
    try {
      const d = row ? changedSwitches(row, sw) : null;
      const a = row ? await harness.runnerRootsSet(r.id, row.path, d.worktree, d.inject)
        : await harness.runnerRootsAdd(r.id, path.trim(), sw.worktree ? "on" : "off", sw.inject ? "on" : "off");
      report(a.text, a.ok ? "info" : "error");
      refresh();
      if (!up.current) return;
      if (a.ok) { onClose(); return; }
      setErr(a.text);
    } catch (e) { setErr(errorText(e)); }
    setBusy(false);
  };
  const set = (name) => (on) => setSw((s) => addSwitches(s, name, on));
  return html`<${Dialog} open form size="md" title=${row ? `change root — ${r.hostname}` : `add root — ${r.hostname}`} onClose=${onClose}
      actions=${[html`<${Button} key="c" onClick=${onClose}>キャンセル<//>`,
        html`<${Button} key="g" variant="primary" needs="RunnerRootsEdit" disabled=${busy || (!row && !path.trim())} onClick=${send}>${busy ? "runner の応答待ち…" : row ? "変更" : "追加"}<//>`]}>
    ${row ? html`<p class="manage-mono">${row.path}</p>`
      : html`<${Field} label="path" hint="an absolute path on the runner's machine: an existing directory; with worktree on, the top of a git repository with a commit">
        <input type="text" value=${path} autocomplete="off" spellcheck="false" onInput=${(e) => setPath(e.currentTarget.value)} /><//>`}
    <${Switch} label="worktree" hint="a task gets a git worktree of its own; off: it runs in the directory itself" on=${sw.worktree} onChange=${set("worktree")} />
    <${Switch} label="inject" hint="a task gets the harness settings and skills" on=${sw.inject} onChange=${set("inject")} />
    ${err ? html`<p class="manage-warn" role="alert">${err}</p>` : null}
  <//>`;
}

export function RootsDialog({ r, tasks, onClose }) {
  const [form, setForm] = useState(null); // {row} while a RootForm is open
  const [said, setSaid] = useState(null); // {text, ok}: the last answer
  const [busy, setBusy] = useState(false); // a removal or max tasks is on its way
  const rows = rootRows(r, tasks);
  const editable = r.remoteEdit === "on";
  const send = async (call) => {
    setBusy(true);
    setSaid({ text: "runner の応答待ち…", ok: true });
    try {
      const a = await call();
      report(a.text, a.ok ? "info" : "error");
      setSaid(a);
    } catch (e) {
      report(errorText(e), "error");
      setSaid({ text: errorText(e), ok: false });
    }
    setBusy(false);
    refresh();
  };
  const remove = async (row) => {
    if (await askConfirm({ title: "root を外す", danger: true, confirmLabel: "✕ Remove", message: removeQuestion(r.hostname, row) })) {
      await send(() => harness.runnerRootsRemove(r.id, row.path));
    }
  };
  const max = async () => {
    const v = await askText({ title: `max tasks — ${r.hostname}`, message: "how many tasks this runner runs at once", defaultValue: String(r.maxTasks), validate: maxTasksError });
    if (v != null) await send(() => harness.runnerMaxTasks(r.id, v.trim()));
  };
  return html`<${Dialog} open size="lg" title=${`roots — ${r.hostname}`} onClose=${onClose}
      actions=${[...(editable ? [html`<${Button} key="a" variant="primary" needs="RunnerRootsEdit" disabled=${busy} onClick=${() => { setSaid(null); setForm({ row: null }); }}>＋ Add root<//>`] : []),
        html`<${Button} key="c" onClick=${onClose}>閉じる<//>`]}>
    ${editable ? null : html`<p class="manage-warn">${r.remoteEditHelp}</p>`}
    <div class="manage-list">${rows.map((row) => html`<div key=${row.path} class="manage-root-row">
      <div class="manage-root-text"><span class="manage-mono">${row.path}</span>
        <span class="manage-note">${row.text} · ${row.live} live task(s)</span></div>
      ${editable ? html`<span class="manage-actions">
        <${Button} size="sm" needs="RunnerRootsEdit" disabled=${busy} onClick=${() => { setSaid(null); setForm({ row }); }}>✎ Change<//>
        <${Button} size="sm" variant="danger" needs="RunnerRootsEdit" disabled=${busy} onClick=${() => remove(row)}>✕ Remove<//>
      </span>` : null}
    </div>`)}</div>
    <div class="manage-root-row">
      <div class="manage-root-text"><span>max tasks: <strong>${r.maxTasks}</strong></span><span class="manage-note">${r.tasks} running</span></div>
      ${editable ? html`<span class="manage-actions"><${Button} size="sm" needs="RunnerRootsEdit" disabled=${busy} onClick=${max}>✎ Change<//></span>` : null}
    </div>
    <div class="manage-root-row">
      <div class="manage-root-text"><span>file / forward routes: <strong>${r.dataRoutes}</strong></span><span class="manage-note">${r.dataRoutesHelp}</span></div>
      ${editable && r.dataRoutes !== "unsupported" ? html`<select aria-label="routes for file transfers and port forwards" disabled=${busy} value=${r.dataRoutes}
        onChange=${(e) => { const v = e.currentTarget.value; e.currentTarget.value = r.dataRoutes; if (v !== r.dataRoutes) send(() => harness.runnerDataRoutes(r.id, v)); }}>
        ${DATA_ROUTES.map((o) => html`<option key=${o.value} value=${o.value}>${o.label}</option>`)}
      </select>` : null}
    </div>
    ${said ? html`<p class=${said.ok ? "manage-note" : "manage-warn"} role="status">${said.text}</p>` : null}
    ${form ? html`<${RootForm} r=${r} row=${form.row} onClose=${() => setForm(null)} />` : null}
  <//>`;
}
