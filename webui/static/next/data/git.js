// Git view (data unit: T-052, D-006..D-009).
import { useEffect, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button, RefreshButton } from "../kit/button.js";
import { Row } from "../kit/row.js";
import { Card } from "../kit/card.js";
import { Badge } from "../kit/badge.js";
import { Field } from "../kit/field.js";
import { useStore, useSlice } from "../kernel/use_store.js";
import { harness } from "./bridge.js";
import { gitTarget } from "./slices.js";
import { gitTaskOptions, buildGitRows, gitSummary, parseGitTextLines } from "./git_model.js";

export function GitView() {
  const tasks = useStore((s) => (s.snap && s.snap.tasks) || []);
  const target = useSlice(gitTarget);
  const options = gitTaskOptions(tasks);

  const [taskId, setTaskId] = useState(target.taskId || "");
  const [baseRev, setBaseRev] = useState("");
  const [subrepo, setSubrepo] = useState("");
  const [submodule, setSubmodule] = useState(false);
  const [rows, setRows] = useState([]);
  const [activeIdx, setActiveIdx] = useState(0);
  const [output, setOutput] = useState("");
  const [clickable, setClickable] = useState(false);
  const [fileView, setFileView] = useState(""); // path when inspecting a clicked file
  const [loading, setLoading] = useState(false);
  const [err, setErr] = useState("");

  const query = async (tid, kind, opts = {}) => {
    return harness.gitQuery(tid, kind, {
      baseRev: opts.baseRev !== undefined ? opts.baseRev : baseRev,
      subrepo: opts.subrepo !== undefined ? opts.subrepo : subrepo,
      submodule: opts.submodule !== undefined ? opts.submodule : submodule,
      ...opts,
    });
  };

  const loadSummary = async (tid = taskId, overrides = {}) => {
    if (!tid) { setRows([]); setOutput(""); return; }
    setLoading(true);
    setErr("");
    setFileView("");
    try {
      const [log, status] = await Promise.all([query(tid, "log", overrides), query(tid, "status", overrides)]);
      const list = buildGitRows(gitSummary(log, status, overrides.baseRev !== undefined ? overrides.baseRev : baseRev));
      setRows(list);
      const wantSub = overrides.sub || "status";
      const idx = Math.max(0, list.findIndex((r) => r.kind === wantSub));
      setActiveIdx(idx);
      const detail = await query(tid, list[idx] ? list[idx].kind : "status", overrides);
      setOutput((detail && detail.text) || "");
      setClickable(wantSub === "status" || wantSub === "diff");
    } catch (e) {
      setErr(e.message || String(e));
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    if (target.taskId) {
      setTaskId(target.taskId);
      const opts = target.opts || {};
      if (opts.baseRev !== undefined) setBaseRev(opts.baseRev);
      if (opts.subrepo !== undefined) setSubrepo(opts.subrepo);
      loadSummary(target.taskId, { sub: target.sub || "status", ...opts });
    }
  }, [target.seq]);

  const openRow = async (idx) => {
    const r = rows[idx];
    if (!r || !taskId) return;
    setActiveIdx(idx);
    setFileView("");
    setLoading(true);
    setErr("");
    try {
      const res = await query(taskId, r.kind, r.rev ? { targetRev: r.rev } : {});
      setOutput((res && res.text) || "");
      setClickable(r.kind === "status" || r.kind === "diff");
    } catch (e) {
      setErr(e.message || String(e));
    } finally {
      setLoading(false);
    }
  };

  const openFile = async (filePath) => {
    if (!taskId || !filePath) return;
    setLoading(true);
    setErr("");
    try {
      const res = await query(taskId, "diff", { path: filePath });
      setFileView(filePath);
      setOutput((res && res.text) || "(no diff)");
      setClickable(false);
    } catch (e) {
      setErr(e.message || String(e));
    } finally {
      setLoading(false);
    }
  };

  const leaveSubrepo = () => {
    const parts = subrepo.split("/").filter(Boolean);
    parts.pop();
    const next = parts.join("/");
    setSubrepo(next);
    loadSummary(taskId, { subrepo: next });
  };

  const lines = parseGitTextLines(output, clickable);

  return html`<div class="data-view">
    <${Card} title="Git">
      <div class="data-toolbar">
        <${Field} label="対象 task">
          <select class="kit-select" value=${taskId} onChange=${(e) => { const v = e.currentTarget.value; setTaskId(v); setBaseRev(""); setSubrepo(""); loadSummary(v, { baseRev: "", subrepo: "" }); }}>
            <option value="">(task を選択)</option>
            ${options.map((o) => html`<option key=${o.id} value=${o.id}>${o.label}</option>`)}
          </select>
        <//>
      </div>
      <div class="data-bar">
        <${RefreshButton} disabled=${!taskId} onRefresh=${() => loadSummary()} />
        <${Button} size="sm" disabled=${!taskId || !baseRev} onClick=${() => { setBaseRev(""); loadSummary(taskId, { baseRev: "" }); }}>Base を HEAD に戻す<//>
        ${subrepo ? html`<${Button} size="sm" onClick=${leaveSubrepo}>↰ 親 repo へ (${subrepo})<//>` : null}
        ${fileView ? html`<${Button} size="sm" onClick=${() => openRow(activeIdx)}>← 一覧の差分に戻る<//>` : null}
        <label class="data-check">
          <input type="checkbox" checked=${submodule} onChange=${(e) => { const v = e.currentTarget.checked; setSubmodule(v); loadSummary(taskId, { submodule: v }); }} />
          submodule 差分を含む
        </label>
      </div>
      ${err ? html`<p class="data-error">${err}</p>` : null}
      ${loading ? html`<p class="data-muted">読み込み中…</p>` : null}
      <div class="data-split">
        <div class="data-list">
          ${rows.map((r, i) => html`<${Row} key=${`${r.kind}-${r.rev}-${i}`}
            class=${i === activeIdx ? "data-row-selected" : ""}
            title=${r.label}
            badges=${r.meta ? [html`<${Badge} key="m" tone="neutral">${r.meta}<//>`] : []}
            meta=${r.subject ? [html`<span key="s">${r.subject}</span>`] : []}
            onOpen=${() => openRow(i)}
            actions=${r.rev ? [
              html`<${Button} key="base" size="sm" variant="ghost" onClick=${() => { setBaseRev(r.rev); loadSummary(taskId, { baseRev: r.rev }); }}>set base<//>`,
            ] : []} />`)}
        </div>
        <div class="data-pane">
          ${fileView ? html`<div class="data-muted">ファイル: ${fileView}</div>` : null}
          <pre class="data-pre">${lines.map((ln) => ln.filePath
            ? html`<span key=${ln.key} class="data-git-link" onClick=${() => openFile(ln.filePath)}>${ln.line}${"\n"}</span>`
            : html`<span key=${ln.key}>${ln.line}${"\n"}</span>`)}</pre>
        </div>
      </div>
    <//>
  </div>`;
}
