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
import { repoLabel } from "../kernel/repo_label.js";
import { useEffect, useId, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { useStore } from "../kernel/use_store.js";
import { capHas, agentLabel, conditionChecklistModel, conditionFromChecklist } from "../kernel/classic.js";
import { harness } from "./bridge.js";
import { capDefs, scopeSpec } from "./state.js";
import {
  PRESETS, capsLabelOf, presetHeld, togglePreset, toggleBit, allMaskOf, withoutNames,
  scopeText, newOverride, filterChecklistTasks, conditionKindOf, claimedByOthers, overrideSpecs,
} from "./caps_model.js";

const snapTasks = (s) => (s.snap && s.snap.tasks) || [];

// CapsChips: [all] [none] and one chip per capability. exclude: names the
// holder can never have (a credential's masked bits): no chip, and [all]
// leaves them out. claimed: bits another override row holds (disabled).
export function CapsChips({ mask, onChange, exclude = [], claimed = 0 }) {
  const defs = capDefs().filter((c) => !exclude.includes(c.name));
  const all = allMaskOf(defs);
  return html`<div class="manage-chips">
    <${Button} size="sm" onClick=${() => onChange(all)}>[all]<//>
    <${Button} size="sm" onClick=${() => onChange(0)}>[none]<//>
    ${defs.map((c) => {
      const blocked = capHas(claimed, c.bit);
      return html`<${Button} key=${c.name} size="sm" pressed=${capHas(mask, c.bit)} disabled=${blocked}
        title=${blocked ? "別の絞り込みが既にこの capability を持っています" : c.name}
        onClick=${() => onChange(toggleBit(mask, c.bit))}>${c.name}<//>`;
    })}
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

// TaskChecklist: a checkbox per listed task (finished ones included), bound
// to ids. A checked id no longer listed keeps its row, marked unknown —
// dropping it silently would narrow the scope on apply (main.js:6294-6328).
// taskList, when given, is the listing to draw instead of the live one (a
// dialog freezes it at open).
export function TaskChecklist({ ids, onChange, excludeId = "", taskList }) {
  const live = useStore(snapTasks);
  const tasks = taskList || live;
  const set = new Set(ids || []);
  const [text, setText] = useState("");
  const toggle = (id, on) => {
    const next = new Set(set);
    if (on) next.add(id); else next.delete(id);
    onChange([...next]);
  };
  const all = tasks.filter((t) => t.id !== excludeId);
  const listed = filterChecklistTasks(all, text, set);
  const known = new Set(all.map((t) => t.id));
  const unknown = [...set].filter((id) => !known.has(id) && id !== excludeId).sort();
  if (!all.length && !unknown.length) return html`<p class="manage-note">(タスクなし)</p>`;
  return html`<input class="manage-checklist-search" type="search" placeholder="検索 / id(空白区切りで AND)" value=${text}
      aria-label="対象タスクを検索" onInput=${(e) => setText(e.currentTarget.value)} />
    ${text.trim() ? html`<p class="manage-note">${listed.length} 件 / 全 ${all.length} 件(選択済みは常に表示)</p>` : null}
    <div class="manage-checklist">
    ${listed.map((t) => html`<${Check} key=${t.id} checked=${set.has(t.id)} onChange=${(on) => toggle(t.id, on)}>
      <code>${t.id.slice(0, 8)}</code> ${t.status} ${agentLabel(t.agentProfile, t.skillsInjected)} ${repoLabel(t.repoPath || "")} ${(t.name || t.prompt || "").slice(0, 30)}
    <//>`)}
    ${unknown.map((id) => html`<${Check} key=${id} checked onChange=${(on) => toggle(id, on)}>
      <code>${id.slice(0, 8)}</code> <span class="manage-warn">(不明なタスク)</span>
    <//>`)}
  </div>`;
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

function ActionCondition({ cond, onChange }) {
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

// OverrideRows: --scope-for. Each row is a mask plus a scope; the chips another
// row holds are disabled (the server refuses an overlap). A condition appears
// only where one kind applies to every bit of the row (ports for forward
// bits, actions for exec_run alone), and is dropped when it no longer does.
export function OverrideRows({ rows, onChange, taskList }) {
  const defs = capDefs();
  const id = useId();
  const setRow = (i, patch) => onChange(rows.map((r, j) => {
    if (j !== i) return r;
    const next = { ...r, ...patch };
    if (!conditionKindOf(defs, next)) next.cond = "";
    return next;
  }));
  return html`<div class="manage-overrides">
    ${rows.map((r, i) => {
      const kind = conditionKindOf(defs, r);
      return html`<div key=${i} class="manage-override">
        <div class="manage-row-inline">
          <span class="manage-label">絞り込み ${i + 1}</span>
          <${Button} size="sm" variant="danger" onClick=${() => onChange(rows.filter((_, j) => j !== i))}>✕ 削除<//>
        </div>
        <${CapsChips} mask=${r.caps} claimed=${claimedByOthers(rows, i)} onChange=${(caps) => setRow(i, { caps })} />
        <div class="manage-radios" role="radiogroup" aria-label="base">
          ${["subtree", "none", "global"].map((b) => html`<${Radio} key=${b} name=${`${id}-${i}`} value=${b} current=${r.base} onPick=${(v) => setRow(i, { base: v })}>${b}<//>`)}
          <${Check} checked=${r.excludeSelf} onChange=${(on) => setRow(i, { excludeSelf: on })}>自分自身を除く<//>
        </div>
        ${kind === "ports" ? html`<label class="manage-inline-field">条件(任意)
          <input type="text" value=${r.cond} placeholder="ports:8000-8100,22"
            title="この絞り込みの forward が使える port(forward_local は接続先、forward_remote は待受)"
            onInput=${(e) => setRow(i, { cond: e.currentTarget.value })} /></label>` : null}
        ${kind === "actions" ? html`<${ActionCondition} cond=${r.cond} onChange=${(cond) => setRow(i, { cond })} />` : null}
        ${r.base === "global" ? null : html`<details class="manage-fold">
          <summary>対象タスクを追加 (${r.ids.length})</summary>
          <${TaskChecklist} ids=${r.ids} taskList=${taskList} onChange=${(ids) => setRow(i, { ids })} />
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
export function AuthorityBlock({ value, onChange, excludeId = "", excludeCaps = [], parts = {}, sessionMode = false, scopeLabels, taskList }) {
  const a = value;
  const set = (patch) => onChange({ ...a, ...patch });
  const scopeLine = scopeText(a.scope, scopeSpec, sessionMode) || "subtree (default)";
  const sf = parts.overrides ? overrideSpecs(capDefs(), a.overrides) : [];
  return html`<div class="manage-authority">
    <${CapsPicker} mask=${a.caps} exclude=${excludeCaps} onChange=${(caps) => set({ caps })} />
    <${ScopeControls} scope=${a.scope} excludeId=${excludeId} labels=${scopeLabels} taskList=${taskList} onChange=${(scope) => set({ scope })} />
    ${parts.overrides ? html`<details class="manage-fold" open=${a.overrides.length > 0}>
      <summary>個別 capability を絞る(--scope-for)(${a.overrides.length})</summary>
      <${OverrideRows} rows=${a.overrides} taskList=${taskList} onChange=${(overrides) => set({ overrides })} />
    </details>` : null}
    <p class="manage-echo"><code>scope: ${scopeLine}${sf.length ? "  +" + sf.join(" ") : ""}</code></p>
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
    </details>` : null}
  </div>`;
}
