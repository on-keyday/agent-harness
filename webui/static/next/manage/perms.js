// 権限 (IA §6.2, §15.9): the spawn defaults (the same state as 新規作成's 権限
// section, `caps set-defaults` and an issue decision) and the caps audit —
// per capability, the tasks holding it (manage:#46 = tasks:F5 = data:#12).
// The audit's rows are Go's (harness.capsAudit, cli.CapsAudit), re-read with
// each snapshot while this screen is open; a holder leads to the task tree
// (tasks' showInTree) or its reach (enterReach). Prompt text reaches the
// labels, so everything is text nodes (Preact), never HTML.
import { useEffect, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Badge } from "../kit/badge.js";
import { Card } from "../kit/card.js";
import { useStore, useSlice } from "../kernel/use_store.js";
import { invoke } from "../kernel/intents.js";
import { harness } from "./bridge.js";
import { spawnDefaults, capDefs, scopeSpec } from "./state.js";
import { authoritySummary } from "./caps_model.js";
import { AuthorityBlock, Check } from "./authority.js";
import { ManageLayer } from "./layer.js";

const TIER_TONE = { "強": "danger", "中": "warn", "弱": "neutral" };
const scopeTone = (h) => (h.scope_kind === "none" || h.breadth === "global" ? "danger" : h.breadth === "subtree" ? "warn" : "ok");

function SpawnDefaults() {
  const a = useSlice(spawnDefaults);
  const [open, setOpen] = useState(false);
  return html`<${Card} title="spawn 既定の権限" accent="info"
      actions=${[html`<${Button} key="e" pressed=${open} onClick=${() => setOpen(!open)}>${open ? "閉じる" : "編集"}<//>`]}>
    <p class="manage-note">新規作成と、コマンドの session new と、Issues の Decide が使う既定</p>
    <p><code>${authoritySummary(capDefs(), a, scopeSpec)}</code></p>
    ${open ? html`<${AuthorityBlock} value=${a} onChange=${(v) => spawnDefaults.set(v)} parts=${{ overrides: true, deleg: true, limits: true }} sessionMode />` : null}
  <//>`;
}

function Audit() {
  const seq = useStore((s) => (s.snap ? s.snap.seq : 0));
  const [ended, setEnded] = useState(false);
  const [empty, setEmpty] = useState(false);
  const [rows, setRows] = useState(null);
  const [err, setErr] = useState("");
  const [openCaps, setOpenCaps] = useState(() => new Set());
  const [gen, setGen] = useState(0);
  useEffect(() => {
    let live = true;
    harness.capsAudit({ includeEnded: ended, includeEmpty: empty }).then(
      (r) => { if (live) { setRows(r); setErr(""); } },
      (e) => { if (live) setErr(`caps audit: ${(e && e.message) || e}`); },
    );
    return () => { live = false; };
  }, [ended, empty, seq, gen]);
  const toggle = (cap) => setOpenCaps((s) => { const n = new Set(s); if (n.has(cap)) n.delete(cap); else n.add(cap); return n; });
  return html`<section class="manage-audit">
    <div class="manage-listhead">
      <span class="manage-label">権限の棚卸し</span>
      <span class="manage-actions">
        <${Check} checked=${ended} onChange=${setEnded}>終了した task も<//>
        <${Check} checked=${empty} onChange=${setEmpty}>持ち主 0 の bit も<//>
        <${Button} onClick=${() => setGen((g) => g + 1)}>↻ 更新<//>
      </span>
    </div>
    <p class="manage-note">scope の色: <${Badge} tone="danger">global<//> <${Badge} tone="warn">subtree / descendants<//> <${Badge} tone="ok">none / ids:<//>
      — <code>*</code> は --scope-for で絞った bit、<code>global(固定)</code> は scope で絞れない bit。</p>
    ${err ? html`<p class="manage-warn" role="alert">${err}</p>` : null}
    ${rows === null && !err ? html`<p class="manage-note">読み込み中…</p>` : null}
    ${rows && !rows.length ? html`<p class="manage-note">この条件で capability を持つ task はない(終了した task も、で広げられる)</p>` : null}
    <div class="manage-list">
      ${(rows || []).map((r) => html`<div key=${r.cap} class="manage-audit-cap">
        <button type="button" class="manage-link" aria-expanded=${String(openCaps.has(r.cap))} onClick=${() => toggle(r.cap)}>
          <strong>${r.cap}</strong> <${Badge} tone=${TIER_TONE[r.tier] || "neutral"}>${r.tier}<//> <span class="manage-note">${r.holders.length} holders</span>
          ${r.implied_by.length ? html`<span class="manage-note">(also: ${r.implied_by.join(", ")})</span>` : null}
        </button>
        <div class="manage-actions">
          ${r.holders.length ? r.holders.map((h) => html`<${Button} key=${h.task_id} size="sm" title="ツリーで位置を示す"
              onClick=${() => invoke("showInTree", h.task_id, { cap: r.cap })}>${h.label} <${Badge} tone=${scopeTone(h)}>${h.scope_text}<//>${h.live ? "" : " (ended)"}<//>`)
            : html`<span class="manage-note">—</span>`}
        </div>
        ${openCaps.has(r.cap) && r.holders.length ? html`<div class="manage-audit-detail">
          ${r.holders.map((h) => html`<div key=${h.task_id} class="manage-row-inline">
            <span>${h.label} — 親 ${h.parent} / scope <${Badge} tone=${scopeTone(h)}>${h.scope_text}<//>${h.override ? ` (task 全体は ${h.task_scope})` : ""} / ${h.live ? "live" : "ended"}${h.delegates ? " deleg" : ""}${h.authority ? ` granter=${h.authority}` : ""}</span>
            <${Button} size="sm" onClick=${() => invoke("showInTree", h.task_id, { cap: r.cap })}>🌳 ツリー<//>
            <${Button} size="sm" onClick=${() => invoke("enterReach", h.task_id)}>🎯 到達範囲<//>
          </div>`)}
        </div>` : null}
      </div>`)}
    </div>
  </section>`;
}

export function PermsView() {
  return html`<div class="manage-screen">
    <${ManageLayer} />
    <${SpawnDefaults} />
    <${Audit} />
  </div>`;
}
