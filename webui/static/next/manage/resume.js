// Resume… (the intent openResumeDialog; tasks:C23): a resume with a prompt,
// args, a kind, a run mode, a runner, worktree / inject, or an authority
// override. Defaults are the task's last run (resumeDialogDefaults); the
// request is resumeDialogRequest's. The override is re-granted only while its
// section is OPEN: closed, the task keeps its own authority, and its own
// per-capability overrides travel with it (task_models.js resumeDialogRequest).
import { repoLabel } from "../kernel/repo_label.js";
import { useMemo, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Dialog } from "../kit/dialog.js";
import { Field } from "../kit/field.js";
import { getState } from "../kernel/store.js";
import { resumeDialogDefaults, resumeDialogRequest, argsLine, tokenize } from "../kernel/classic.js";
import { capDefs, scopeSpec, report, errorText } from "./state.js";
import { capsLabelOf, scopeOf, scopeText, newAuthority } from "./caps_model.js";
import { runnersInOrder, agentOptions } from "./runners_model.js";
import { sessionReq, openSession, routeAmbiguous } from "./session_open.js";
import { AuthorityBlock, Check } from "./authority.js";
import { openManageDialog, registerDialogKind } from "./layer.js";

const TURN_END = ["", "any", "off", "quiet", "lifecycle", "program"];

function Resume({ task: t, onClose }) {
  const runners = useMemo(() => runnersInOrder((getState().snap && getState().snap.runners) || []), []);
  const d = useMemo(() => resumeDialogDefaults(t, runners.map((r) => r.id)), []);
  const [f, setF] = useState(() => ({
    kind: d.kind, runMode: d.runMode, runner: d.runner, conversation: d.conversation,
    worktree: "default", inject: "default", agent: d.agent, args: argsLine(d.args), prompt: "",
    deadline: d.cond.deadline, turnEnd: d.cond.turnEnd, quiet: d.cond.quiet, blocked: d.cond.blocked, queueTimeout: d.cond.queueTimeout,
  }));
  const [override, setOverride] = useState(false);
  const [authority, setAuthority] = useState(() => ({
    ...newAuthority(),
    caps: typeof t.capsBits === "number" ? t.capsBits : 0,
    scope: scopeOf({ base: t.scopeBase, excludeSelf: t.scopeExcludeSelf, visBase: t.scopeVisBase, ids: t.scopeIds, visIds: t.scopeVisIds }),
  }));
  const [err, setErr] = useState("");
  const set = (patch) => setF((x) => ({ ...x, ...patch }));
  const bg = f.runMode === "background";

  const go = async () => {
    setErr("");
    let req;
    try {
      const r = resumeDialogRequest({
        kind: f.kind, runMode: f.runMode, runner: f.runner, conversation: f.conversation, agent: f.agent,
        worktree: f.worktree, inject: f.inject, args: f.args.trim() ? tokenize(f.args.trim()) : [], prompt: f.prompt,
        cond: { deadline: f.deadline, turnEnd: f.turnEnd, quiet: f.quiet, blocked: f.blocked, queueTimeout: f.queueTimeout },
        override, caps: capsLabelOf(capDefs(), authority.caps), scope: scopeText(authority.scope, scopeSpec, false),
      }, t);
      // A background run has no xterm to size it from (see compose_model.js).
      if (r.runMode === "background") { r.rows = 24; r.cols = 80; }
      req = sessionReq(r);
    } catch (e) { setErr(errorText(e)); return; }
    const open = async (r) => {
      const id = await openSession(r);
      if (r.runMode === "background") report(`background: ${id} queued`);
    };
    try {
      await open(req);
      onClose();
    } catch (e) {
      if (routeAmbiguous(e, req, open)) { onClose(); return; }
      setErr(`resume: ${errorText(e)}`);
    }
  };
  const radio = (name, value, cur, label, disabled) => html`<label key=${value} class="manage-choice">
    <input type="radio" name=${`manage-resume-${name}`} checked=${cur === value} disabled=${disabled} onChange=${() => set({ [name]: value })} /><span>${label}</span></label>`;
  return html`<${Dialog} open form size="lg" title=${`▶ Resume ${t.id.slice(0, 8)} ${repoLabel(t.repoPath || "")}`} onClose=${onClose}
      actions=${[html`<${Button} key="c" onClick=${onClose}>閉じる<//>`, html`<${Button} key="g" variant="primary" onClick=${go}>再開する<//>`]}>
    <div class="manage-radios" role="radiogroup" aria-label="種類"><span class="manage-label">種類</span>
      ${radio("kind", "interactive", f.kind, "interactive")}${radio("kind", "oneshot", f.kind, "one-shot")}${radio("kind", "stream", f.kind, "event-stream")}</div>
    <div class="manage-radios" role="radiogroup" aria-label="実行"><span class="manage-label">実行</span>
      ${radio("runMode", "foreground", f.runMode, "foreground")}${radio("runMode", "background", f.runMode, "background")}</div>
    <div class="manage-radios" role="radiogroup" aria-label="runner"><span class="manage-label">runner</span>
      ${t.assignedTo ? radio("runner", "assigned", f.runner, "assigned (前回の runner)") : null}${radio("runner", "any", f.runner, "any runner")}
      <${Check} checked=${f.conversation} onChange=${(on) => set({ conversation: on })}>会話も再開<//></div>
    <div class="manage-grid" title="worktree を切り替えた再開は別のディレクトリで始まるので、会話は再開できない (会話も再開 を外す)。選ぶには worktree_mode が要る">
      <${Field} label="worktree"><select value=${f.worktree} onChange=${(e) => set({ worktree: e.currentTarget.value })}>
        <option value="default">root の設定</option><option value="on">on</option><option value="off">off</option></select><//>
      <${Field} label="inject"><select value=${f.inject} onChange=${(e) => set({ inject: e.currentTarget.value })}>
        <option value="default">root の設定</option><option value="on">on</option><option value="off">off</option></select><//>
      <${Field} label="Agent"><select value=${f.agent} onChange=${(e) => set({ agent: e.currentTarget.value })}>
        ${agentOptions(runners, t.agentProfile).map((o) => html`<option key=${o.value} value=${o.value}>${o.label}</option>`)}</select><//>
      <${Field} label="args"><input type="text" value=${f.args} placeholder='e.g. --settings "..."' onInput=${(e) => set({ args: e.currentTarget.value })} /><//>
    </div>
    <${Field} label="Prompt (background では必須)"><textarea rows="4" value=${f.prompt} onInput=${(e) => set({ prompt: e.currentTarget.value })}></textarea><//>
    ${bg ? html`<div class="manage-grid">
      <${Field} label="deadline"><input type="text" size="7" value=${f.deadline} onInput=${(e) => set({ deadline: e.currentTarget.value })} /><//>
      <${Field} label="turn end"><select value=${f.turnEnd} onChange=${(e) => set({ turnEnd: e.currentTarget.value })}>
        ${TURN_END.map((v) => html`<option key=${v || "dflt"} value=${v}>${v || "any (既定)"}</option>`)}</select><//>
      <${Field} label="quiet"><input type="text" size="6" placeholder="5m" value=${f.quiet} onInput=${(e) => set({ quiet: e.currentTarget.value })} /><//>
      <${Field} label="blocked"><input type="text" size="6" placeholder="5m" value=${f.blocked} onInput=${(e) => set({ blocked: e.currentTarget.value })} /><//>
      <${Field} label="queue timeout"><input type="text" size="6" placeholder="なし" value=${f.queueTimeout} onInput=${(e) => set({ queueTimeout: e.currentTarget.value })} /><//>
    </div>` : null}
    <details class="manage-fold" open=${override} onToggle=${(e) => setOverride(e.currentTarget.open)}>
      <summary>権限を上書き (閉じていれば元の権限のまま)</summary>
      ${override ? html`<${AuthorityBlock} value=${authority} onChange=${setAuthority} excludeId=${t.id} />` : null}
    </details>
    ${err ? html`<p class="manage-warn" role="alert">${err}</p>` : null}
  <//>`;
}
registerDialogKind("resume", Resume);

export function openResumeDialog(task) {
  return openManageDialog("resume", { task });
}
