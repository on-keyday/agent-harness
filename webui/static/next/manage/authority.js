// The authority block: ONE set of controls for every place an authority is
// written — 新規作成, the re-grant / what-if dialog, Resume…, a credential's
// issue form, the delegation bound and the spawn defaults on 権限 (IA §7-3).
// The old page had five of these in two implementations, and they drifted
// (manage:#7: a radio named spawn-vis-base in the code and spawn-vis in the
// HTML, so `caps set-defaults` never moved the visibility radios).
//
// The value is plain data (caps_model.js); every edit calls onChange with a
// new value. Nothing is rebuilt by a poll: Preact keeps each input, so a
// half-typed port condition keeps its focus (manage:#8).
//
// Shape (IA §17.2): the purpose presets, the resulting caps right under them,
// and the per-capability chips folded away.
import { useEffect, useId, useRef, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { isKey } from "../kit/keys.js";
import { Button } from "../kit/button.js";
import { TaskPick } from "../kit/task_pick.js";
import { useStore } from "../kernel/use_store.js";
import { capHas, conditionChecklistModel, conditionFromChecklist, conditionInputHint, toConditionModel, conditionFromTo, toItemsToAdd, runnerConditionModel, toggleRunnerItem, shownRunnersModel, toggleShownRunner, agentConditionModel, agentCondition, toggleAgentItem } from "../kernel/classic.js";
import { harness } from "./bridge.js";
import { runnersInOrder, agentOptions } from "./runners_model.js";
import { capDefs, scopeSpec } from "./state.js";
import {
  PRESETS, capsLabelOf, presetHeld, togglePreset, toggleBit, allMaskOf, withoutNames, groupCaps,
  scopeText, newOverride, conditionKindOf, capsEditRefusal, claimedByOthers, overrideSpecs,
  isSpawnRow, normalOverride, notWithSpawn, authorityFlags,
} from "./caps_model.js";

const snapTasks = (s) => (s.snap && s.snap.tasks) || [];
const NO_RUNNERS = [];
const snapRunners = (s) => (s.snap && s.snap.runners) || NO_RUNNERS;

// CapsChips: [all] [none] and one chip per capability, a line per group with
// how many of it are on. exclude: names the
// holder can never have (a credential's masked bits): no chip, and [all]
// leaves them out. claimed: bits another override row holds (disabled); alone:
// bits that cannot join this row because spawn stands alone (disabled).
export function CapsChips({ mask, onChange, exclude = [], claimed = 0, alone = 0 }) {
  const defs = capDefs().filter((c) => !exclude.includes(c.name));
  const all = allMaskOf(defs);
  return html`<div class="manage-chips">
    <${Button} size="sm" onClick=${() => onChange(all)}>[all]<//>
    <${Button} size="sm" onClick=${() => onChange(0)}>[none]<//>
    ${groupCaps(defs, defs).map((g) => html`<div key=${g.group} class="manage-capgroup" role="group" aria-label=${g.group}>
      <span class="manage-capgroup-name">${g.group} <span class="manage-note">${g.items.filter((c) => capHas(mask, c.bit)).length}/${g.items.length}</span></span>
      <div class="manage-capgroup-chips">
        ${g.items.map((c) => {
          const taken = capHas(claimed, c.bit);
          const blocked = taken || capHas(alone, c.bit);
          return html`<${Button} key=${c.name} size="sm" pressed=${capHas(mask, c.bit)} disabled=${blocked}
            title=${taken ? "別の絞り込みが既にこの capability を持っています" : blocked ? "spawn の絞り込みは spawn だけで作ります" : c.name}
            onClick=${() => onChange(toggleBit(mask, c.bit))}>${c.name}<//>`;
        })}
      </div>
    </div>`)}
  </div>`;
}

// CapsPicker: presets, the result, the folded chips (IA §17.2).
export function CapsPicker({ mask, onChange, exclude = [] }) {
  const defs = capDefs();
  const set = (m) => onChange(withoutNames(defs, m, exclude));
  const shown = defs.filter((c) => !exclude.includes(c.name)).length;
  return html`<div class="manage-caps">
    <div class="manage-presets" role="group" aria-label="目的">
      ${PRESETS.map((p) => html`<${Button} key=${p.key} pressed=${presetHeld(defs, mask, p)}
          title=${p.caps.join(", ")} onClick=${() => set(togglePreset(defs, mask, p))}>${p.label}<//>`)}
    </div>
    <div class="manage-result" aria-live="polite">caps: <code>${capsLabelOf(defs, mask)}</code></div>
    <details class="manage-fold">
      <summary>個別に選ぶ (${shown})</summary>
      <${CapsChips} mask=${mask} onChange=${set} exclude=${exclude} />
    </details>
  </div>`;
}

// Radio: one labelled radio button, 44px tall on a phone.
function Radio({ name, value, current, onPick, children, title }) {
  return html`<label class="manage-choice" title=${title}>
    <input type="radio" name=${name} value=${value} checked=${current === value} onChange=${() => onPick(value)} />
    <span>${children}</span>
  </label>`;
}

export function Check({ checked, onChange, children, title, disabled }) {
  return html`<label class="manage-choice" title=${title}>
    <input type="checkbox" checked=${!!checked} disabled=${disabled} onChange=${(e) => onChange(e.currentTarget.checked)} />
    <span>${children}</span>
  </label>`;
}

// TaskChecklist: kit's task picker (the task tab's rows, a search box, the
// state chips) over the listed tasks, finished ones included, bound to ids.
// A checked id no longer listed keeps its row, marked unknown — dropping it
// silently would narrow the scope on apply (main.js:6294-6328). taskList,
// when given, is the listing to draw instead of the live one (a dialog
// freezes it at open). compact: the rows without their middle line.
export function TaskChecklist({ ids, onChange, excludeId = "", taskList, compact = false }) {
  const live = useStore(snapTasks);
  return html`<${TaskPick} tasks=${taskList || live} value=${ids} onChange=${onChange} exclude=${excludeId}
    boxed compact=${compact} label="対象タスクを検索" />`;
}

// ScopeControls: base + 自分自身を除く, the visibility rank, and the two task
// lists. "base に従う" (visBase "") is a value of its own and the default.
export function ScopeControls({ scope, onChange, excludeId = "", labels = {}, taskList }) {
  const id = useId();
  const set = (patch) => onChange({ ...scope, ...patch });
  const L = { ids: "対象タスクを選択", visIds: "追加で見えるだけのタスク", ...labels };
  return html`<div class="manage-scope">
    <div class="manage-radios" role="radiogroup" aria-label="scope base">
      <span class="manage-label">scope:</span>
      ${["subtree", "none", "global"].map((b) => html`<${Radio} key=${b} name=${`${id}-base`} value=${b} current=${scope.base} onPick=${(v) => set({ base: v })}>${b}<//>`)}
      <${Check} checked=${scope.excludeSelf} onChange=${(on) => set({ excludeSelf: on })}
        title="subtree なら descendants、none なら空集合(ビットは持つが何にも向かない)">自分自身を除く<//>
    </div>
    <div class="manage-radios" role="radiogroup" aria-label="見える範囲">
      <span class="manage-label">見える範囲:</span>
      ${[["", "base に従う"], ["subtree", "subtree"], ["none", "none"], ["global", "global"]].map(([v, t]) =>
        html`<${Radio} key=${v || "follow"} name=${`${id}-vis`} value=${v} current=${scope.visBase} onPick=${(x) => set({ visBase: x })}>${t}<//>`)}
    </div>
    ${scope.base === "global" ? null : html`<details class="manage-fold">
      <summary>${L.ids} (${scope.ids.length})</summary>
      <${TaskChecklist} ids=${scope.ids} excludeId=${excludeId} taskList=${taskList} onChange=${(ids) => set({ ids })} />
    </details>`}
    <details class="manage-fold">
      <summary>${L.visIds} (${scope.visIds.length})</summary>
      <${TaskChecklist} ids=${scope.visIds} excludeId=${excludeId} taskList=${taskList} onChange=${(visIds) => set({ visIds })} />
      <p class="manage-note">操作はできないが ls には出る対象(--scope の +vis-ids:)。</p>
    </details>
  </div>`;
}

// The action list a grant condition's checklist offers, read once and on ↻.
let actionList = null;
let actionListError = "";
const actionListSubs = new Set();
export function reloadActionList() {
  return harness.actionViews().then(
    (r) => { actionList = r.views || []; actionListError = ""; },
    (e) => { actionList = []; actionListError = String((e && e.message) || e); },
  ).finally(() => { for (const fn of [...actionListSubs]) fn(); });
}
function useActionList() {
  const [, bump] = useState(0);
  useEffect(() => {
    const fn = () => bump((n) => n + 1);
    actionListSubs.add(fn);
    if (actionList === null) reloadActionList();
    return () => actionListSubs.delete(fn);
  }, []);
  return { views: actionList, error: actionListError };
}

export function ActionCondition({ cond, onChange }) {
  const { views, error } = useActionList();
  if (views === null) return html`<p class="manage-note">action の一覧を読み込み中…</p>`;
  const m = conditionChecklistModel(views, cond || "", error);
  return html`<div class="manage-checklist">
    <div class="manage-row-inline">
      <span class="manage-label">条件: 実行できる action(任意)</span>
      <${Button} size="sm" title="action の一覧を読み直す" onClick=${() => reloadActionList()}>↻<//>
    </div>
    ${m.failed ? html`<p class="manage-warn">action の一覧を読めません: ${error}</p>` : null}
    ${m.empty ? html`<p class="manage-note">no actions — define one in ⚙ Actions</p>` : null}
    ${m.rows.map((r, i) => html`<${Check} key=${r.id} checked=${r.checked}
        title=${r.deleted ? "この action は削除済み: 外すと条件から消える" : ""}
        onChange=${(on) => onChange(conditionFromChecklist(m.rows.map((x, j) => (j === i ? { ...x, checked: on } : x))))}>${r.label}<//>`)}
  </div>`;
}

// ToCondition: a forward or runner_admin override's host and port condition,
// as HOST:PORT item chips and a host field and a port field that add items.
// No items = no condition.
export function ToCondition({ cond, onChange }) {
  const m = toConditionModel(cond);
  const [host, setHost] = useState("");
  const [ports, setPorts] = useState("");
  const adding = toItemsToAdd(host, ports).filter((it) => !m.items.includes(it));
  const add = () => {
    if (!adding.length) return;
    onChange(conditionFromTo([...m.items, ...adding]));
    setHost("");
    setPorts("");
  };
  const hint = conditionInputHint("to");
  const onKey = (e) => { if (isKey(e)) { e.preventDefault(); add(); } };
  return html`<div class="manage-checklist">
    <span class="manage-label" title=${hint.title}>条件: 使える接続先の host と port(任意)</span>
    ${m.other ? html`<p class="manage-note">今の条件: <code>${m.other}</code>(追加すると置き換わる)</p>` : null}
    <div class="manage-row-inline">
      ${m.items.map((it) => html`<${Button} key=${it} size="sm" title="外す"
          onClick=${() => onChange(conditionFromTo(m.items.filter((x) => x !== it)))}>${it} ✕<//>`)}
    </div>
    <div class="manage-row-inline">
      <input type="text" value=${host} placeholder="host: db.internal / .example.com / 10.0.0.0/24 / 空 = どの host も"
        title=${hint.title} aria-label="host"
        onInput=${(e) => setHost(e.currentTarget.value)} onKeyDown=${onKey} />
      <input type="text" value=${ports} placeholder="port: 5432 / 8000-8100,22 / 空 = どの port も"
        title="port、範囲 (P-Q)、カンマ区切り。空 = どの port も" aria-label="port"
        onInput=${(e) => setPorts(e.currentTarget.value)} onKeyDown=${onKey} />
      <${Button} size="sm" disabled=${!adding.length} onClick=${add}>＋ 追加<//>
    </div>
  </div>`;
}

// RunnerCondition: a runner_maint override's condition, as a checklist of
// operations per machine. Nothing checked = no condition.
export function RunnerCondition({ cond, onChange }) {
  const m = runnerConditionModel(runnersInOrder(useStore(snapRunners)), cond);
  return html`<div class="manage-checklist">
    <span class="manage-label" title=${conditionInputHint("runners").title}>条件: 対象の runner と操作(任意)</span>
    <p class="manage-note">名指しした runner には scope に関係なく届く。何も選ばなければ条件なし(scope が届く runner のすべての操作)。</p>
    ${m.other ? html`<p class="manage-note">今の条件: <code>${m.other}</code>(選ぶと置き換わる)</p>` : null}
    ${m.groups.map((g) => html`<div key=${g.id} class="manage-row-inline" role="group" aria-label=${g.label}>
      <span class="manage-label">${g.label}</span>
      ${g.rows.map((r) => html`<${Check} key=${r.item} checked=${r.checked}
        onChange=${() => onChange(toggleRunnerItem(m.checked, r.item))}>${r.label}<//>`)}
    </div>`)}
  </div>`;
}

// ShownRunnersCondition: a runner_view override's condition, as a checklist of
// runners. Nothing checked = no condition: every runner is shown.
export function ShownRunnersCondition({ cond, onChange }) {
  const m = shownRunnersModel(runnersInOrder(useStore(snapRunners)), cond);
  return html`<div class="manage-checklist">
    <span class="manage-label" title=${conditionInputHint("shown").title}>条件: 見せる runner(任意、最大 8)</span>
    <p class="manage-note">選んだ runner だけが見える。何も選ばなければ条件なし(どの runner も見える)。</p>
    ${m.other ? html`<p class="manage-note">今の条件: <code>${m.other}</code>(選ぶと置き換わる)</p>` : null}
    ${m.rows.map((r) => html`<${Check} key=${r.item} checked=${r.checked}
      onChange=${() => onChange(toggleShownRunner(m.checked, r.item))}>${r.label}<//>`)}
  </div>`;
}

// AgentsCondition: a spawn / resume / resume_exact override's condition, the
// agent profiles the connected runners offer as a checklist and the args
// allowed as text. Nothing checked = no condition, which spawn does not take.
export function AgentsCondition({ cond, onChange, spawn = false }) {
  const offered = agentOptions(useStore(snapRunners)).filter((o) => o.value).map((o) => ({ item: harness.condNameText(o.value), label: o.label }));
  const m = agentConditionModel(offered, cond);
  const hint = conditionInputHint("agents");
  return html`<div class="manage-checklist">
    <span class="manage-label" title=${hint.title}>条件: 起動できる agent(${spawn ? "1 つ以上" : "任意"}、最大 8)</span>
    <p class="manage-note">${spawn ? "選んだ agent だけを起動できる。" : "選んだ agent だけを起動できる。何も選ばなければ条件なし(どの agent も)。"}</p>
    ${m.other ? html`<p class="manage-note">今の条件: <code>${m.other}</code>(選ぶと置き換わる)</p>` : null}
    ${m.rows.map((r) => html`<${Check} key=${r.item} checked=${r.checked}
      onChange=${() => onChange(agentCondition(toggleAgentItem(m.checked, r.item), m.args))}>${r.label}<//>`)}
    <div class="manage-row-inline">
      <input type="text" value=${m.args} placeholder="許す --agent-arg: --model:opus,--verbose / 空 = どの引数も拒否"
        title=${hint.title} aria-label="許す agent の引数"
        onInput=${(e) => onChange(agentCondition(m.checked, e.currentTarget.value))} />
    </div>
    ${!m.checked.length && (spawn || m.args) ? html`<p class="manage-warn">agent を 1 つ以上選ぶ</p>` : null}
  </div>`;
}

// StoresCondition: a transcript_read override's condition, as a checklist of
// transcript stores. Nothing checked = no condition: every store is read.
export function StoresCondition({ cond, onChange }) {
  const m = agentConditionModel(harness.storeKinds().map((k) => ({ item: harness.condNameText(k), label: k })), cond);
  return html`<div class="manage-checklist">
    <span class="manage-label" title=${conditionInputHint("stores").title}>条件: 読める transcript の種類(任意、最大 8)</span>
    <p class="manage-note">選んだ種類だけを読める。何も選ばなければ条件なし(どの種類も)。</p>
    ${m.other ? html`<p class="manage-note">今の条件: <code>${m.other}</code>(選ぶと置き換わる)</p>` : null}
    ${m.rows.map((r) => html`<${Check} key=${r.item} checked=${r.checked}
      onChange=${() => onChange(agentCondition(toggleAgentItem(m.checked, r.item), ""))}>${r.label}<//>`)}
  </div>`;
}

// agentsUnboundText: the warning ls would show on this authority
// (cli.AgentsUnboundLabel), "" for none.
export function agentsUnboundText(a) {
  const f = authorityFlags(capDefs(), a, scopeSpec);
  return harness.agentsUnbound({ caps: f.capsMask, scope: f.scope, scopeFor: f.scopeFor, grantConditions: f.grantConditions });
}

// OverrideRows: --scope-for. Each row is a mask plus a scope; the chips another
// row holds are disabled (the server refuses an overlap). A condition appears
// only where one kind applies to every bit of the row (to: for forward bits
// and runner_admin, runners for runner_maint, shown for runner_view, agents for
// spawn / resume / resume_exact, stores for transcript_read, actions for
// exec_run / exec_host); a capability edit that would lose the row's condition is
// refused, and the row says why until the rows next change.
export function OverrideRows({ rows, onChange, taskList }) {
  const defs = capDefs();
  const id = useId();
  const setRow = (i, patch) => onChange(rows.map((r, j) => {
    if (j !== i) return r;
    return normalOverride(defs, { ...r, ...patch });
  }));
  const [refused, setRefused] = useState(null); // { rows, i, text }: for that value of rows only
  const refusedAt = useRef(null);
  // The chips can fill a phone's screen: bring the line under them into view.
  useEffect(() => { if (refused && refusedAt.current) refusedAt.current.scrollIntoView({ block: "nearest" }); }, [refused]);
  const setCaps = (i, caps) => {
    const text = capsEditRefusal(defs, rows[i], caps);
    if (text) setRefused({ rows, i, text });
    else setRow(i, { caps });
  };
  return html`<div class="manage-overrides">
    ${rows.map((r, i) => {
      const kind = conditionKindOf(defs, r);
      const spawn = isSpawnRow(defs, r);
      return html`<div key=${i} class="manage-override">
        <div class="manage-row-inline">
          <span class="manage-label">絞り込み ${i + 1}</span>
          <${Button} size="sm" variant="danger" onClick=${() => onChange(rows.filter((_, j) => j !== i))}>✕ 削除<//>
        </div>
        <${CapsChips} mask=${r.caps} claimed=${claimedByOthers(rows, i)} alone=${notWithSpawn(defs, r)} onChange=${(caps) => setCaps(i, caps)} />
        ${refused && refused.rows === rows && refused.i === i ? html`<p class="manage-warn" role="alert" ref=${refusedAt}>${refused.text}</p>` : null}
        ${spawn ? null : html`<div class="manage-radios" role="radiogroup" aria-label="base">
          ${["subtree", "none", "global"].map((b) => html`<${Radio} key=${b} name=${`${id}-${i}`} value=${b} current=${r.base} onPick=${(v) => setRow(i, { base: v })}>${b}<//>`)}
          <${Check} checked=${r.excludeSelf} onChange=${(on) => setRow(i, { excludeSelf: on })}>自分自身を除く<//>
        </div>`}
        ${kind === "agents" ? html`<${AgentsCondition} cond=${r.cond} spawn=${spawn} onChange=${(cond) => setRow(i, { cond })} />` : null}
        ${kind === "stores" ? html`<${StoresCondition} cond=${r.cond} onChange=${(cond) => setRow(i, { cond })} />` : null}
        ${kind === "to" ? html`<${ToCondition} cond=${r.cond} onChange=${(cond) => setRow(i, { cond })} />` : null}
        ${kind === "runners" ? html`<${RunnerCondition} cond=${r.cond} onChange=${(cond) => setRow(i, { cond })} />` : null}
        ${kind === "shown" ? html`<${ShownRunnersCondition} cond=${r.cond} onChange=${(cond) => setRow(i, { cond })} />` : null}
        ${kind === "actions" ? html`<${ActionCondition} cond=${r.cond} onChange=${(cond) => setRow(i, { cond })} />` : null}
        ${r.base === "global" || spawn ? null : html`<details class="manage-fold">
          <summary>対象タスクを追加 (${r.ids.length})</summary>
          <${TaskChecklist} ids=${r.ids} taskList=${taskList} compact onChange=${(ids) => setRow(i, { ids })} />
        </details>`}
        <p class="manage-note"><code>${overrideSpecs(defs, [r])[0] || "(capability を選ぶ)"}</code></p>
      </div>`;
    })}
    <${Button} onClick=${() => onChange([...rows, newOverride()])}>＋ 絞り込みを追加<//>
  </div>`;
}

// AuthorityBlock: the whole authority. parts picks the optional sections:
// overrides (--scope-for), deleg (the delegation bound), limits (spawn
// limits). sessionMode: a plain subtree scope is the spawn default and is
// shown as such.
// limitsNow: { text, help } for a read-only line of the task's current numbers in the
// spawn-limits section; null when the block edits something that is not an existing task.
export function AuthorityBlock({ value, onChange, excludeId = "", excludeCaps = [], parts = {}, sessionMode = false, scopeLabels, taskList, limitsNow = null }) {
  const a = value;
  const set = (patch) => onChange({ ...a, ...patch });
  const scopeLine = scopeText(a.scope, scopeSpec, sessionMode) || "subtree (default)";
  const sf = parts.overrides ? overrideSpecs(capDefs(), a.overrides) : [];
  const unbound = parts.overrides ? agentsUnboundText(a) : "";
  return html`<div class="manage-authority">
    <${CapsPicker} mask=${a.caps} exclude=${excludeCaps} onChange=${(caps) => set({ caps })} />
    <${ScopeControls} scope=${a.scope} excludeId=${excludeId} labels=${scopeLabels} taskList=${taskList} onChange=${(scope) => set({ scope })} />
    ${parts.overrides ? html`<details class="manage-fold" open=${a.overrides.length > 0}>
      <summary>個別 capability を絞る(--scope-for)(${a.overrides.length})</summary>
      <${OverrideRows} rows=${a.overrides} taskList=${taskList} onChange=${(overrides) => set({ overrides })} />
    </details>` : null}
    <p class="manage-echo"><code>scope: ${scopeLine}${sf.length ? "  +" + sf.join(" ") : ""}</code></p>
    ${unbound ? html`<p class="manage-warn" role="status">${unbound}: agent の条件がない側の capability からは、どの agent も起動できる</p>` : null}
    ${parts.deleg ? html`<details class="manage-fold">
      <summary>委譲の上限(--delegate-caps / --delegate-scope): ${capsLabelOf(capDefs(), a.deleg.caps)}</summary>
      <${CapsChips} mask=${a.deleg.caps} onChange=${(caps) => set({ deleg: { ...a.deleg, caps } })} />
      <${ScopeControls} scope=${a.deleg.scope} excludeId=${excludeId} taskList=${taskList}
        labels=${{ ids: "渡してよい対象タスク", visIds: "見えるだけなら渡してよいタスク" }}
        onChange=${(scope) => set({ deleg: { ...a.deleg, scope } })} />
      <p class="manage-echo"><code>delegate=${capsLabelOf(capDefs(), a.deleg.caps)}  delegate-scope=${scopeText(a.deleg.scope, scopeSpec, false)}</code></p>
    </details>` : null}
    ${parts.limits ? html`<details class="manage-fold">
      <summary>spawn の上限(--spawn-depth / --max-descendants)</summary>
      <div class="manage-row-inline">
        <label class="manage-inline-field">spawn depth
          <input type="text" inputmode="numeric" size="9" placeholder="unbounded" value=${a.limits.depth}
            onInput=${(e) => set({ limits: { ...a.limits, depth: e.currentTarget.value } })} /></label>
        <label class="manage-inline-field">max descendants
          <input type="text" inputmode="numeric" size="9" placeholder="unbounded" value=${a.limits.max}
            onInput=${(e) => set({ limits: { ...a.limits, max: e.currentTarget.value } })} /></label>
      </div>
      <p class="manage-note">空欄は unbounded。</p>
      ${limitsNow ? html`<p class="manage-note manage-limits-now" title=${limitsNow.help}>${limitsNow.text}</p>` : null}
    </details>` : null}
  </div>`;
}
