// Issues (manage:#19-26): the rows of `issue ls`, and an issue's detail
// (`issue show`): the body under "written by the filer", the proposals to pick
// from, a free-text box, a deadline, and Decide and start / Drop / Propose;
// ✎ Edit (in 新規作成, IA §7-2), Reopen and Delete by state. DECIDING STARTS A
// TASK, with the spawn defaults' authority — shown on the form itself (IA M2;
// the old dialog did not say where it came from, manage:#21). The request is
// the verb's own argument line, checked by the command grammar before it is
// sent (issueDecideRequest + parseCommand). The form can instead name an ENDED
// task to resume (--task, issue-tracker spec Amendment 4): kit's task picker
// (radio) over the snapshot's ended tasks, "a new task" by default, and
// --resume-conversation as a checkbox that applies only with a task picked.
// The run's agent (--agent) is chosen from the profiles the runners report,
// "(issue: X)" = the issue's own; its args (--agent-arg) are one shell-quoted
// line, split as the 新規作成 form splits it (tokenize). The rest of
// `session new`'s run options (kind, turn end, quiet, blocked, queue timeout,
// PTY, record, worktree, inject; Amendment 14) sit in a fold, as the 新規作成
// form shows them: left at their defaults they are not sent.
import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Row } from "../kit/row.js";
import { Badge } from "../kit/badge.js";
import { askConfirm } from "../kit/dialog.js";
import { TaskPick } from "../kit/task_pick.js";
import { invoke } from "../kernel/intents.js";
import { useSlice, useStore } from "../kernel/use_store.js";
import { issueRowModel, issueDetailModel, issueDecideRequest, issueResumableTasks, issueDeliverChoices, issueEventRefresher, scheduleFailureLine, tokenize, argsLine } from "../kernel/classic.js";
import { Check } from "./authority.js";
import { harness } from "./bridge.js";
import { issueListView, issueAgentOptions } from "./issues_model.js";
import { report, spawnDefaults, spawnFlags, capDefs, scopeSpec } from "./state.js";
import { authoritySummary } from "./caps_model.js";
import { MasterDetail, ListHead, Loading, useLoad, useTaskLines } from "./screen.js";
import { Field } from "../kit/field.js";
import { Select, TRI, TURN_END } from "./compose.js";

const reloaders = new Set();
export function issuesChanged() { for (const fn of [...reloaders]) fn(); }

function useReloadOn(reload) {
  const ref = useRef(reload);
  ref.current = reload;
  const refresher = useMemo(() => issueEventRefresher({ isOpen: () => true, load: async () => ref.current() }), []);
  useTaskLines((line) => refresher(line));
  useEffect(() => {
    const fn = () => ref.current();
    reloaders.add(fn);
    return () => reloaders.delete(fn);
  }, []);
}

const fail = (verb, id, e) => scheduleFailureLine(verb, id, e);
const stateTone = (kind) => (kind === "open" ? "warn" : kind === "closed" ? "muted" : "info");

// The search box asks the bridge again once typing pauses: the words are
// matched in Go (cli.IssueRowMatches), as the state chips are filtered there.
function useSettled(value, ms) {
  const [settled, setSettled] = useState(value);
  useEffect(() => {
    const t = setTimeout(() => setSettled(value), ms);
    return () => clearTimeout(t);
  }, [value, ms]);
  return settled;
}

// The list's filters outlive the list: opening an issue remounts IssueList
// (MasterDetail), and the chips, the grouping and the search words the
// operator chose were reset to all / ungrouped / empty on every open.
const kept = { state: "all", repo: "", group: "", text: "", archived: false };
const GROUPINGS = [
  { by: "repo", label: "repo でまとめる", title: "issue ls --group repo: a heading per repo with its issues beneath" },
  { by: "key-prefix", label: "key でまとめる", title: "issue ls --group key-prefix: a heading per key up to its first \":\" (ux:, flaky:) with its issues beneath" },
];
function useKept(key) {
  const [v, setV] = useState(kept[key]);
  return [v, (x) => { kept[key] = x; setV(x); }];
}

// IssueList: the state chips (all / open / running / closed, the words
// `issue ls --state` takes, each with its count), the repo chips (all, then
// each repo the list holds: `issue ls --repo`, matched exactly, - for no
// repo), the "repo でまとめる" / "key でまとめる" toggles, one at a time (`issue ls
// --group`: a heading per repo or key prefix, which is not a row and opens nothing) and the search box (title, id
// prefix, key, repo; words separated by spaces must all match) above the rows.
function IssueList({ current }) {
  const [state, setState] = useKept("state");
  const [repo, setRepo] = useKept("repo");
  const [group, setGroup] = useKept("group");
  const [text, setText] = useKept("text");
  const [archived, setArchived] = useKept("archived");
  const query = useSettled(text, 200);
  const st = useLoad(() => harness.issueList({ state, repo, group, query, archived }), [state, repo, group, query, archived]);
  useReloadOn(st.reload);
  const { chips, repoChips, rows, groups, note } = issueListView(st.data, state, repo);
  const rowOf = (r) => {
    const m = issueRowModel(r);
    return html`<${Row} key=${m.id} class=${m.id === current ? "manage-row-current" : ""}
      title=${m.title}
      badges=${[html`<${Badge} key="s" tone=${stateTone(m.stateKind)}>${m.state}<//>`]}
      meta=${[html`<code key="i">${m.idShort}</code>`,
        m.key ? html`<code key="k" class="manage-issue-key" title="key">${m.key}</code>` : null,
        html`<span key="r">${m.repo}</span>`,
        html`<span key="p">proposals ${m.proposals}</span>`, html`<span key="t">tasks ${m.tasks}</span>`, html`<span key="f">${m.filed}</span>`]}
      onOpen=${() => invoke("navigate", "issues", m.id)} />`;
  };
  return html`<div>
    <${ListHead} title=${archived ? "Issues (archive)" : "Issues"} count=${st.data ? rows.length : undefined}
      newNeeds="IssueNew" onNew=${() => invoke("navigate", "compose", "issue")} onReload=${st.reload} />
    <div class="manage-row-inline"><${Button} size="sm" title="起票・解決・残数の推移 (issue stats)"
      onClick=${() => invoke("navigate", "issuestats", "")}>📈 統計<//>
      <${Button} size="sm" pressed=${archived}
        title="issue ls --archived: closed issues moved out of the live list (by issue archive, or by the server a week after they closed)"
        onClick=${() => setArchived(!archived)}>📦 アーカイブ<//></div>
    <div class="manage-list-filter">
      <input class="manage-search" type="search" placeholder="検索 / id / key(空白区切りで AND)" value=${text}
        aria-label="issue を検索" onInput=${(e) => setText(e.currentTarget.value)} />
      <div class="manage-chips" role="group" aria-label="状態で絞り込み">
        ${chips.map((c) => html`<${Button} key=${c.state} size="sm" pressed=${c.pressed}
          title=${`issue ls --state ${c.state}`} onClick=${() => setState(c.state)}>${c.state} ${c.count}<//>`)}
      </div>
      <div class="manage-chips manage-repo-chips" role="group" aria-label="repo で絞り込み">
        ${repoChips.map((c) => html`<${Button} key=${`r:${c.repo}`} size="sm" pressed=${c.pressed}
          title=${c.repo ? `issue ls --repo ${c.repo}` : "every repo"} onClick=${() => setRepo(c.repo)}>${c.label} ${c.count}<//>`)}
        ${GROUPINGS.map((g) => html`<${Button} key=${`g:${g.by}`} size="sm" pressed=${group === g.by} title=${g.title}
          onClick=${() => setGroup(group === g.by ? "" : g.by)}>${g.label}<//>`)}
      </div>
    </div>
    <${Loading} st=${st} />
    ${note ? html`<p class="manage-note">${note}</p>` : null}
    ${group && groups ? groups.map((g) => html`<section key=${`g:${g.word}`} class="manage-issue-group" aria-label=${`${group} ${g.heading}`}>
        <h3 class="manage-group-head">${g.heading} <span class="manage-group-count">${g.rows.length}</span></h3>
        <div class="manage-list">${g.rows.map(rowOf)}</div>
      </section>`)
      : html`<div class="manage-list">${rows.map(rowOf)}</div>`}
  </div>`;
}

const snapTasks = (s) => (s.snap && s.snap.tasks) || [];
const snapRunners = (s) => (s.snap && s.snap.runners) || [];

// ResumePick: which task the decision runs in. "" = a new task (the default);
// otherwise an ended task's id, picked in kit's task picker over the tasks
// issueResumableTasks offers (ended, not a credential, newest ended first).
function ResumePick({ task, setTask, conv, setConv }) {
  const tasks = useStore(snapTasks);
  const resumable = useMemo(() => issueResumableTasks(tasks, ""), [tasks]);
  const offered = useMemo(() => new Set(resumable.map((t) => t.id)), [resumable]);
  const pick = (value) => { setTask(value); if (!value) setConv(false); };
  // Folded until the operator opens it; the summary names the choice either way.
  return html`<details class="manage-fold manage-issue-task">
    <summary>実行する task: ${task ? html`<code>${task.slice(0, 8)}</code> を再開` : "新しい task を起動"}</summary>
    <div class="manage-radios" role="radiogroup" aria-label="新しい task">
      <label class="manage-choice"><input type="radio" checked=${!task} onChange=${() => pick("")} /><span>新しい task を起動(既定)</span></label>
    </div>
    <${TaskPick} tasks=${resumable} mode="radio" filter=${(t) => offered.has(t.id)} boxed
      value=${task ? [task] : []} onChange=${(ids) => pick(ids[0] || "")} label="再開する終了済み task を検索" />
    <${Check} checked=${conv} disabled=${!task} onChange=${setConv}
      title="--resume-conversation: the agent's own conversation is resumed too; off, it starts fresh in the task's worktree">agent の会話も引き継ぐ(--resume-conversation)<//>
  </details>`;
}

// newDecideRun is the decision form's run options at their defaults: nothing
// of them is sent until one is moved.
function newDecideRun() {
  return { kind: "", turnEnd: "", quiet: "", blocked: "", queueTimeout: "", pty: "default", record: "default", worktree: "default", inject: "default" };
}

const DECIDE_KIND = [["", "interactive (既定)"], ["oneshot", "oneshot"], ["stream", "stream"]].map(([value, label]) => ({ value, label }));

// DecideRunFold is `session new`'s run options a decision takes, as the
// 新規作成 form shows them (the same selects and duration fields).
function DecideRunFold({ f, set }) {
  const moved = Object.entries(newDecideRun()).filter(([k, v]) => f[k] !== v).length;
  return html`<details class="manage-fold">
    <summary>実行の条件と形(session new と同じ)${moved ? ` · ${moved} 件を指定` : " · 既定"}</summary>
    <p class="manage-note">turn end の既定は any: 画面に quiet の時間出力がない・lifecycle が idle・program status が idle か done のどれか一つで run が終わる(stream は lifecycle のみ)。off なら turn が終わっても続き、deadline で終わる。</p>
    <div class="manage-grid">
      <${Field} label="kind"><${Select} label="kind" value=${f.kind} options=${DECIDE_KIND} onChange=${(v) => set({ kind: v })} /><//>
      <${Field} label="turn end"><${Select} label="turn end" value=${f.turnEnd} options=${TURN_END} onChange=${(v) => set({ turnEnd: v })} /><//>
      <${Field} label="quiet"><input type="text" size="6" placeholder="5m" value=${f.quiet} onInput=${(e) => set({ quiet: e.currentTarget.value })} /><//>
      <${Field} label="blocked"><input type="text" size="6" placeholder="5m" value=${f.blocked} onInput=${(e) => set({ blocked: e.currentTarget.value })} /><//>
      <${Field} label="queue timeout" hint="0 = なし"><input type="text" size="6" placeholder="1h" value=${f.queueTimeout} onInput=${(e) => set({ queueTimeout: e.currentTarget.value })} /><//>
    </div>
    <div class="manage-grid">
      <${Field} label="PTY" hint="既定 = 対話は PTY あり、one-shot は PTY なし"><${Select} label="PTY" value=${f.pty} options=${TRI("kind の既定")} onChange=${(v) => set({ pty: v })} /><//>
      <${Field} label="PTY 記録" hint="on には record_persist が要る"><${Select} label="PTY 記録" value=${f.record} options=${TRI("server 既定")} onChange=${(v) => set({ record: v })} /><//>
      <${Field} label="worktree" hint="選ぶには worktree_mode が要る"><${Select} label="worktree" value=${f.worktree} options=${TRI("root の設定")} onChange=${(v) => set({ worktree: v })} /><//>
      <${Field} label="inject" hint="選ぶには worktree_mode が要る"><${Select} label="inject" value=${f.inject} options=${TRI("root の設定")} onChange=${(v) => set({ inject: v })} /><//>
    </div>
  </details>`;
}

function DecideForm({ id, d, onDone }) {
  const [pick, setPick] = useState(null);
  const [text, setText] = useState("");
  const [deadline, setDeadline] = useState("1h");
  const [task, setTask] = useState("");
  const [conv, setConv] = useState(false);
  const [deliver, setDeliver] = useState(issueDeliverChoices()[0].value);
  const [agent, setAgent] = useState("");
  const [args, setArgs] = useState("");
  const [runOpts, setRunOpts] = useState(newDecideRun());
  const setRun = (patch) => setRunOpts({ ...runOpts, ...patch });
  const runners = useStore(snapRunners);
  const [err, setErr] = useState("");
  const panel = useSlice(spawnDefaults);
  const send = async (form, verb) => {
    setErr("");
    try {
      const run = form.drop ? {} : { agent, agentArgs: args.trim() ? tokenize(args.trim()) : [], ...runOpts };
      const req = issueDecideRequest({ id, ...form, ...run, authority: spawnFlags() }, harness.parseCommand);
      report(await harness.issueDecide(req.tokens));
    } catch (e) {
      const line = fail(verb, id, e);
      setErr(line);
      report(line, "error");
      return;
    }
    invoke("refreshSnapshot").catch(() => {});
    onDone();
  };
  const propose = async () => {
    setErr("");
    try { report(await harness.issuePropose([id, "--text", text])); } catch (e) {
      const line = fail("issue propose", id, e);
      setErr(line);
      report(line, "error");
      return;
    }
    onDone();
  };
  return html`<div class="manage-decide">
    ${d.proposals.length ? html`<div class="manage-actions" role="group" aria-label="proposals">
      ${d.proposals.map((p) => html`<${Button} key=${p.n} pressed=${pick === p.n} title=${`by ${p.by}`}
          onClick=${() => setPick(pick === p.n ? null : p.n)}>[${p.n}] ${p.text}<//>`)}
    </div>` : html`<p class="manage-note">proposals: (none)</p>`}
    <label class="kit-field"><span class="kit-field-label">text(proposal を選んだときは後ろに足す。Drop では理由、必須)</span>
      <textarea rows="3" value=${text} onInput=${(e) => setText(e.currentTarget.value)}></textarea></label>
    <label class="manage-inline-field" title="the started task is cancelled this long after it starts">deadline
      <input type="text" size="8" value=${deadline} onInput=${(e) => setDeadline(e.currentTarget.value)} /></label>
    <${ResumePick} task=${task} setTask=${setTask} conv=${conv} setConv=${setConv} />
    <label class="manage-inline-field" title="what the task leaves behind (--deliver)">deliver
      <select value=${deliver} onChange=${(e) => setDeliver(e.currentTarget.value)}>
        ${issueDeliverChoices().map((c) => html`<option key=${c.value} value=${c.value} title=${c.title}>${c.label}</option>`)}
      </select></label>
    <label class="manage-inline-field" title="--agent: the agent profile this decision's run uses, instead of the issue's">agent
      <select value=${agent} onChange=${(e) => setAgent(e.currentTarget.value)}>
        ${issueAgentOptions(runners, d.agent, agent).map((o) => html`<option key=${o.value} value=${o.value}>${o.label}</option>`)}
      </select></label>
    <label class="manage-inline-field" title=${`--agent-arg: this run's agent args, shell-quoted, instead of the issue's own; empty = the issue's when the run uses the issue's agent, none otherwise; "" = none`}>agent args
      <input type="text" size="24" value=${args} placeholder=${d.agentArgs.length ? `the issue's: ${argsLine(d.agentArgs)}` : "--model o3"}
        onInput=${(e) => setArgs(e.currentTarget.value)} /></label>
    <${DecideRunFold} f=${runOpts} set=${setRun} />
    <p class="manage-note">権限: ${authoritySummary(capDefs(), panel, scopeSpec)}
      <${Button} size="sm" title="spawn 既定の権限を変える(権限の画面)" onClick=${() => invoke("navigate", "perms", "")}>変更<//></p>
    ${err ? html`<p class="manage-warn" role="alert">${err}</p>` : null}
    <div class="manage-actions">
      <${Button} variant="primary" needs=${task ? "decide resume" : "decide start"} title=${task ? "resumes the chosen ended task now, with the authority above (needs resume)" : "starts a task now, with the authority above"}
        onClick=${() => send({ proposal: pick, text, deadline, deliver, seenEditedAt: d.row.editedAtNs, task, resumeConversation: conv }, "issue decide")}>${task ? `Decide and resume ${task.slice(0, 8)}` : "Decide and start"}<//>
      <${Button} needs="IssueDecide" title="close it as dropped, starting nothing; the text is kept as the reason (required)"
        onClick=${() => send({ drop: true, text, seenEditedAt: d.row.editedAtNs }, "issue decide")}>Drop<//>
      <${Button} needs="IssuePropose" title="add the text as a proposal instead of deciding" onClick=${propose}>Propose<//>
    </div>
  </div>`;
}

function IssueDetail({ id }) {
  const st = useLoad(() => harness.issueShow(id, {}), [id]);
  useReloadOn(st.reload);
  const d = st.data ? issueDetailModel(st.data) : null;
  const reopen = async () => {
    try { report(await harness.issueReopen(id)); } catch (e) { report(fail("issue reopen", id, e), "error"); return; }
    issuesChanged();
  };
  const archive = async () => {
    try { report(await harness.issueArchive(id)); } catch (e) { report(fail("issue archive", id, e), "error"); return; }
    issuesChanged();
    await invoke("navigate", "issues", "");
  };
  const unarchive = async () => {
    try { report(await harness.issueUnarchive(id)); } catch (e) { report(fail("issue unarchive", id, e), "error"); return; }
    kept.archived = false;
    issuesChanged();
    await invoke("navigate", "issues", id);
  };
  const rm = async () => {
    if (!await askConfirm({ title: "issue を削除", message: `Delete issue ${id}?`, danger: true, confirmLabel: "🗑 Delete" })) return;
    try { report(await harness.issueRm(id)); } catch (e) { report(fail("issue rm", id, e), "error"); return; }
    issuesChanged();
    await invoke("navigate", "issues", "");
  };
  return html`<div class="manage-detail">
    <h2 class="manage-h">issue <code>${id.slice(0, 8)}</code></h2>
    <${Loading} st=${st} />
    ${d ? html`
      <div class="manage-row-inline"><${Badge} tone=${stateTone(d.row.stateKind)}>${d.row.state}<//>
        ${d.archived ? html`<${Badge} tone="muted">archived<//>` : null} <strong>${d.row.title}</strong></div>
      ${d.archived ? html`<p class="manage-note">archive にある issue は読むだけです。↩ Unarchive で live の一覧に戻す(closed のまま)、🗑 Delete で消します。</p>` : null}
      <p class="manage-note">repo: ${d.row.repo}  agent: ${d.agent || "-"}  agent args: ${d.agentArgs.length ? argsLine(d.agentArgs) : "none"}${d.row.key ? `  key: ${d.row.key}` : ""}  filed ${d.row.filed}</p>
      <h3 class="manage-h3">${d.bodyLabel}</h3>
      <pre class="manage-pre">${d.body}</pre>
      ${d.decision ? html`<p class="manage-note">${d.decision}</p>` : null}
      ${d.tasks.length ? html`<div class="manage-actions">tasks:
        ${d.tasks.map((t) => html`<${Button} key=${t} size="sm" onClick=${() => invoke("navigate", "task", t)}>${String(t).slice(0, 8)}<//>`)}</div>` : null}
      ${d.actions.includes("decide") ? html`<${DecideForm} id=${id} d=${d} onDone=${() => { st.reload(); issuesChanged(); }} />`
        : html`<h3 class="manage-h3">proposals</h3>${d.proposals.length ? d.proposals.map((p) => html`<div key=${p.n} class="manage-mono">[${p.n}] ${p.text} (by ${p.by})</div>`) : html`<p class="manage-note">(none)</p>`}`}
      <div class="manage-actions">
        ${d.actions.includes("edit") ? html`<${Button} needs="IssueEdit" onClick=${() => invoke("navigate", "compose", `edit-issue:${id}`)}>✎ Edit<//>` : null}
        ${d.actions.includes("reopen") ? html`<${Button} needs="IssueReopen" onClick=${reopen}>↺ Reopen<//>` : null}
        ${d.actions.includes("archive") ? html`<${Button} needs="IssueArchive" title="issue archive: out of the live list (and its 1000 cap); issue ls --archived still lists it"
          onClick=${archive}>📦 Archive<//>` : null}
        ${d.actions.includes("unarchive") ? html`<${Button} needs="IssueUnarchive" title="issue unarchive: back in the live list, closed" onClick=${unarchive}>↩ Unarchive<//>` : null}
        <${Button} onClick=${st.reload}>↻ 更新<//>
        ${d.actions.includes("rm") ? html`<${Button} variant="danger" needs="IssueRm" onClick=${rm}>🗑 Delete<//>` : null}
      </div>
      <h3 class="manage-h3">history</h3>
      <div class="manage-history">${d.history.map((h) => html`<div key=${h.n} class="manage-mono">${h.text}</div>`)}</div>
    ` : null}
  </div>`;
}

export function IssuesView({ param }) {
  return html`<${MasterDetail} view="issues" detailId=${param}
    list=${html`<${IssueList} current=${param} />`}
    detail=${param ? html`<${IssueDetail} key=${param} id=${param} />` : null} />`;
}

export function openIssues(opts) {
  const id = typeof opts === "string" ? opts : (opts && opts.id) || "";
  return invoke("navigate", "issues", id);
}
