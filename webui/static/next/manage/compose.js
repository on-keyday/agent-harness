// 新規作成 / 編集 (IA §8.1): one full-screen form with session / schedule /
// issue tabs. A schedule or an issue is also EDITED here (IA §7-1, §7-2): the
// route param edit-schedule:<id> / edit-issue:<id> fills the form from it,
// locks what an edit cannot change, and saves only what differs.
//
// The 権限 section edits the spawn defaults directly — the same state the
// command line's `session new` and an issue decision use (state.js), and its
// heading says so. A schedule edit works on a COPY seeded from the schedule:
// the old page wrote the schedule's authority into the panel (main.js:7350),
// which changed what the next unrelated spawn carried.
import { useEffect, useMemo, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Field } from "../kit/field.js";
import { useStore, useSlice } from "../kernel/use_store.js";
import { invoke } from "../kernel/intents.js";
import { prefFor } from "../kernel/prefs.js";
import {
  composeScheduleTokens, composeTargetOptions, composeTargetPick, resolveTaskIdInput, scheduleZoneOptions,
  issueNewTokens, issueEditTokens, issueDetailModel, scheduleFailureLine, tokenize, argsLine,
} from "../kernel/classic.js";
import { harness } from "./bridge.js";
import { compose, spawnDefaults, capDefs, scopeSpec, report, errorText } from "./state.js";
import { authorityFlags, authoritySummary, applyParsedDefaults, newAuthority, parseOverride } from "./caps_model.js";
import { repoOptions, repoPick, hostOptions, agentOptions, runnersEmptyText } from "./runners_model.js";
import {
  TABS, parseComposeParam, newComposeForm, fieldsOf, buttonLabel, submitNeeds, rawForm, formFor, sessionOpts,
  formFromSchedule, selFromSchedule, scheduleEditForm, createdId,
} from "./compose_model.js";
import { sessionReq, openAndReport } from "./session_open.js";
import { AuthorityBlock, Check } from "./authority.js";

const prefs = prefFor("manage");
const snapRunners = (s) => (s.snap && s.snap.runners) || [];
const snapTasks = (s) => (s.snap && s.snap.tasks) || [];

function zones() {
  let z = [];
  try { z = Intl.supportedValuesOf("timeZone"); } catch (_) { /* older browser: the server's zone only */ }
  if (!z.includes("UTC")) z = ["UTC", ...z];
  return scheduleZoneOptions(z);
}

export function Select({ value, options, onChange, disabled, label }) {
  return html`<select value=${value} disabled=${disabled} aria-label=${label} onChange=${(e) => onChange(e.currentTarget.value)}>
    ${options.map((o) => html`<option key=${o.value} value=${o.value} disabled=${o.disabled}>${o.label}</option>`)}
  </select>`;
}

function Choice({ name, value, current, onPick, children, title, disabled }) {
  return html`<label class="manage-choice" title=${title}>
    <input type="radio" name=${name} value=${value} checked=${current === value} disabled=${disabled} onChange=${() => onPick(value)} />
    <span>${children}</span>
  </label>`;
}

export const TRI = (dflt) => [{ value: "default", label: dflt }, { value: "on", label: "on" }, { value: "off", label: "off" }];
export const TURN_END = [["", "any (既定)"], ["any", "any"], ["off", "off"], ["quiet", "quiet"], ["lifecycle", "lifecycle"], ["program", "program"]]
  .map(([value, label]) => ({ value, label }));

export function ComposeView({ param }) {
  const p = parseComposeParam(param);
  const runners = useStore(snapRunners);
  const noRunners = useStore((s) => runnersEmptyText(s.snap, "(no runners)"));
  const tasks = useStore(snapTasks);
  const sel = useSlice(compose);
  const panel = useSlice(spawnDefaults);
  const [tab, setTabState] = useState(() => p.tab || (TABS.includes(prefs.get("composeTab", "")) ? prefs.get("composeTab", "") : "session"));
  const [form, setForm] = useState(newComposeForm);
  const [editing, setEditing] = useState(null); // {kind, id, was, promptHidden, authority?, loading, error}
  const [error, setError] = useState("");
  // An issue edit's proposals, by number: each box rewrites its proposal in
  // place (`issue edit --proposal N --text T`), one per save.
  const [propTexts, setPropTexts] = useState([]);
  const [targetNote, setTargetNote] = useState("");
  const zoneOptions = useMemo(zones, []);

  const setTab = (t) => { setTabState(t); prefs.set("composeTab", t); setError(""); };
  const set = (patch) => setForm((f) => ({ ...f, ...patch }));
  const setSel = (patch) => compose.set({ ...compose.get(), ...patch });

  // Repo select: the previous pick while still offered, else the first Idle.
  const repos = repoOptions(runners, noRunners);
  useEffect(() => {
    if (editing) return;
    const pick = repoPick(sel.repo, repos);
    if (pick !== sel.repo) setSel({ repo: pick });
  }, [repos.map((o) => o.value + (o.disabled ? "-" : "")).join("|"), !!editing]);

  // Schedule target select, kept across a rebuilt list (composeTargetPick).
  const targets = composeTargetOptions(tasks);
  useEffect(() => {
    if (editing) return;
    const pick = composeTargetPick(form.target, targets);
    if (pick.value !== form.target || pick.idText !== null) {
      set({ target: pick.value, ...(pick.idText !== null ? { targetId: pick.idText } : {}) });
    }
    if (pick.note) setTargetNote(pick.note);
  }, [targets.map((o) => o.value).join("|")]);

  // Editing: load once per route param.
  useEffect(() => {
    if (!p.edit) { setEditing(null); return; }
    let live = true;
    setTab(p.edit);
    setEditing({ kind: p.edit, id: p.id, loading: true });
    (async () => {
      try {
        if (p.edit === "schedule") {
          const s = await harness.scheduleForm(p.id);
          const parsed = harness.parseAuthority({ caps: s.caps, scope: s.scope, delegateCaps: s.delegateCaps,
            delegateScope: s.delegateScope, spawnDepth: s.spawnDepth, maxDescendants: s.maxDescendants });
          if (parsed.error) throw new Error(`its stored authority does not parse here: ${parsed.error}`);
          const authority = { ...applyParsedDefaults(newAuthority(), parsed),
            overrides: (s.scopeFor || []).map((x) => parseOverride(capDefs(), x, s.grantConditions)).filter(Boolean) };
          const f = formFromSchedule(s);
          const sl = selFromSchedule(s);
          const flags = authorityFlags(capDefs(), authority, scopeSpec);
          const was = scheduleEditForm(rawForm(f, sl, flags, s.task || ""), s.promptHidden);
          if (!live) return;
          setForm(f);
          compose.set({ ...compose.get(), ...sl });
          setEditing({ kind: "schedule", id: p.id, was, promptHidden: !!s.promptHidden, task: s.task || "", authority, storedWorktree: s.worktree || "", storedInject: s.inject || "" });
        } else {
          const d = issueDetailModel(await harness.issueShow(p.id, {}));
          const was = { title: d.row.title, body: d.body, repo: d.row.repo === "-" ? "" : d.row.repo, agent: d.agent, agentArgs: d.agentArgs,
            proposals: d.proposals.map((x) => x.text) };
          if (!live) return;
          set({ title: was.title, body: was.body });
          setPropTexts(was.proposals);
          compose.set({ ...compose.get(), repo: was.repo, agent: was.agent, args: argsLine(was.agentArgs) });
          setEditing({ kind: "issue", id: p.id, was });
        }
      } catch (e) {
        if (live) setEditing({ kind: p.edit, id: p.id, error: `${p.edit} edit ${p.id.slice(0, 8)}: ${errorText(e)}` });
      }
    })();
    return () => { live = false; };
  }, [param]);

  const authority = editing && editing.kind === "schedule" && editing.authority ? editing.authority : panel;
  const setAuthority = (a) => {
    if (editing && editing.kind === "schedule") setEditing({ ...editing, authority: a });
    else spawnDefaults.set(a);
  };
  const fields = fieldsOf(tab, form);
  // The issue tab also takes the issue's own agent args here. The shared tab
  // model (composeTabModel) does not list them for "issue": the old page reads
  // that model and its issue create sends no args.
  const show = (k) => fields.has(k) || (k === "agentArgs" && tab === "issue");
  const argsOf = (line) => (line && line.trim() ? tokenize(line.trim()) : []);
  const locked = !!editing;
  const scheduleBound = tab === "schedule" && form.target !== "";

  const targetTask = () => {
    if (editing && editing.kind === "schedule") return editing.task;
    if (form.target === "") return "";
    if (form.target !== "#id") return form.target;
    const r = resolveTaskIdInput(form.targetId, tasks);
    if (r.kind === "one") return r.task.id;
    throw new Error(r.kind === "many" ? `対象: "${form.targetId.trim()}" matches ${r.tasks.length} tasks; type more of the id`
      : r.kind === "empty" ? "対象: paste a task id" : `対象: no listed task has id ${form.targetId.trim()}`);
  };

  const submit = async () => {
    setError("");
    try {
      const flags = authorityFlags(capDefs(), authority, scopeSpec);
      if (editing && editing.kind === "schedule") {
        const now = scheduleEditForm(rawForm(form, compose.get(), flags, editing.task), editing.promptHidden);
        const r = harness.scheduleEditArgs(editing.id, editing.was, now);
        if (r.error) throw new Error(r.error);
        if (r.args.length === 1) report(`schedule edit ${editing.id.slice(0, 8)}: nothing changed; nothing sent`);
        else report(await harness.scheduleEdit(r.args));
        await invoke("navigate", "schedules", editing.id);
        return;
      }
      if (editing && editing.kind === "issue") {
        const s = compose.get();
        const tokens = issueEditTokens(editing.id, editing.was, { title: form.title, body: form.body, repo: s.repo, agent: s.agent, agentArgs: argsOf(s.args), proposals: propTexts });
        if (tokens.length === 1) report(`issue edit ${editing.id.slice(0, 8)}: nothing changed; nothing sent`);
        else report(await harness.issueEdit(tokens));
        await invoke("navigate", "issues", editing.id);
        return;
      }
      const raw = rawForm(form, compose.get(), flags, tab === "schedule" ? targetTask() : "");
      if (tab === "issue") {
        const f = formFor("issue", raw);
        const out = await harness.issueNew(issueNewTokens({ title: form.title, body: form.body, key: form.key.trim(),
          repo: f.repo, agent: f.agent, agentArgs: argsOf(compose.get().args), proposals: form.proposals.split("\n") }));
        report(out);
        set({ title: "", body: "", key: "", proposals: "" });
        const id = createdId(out);
        await invoke("navigate", "issues", id);
        return;
      }
      if (tab === "schedule") {
        const out = await harness.scheduleCreate(composeScheduleTokens(formFor("schedule", raw)));
        report(out);
        invoke("refreshSnapshot").catch(() => {});
        await invoke("navigate", "schedules", createdId(out));
        return;
      }
      const req = sessionReq(sessionOpts(formFor("session", raw)));
      if (!req.repo) throw new Error("select a repo");
      await openAndReport(req);
    } catch (e) {
      const msg = editing && editing.kind === "schedule" ? scheduleFailureLine("schedule edit", editing.id, e) : errorText(e);
      setError(msg);
      report(msg, "error");
    }
  };

  if (editing && editing.loading) return html`<p class="manage-note">読み込み中…</p>`;
  if (editing && editing.error) return html`<div class="manage-screen"><p class="manage-warn">${editing.error}</p>
    <${Button} onClick=${() => invoke("navigate", editing.kind === "schedule" ? "schedules" : "issues", editing.id)}>← 戻る<//></div>`;

  const kindName = "manage-kind";
  return html`<div class="manage-screen manage-compose">
    ${editing ? html`<div class="manage-banner">
      <span>${editing.kind} ${editing.id.slice(0, 8)} を編集中</span>
      <${Button} size="sm" onClick=${() => invoke("navigate", editing.kind === "schedule" ? "schedules" : "issues", editing.id)}>編集をやめる<//>
    </div>` : null}
    <div class="manage-tabs" role="tablist">
      ${TABS.map((t) => html`<${Button} key=${t} pressed=${tab === t} disabled=${locked && tab !== t} onClick=${() => setTab(t)}>${t}<//>`)}
    </div>

    <div class="manage-grid">
      <${Field} label="Repo">
        <${Select} label="Repo" value=${sel.repo} options=${repos} disabled=${locked && tab === "schedule" || scheduleBound}
          onChange=${(v) => setSel({ repo: v })} />
      <//>
      ${show("host") ? html`<${Field} label="Host pin">
        <${Select} label="Host pin" value=${sel.host} options=${hostOptions(runners)} onChange=${(v) => setSel({ host: v })} />
      <//>` : null}
      <${Field} label="Agent">
        <${Select} label="Agent" value=${sel.agent} options=${agentOptions(runners, sel.agent)} onChange=${(v) => setSel({ agent: v })} />
      <//>
      ${show("agentArgs") ? html`<${Field} label="Extra agent args (shell-quoted)">
        <input type="text" value=${sel.args} placeholder='e.g. --add-dir "C:/path"' onInput=${(e) => setSel({ args: e.currentTarget.value })} />
      <//>` : null}
    </div>

    ${show("issue") ? html`<div class="manage-issue-fields">
      <${Field} label="Title (必須)"><input type="text" maxlength="400" value=${form.title} placeholder="何が問題か" onInput=${(e) => set({ title: e.currentTarget.value })} /><//>
      <${Field} label="Body"><textarea rows="5" value=${form.body} placeholder="詳細 (改行可)" onInput=${(e) => set({ body: e.currentTarget.value })}></textarea><//>
      ${editing ? null : html`<${Field} label="Key (任意の重複防止キー)" hint="同じ key の再起票は何も起票せず、既存の issue を答える">
        <input type="text" value=${form.key} placeholder="URL / test 名など" onInput=${(e) => set({ key: e.currentTarget.value })} /><//>
      <${Field} label="Proposals (1 行に 1 つ、任意)"><textarea rows="3" value=${form.proposals} placeholder="直し方の案" onInput=${(e) => set({ proposals: e.currentTarget.value })}></textarea><//>`}
      ${editing && propTexts.length ? html`<div class="manage-issue-proposals">
        <p class="manage-note">proposal の書き換えは 1 回の保存で 1 つ。番号は変わらず、削除・並べ替えはない(追加は Issues の Propose)。</p>
        ${propTexts.map((text, n) => html`<${Field} key=${n} label=${`Proposal [${n}]`}>
          <textarea rows="2" value=${text} aria-label=${`proposal ${n}`}
            onInput=${(e) => { const v = e.currentTarget.value; setPropTexts((ps) => ps.map((x, i) => (i === n ? v : x))); }}></textarea><//>`)}
      </div>` : null}
      <p class="manage-note">起票では何も起動しない。決定(Issues の Decide)が task を起動する。</p>
    </div>` : null}

    ${show("prompt") ? html`<${Field} label=${tab === "schedule" ? "Prompt" : "Prompt (最大 16384 バイト。interactive 以外では必須)"}>
      <textarea rows="4" value=${form.prompt}
        placeholder=${editing && editing.promptHidden ? "(hidden: you could not read the bound task's prompt; type to replace it)" : "エージェントの最初のターン"}
        onInput=${(e) => set({ prompt: e.currentTarget.value })}></textarea>
    <//>` : null}

    ${show("cron") ? html`<div class="manage-grid">
      <${Field} label="cron" hint="5 フィールド、または @hourly / @daily / @weekly / @monthly / @yearly">
        <input type="text" value=${form.cron} placeholder="0 9 * * *  /  @daily" onInput=${(e) => set({ cron: e.currentTarget.value })} />
      <//>
      <${Field} label="zone" hint="cron 式を読むタイムゾーン。空 = server の zone">
        <${Select} label="zone" value=${form.tz} options=${form.tz && !zoneOptions.some((o) => o.value === form.tz) ? [...zoneOptions, { value: form.tz, label: form.tz }] : zoneOptions}
          onChange=${(v) => set({ tz: v })} />
      <//>
      ${show("task") ? html`<${Field} label="対象" hint=${targetNote}>
        <${Select} label="対象" value=${editing ? (editing.task || "") : form.target} disabled=${locked}
          options=${editing ? [{ value: editing.task || "", label: editing.task ? `${editing.task.slice(0, 8)} (bound)` : "新規に作る" }] : targets}
          onChange=${(v) => { set({ target: v }); setTargetNote(""); }} />
        ${!editing && form.target === "#id" ? html`<input type="text" value=${form.targetId} placeholder="task id (先頭だけでも可)"
          onInput=${(e) => set({ targetId: e.currentTarget.value })} />` : null}
      <//>` : null}
    </div>` : null}

    ${show("kind") ? html`<div class="manage-radios" role="radiogroup" aria-label="種類">
      <span class="manage-label">種類</span>
      <${Choice} name=${kindName} value="interactive" current=${form.kind} onPick=${(v) => set({ kind: v })}>interactive<//>
      <${Choice} name=${kindName} value="oneshot" current=${form.kind} onPick=${(v) => set({ kind: v })} title="エージェントの one-shot (print-mode) 起動で走らせ、答えたら終わる">one-shot<//>
      <${Choice} name=${kindName} value="stream" current=${form.kind} onPick=${(v) => set({ kind: v })} title="PTY ではなく構造化イベントのセッション。承認はボタンで答える">event-stream (チャット)<//>
    </div>` : null}
    ${show("runMode") ? html`<div class="manage-radios" role="radiogroup" aria-label="実行のしかた">
      <span class="manage-label">実行</span>
      <${Choice} name="manage-runmode" value="foreground" current=${form.runMode} onPick=${(v) => set({ runMode: v })} title="この画面で開いて見ながら使う">foreground<//>
      <${Choice} name="manage-runmode" value="background" current=${form.runMode} onPick=${(v) => set({ runMode: v })} title="キューに入れて走らせ、終了条件 (deadline など) で終わる">background<//>
    </div>` : null}
    ${show("resumeConversation") ? html`<${Check} checked=${form.resumeConversation} onChange=${(on) => set({ resumeConversation: on })}
      title="発火ごとにエージェントの会話も引き継ぐ (--resume-conversation)">会話も再開<//>` : null}

    <div class="manage-grid">
      ${show("pty") ? html`<${Field} label="PTY" hint="server 既定 = 対話 session は PTY あり、one-shot は PTY なし">
        <${Select} label="PTY" value=${form.pty} onChange=${(v) => set({ pty: v })}
          options=${TRI("server 既定").map((o) => ({ ...o, disabled: locked && o.value === "default" }))} />
      <//>` : null}
      ${show("worktree") ? html`<${Field} label="worktree" hint="--worktree / --no-worktree。選ぶには worktree_mode が要る">
        <${Select} label="worktree" value=${form.worktree} onChange=${(v) => set({ worktree: v })}
          options=${TRI("root の設定").map((o) => ({ ...o, disabled: !!(editing && editing.storedWorktree) && o.value === "default" }))} />
      <//>` : null}
      ${show("inject") ? html`<${Field} label="inject" hint="--inject / --no-inject。選ぶには worktree_mode が要る">
        <${Select} label="inject" value=${form.inject} onChange=${(v) => set({ inject: v })}
          options=${TRI("root の設定").map((o) => ({ ...o, disabled: !!(editing && editing.storedInject) && o.value === "default" }))} />
      <//>` : null}
      ${show("misc") ? html`<${Field} label="PTY 記録" hint="on には record_persist が要る">
        <${Select} label="PTY 記録" value=${form.record} onChange=${(v) => set({ record: v })}
          options=${TRI("server 既定").map((o) => ({ ...o, disabled: locked && o.value === "default" }))} />
      <//>` : null}
    </div>

    ${show("deadline") ? html`<div class="manage-grid">
      <${Field} label="deadline"><input type="text" size="7" value=${form.deadline} onInput=${(e) => set({ deadline: e.currentTarget.value })} /><//>
      <${Field} label="turn end"><${Select} label="turn end" value=${form.turnEnd} options=${TURN_END} onChange=${(v) => set({ turnEnd: v })} /><//>
      <${Field} label="quiet"><input type="text" size="6" placeholder="5m" value=${form.quiet} onInput=${(e) => set({ quiet: e.currentTarget.value })} /><//>
      <${Field} label="blocked"><input type="text" size="6" placeholder="5m" value=${form.blocked} onInput=${(e) => set({ blocked: e.currentTarget.value })} /><//>
      <${Field} label="queue timeout"><input type="text" size="6" placeholder="なし" value=${form.queueTimeout} onInput=${(e) => set({ queueTimeout: e.currentTarget.value })} /><//>
      <p class="manage-note">時間は 90s / 5m / 1h30m の形式。stream では turn end は off / lifecycle / any のみ。</p>
    </div>` : null}

    ${show("authority") ? html`<details class="manage-fold manage-authority-fold">
      <summary>権限: ${authoritySummary(capDefs(), authority, scopeSpec)}</summary>
      <p class="manage-note">${editing ? "この schedule が保存している権限(保存するまで既定は変えない)" : "この画面と、コマンドの session new と、Issues の Decide が使う既定"}</p>
      <${AuthorityBlock} value=${authority} onChange=${setAuthority} parts=${{ overrides: true, deleg: true, limits: true }} sessionMode />
    </details>` : null}

    ${error ? html`<p class="manage-warn" role="alert">${error}</p>` : null}
    <div class="manage-submit">
      <${Button} variant="primary" needs=${submitNeeds(tab, editing && editing.kind)} onClick=${submit}>${buttonLabel(tab, form, editing && editing.kind)}<//>
    </div>
  </div>`;
}
