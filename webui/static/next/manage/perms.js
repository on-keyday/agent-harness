// 権限 (IA §6.2, §15.9): the spawn defaults (the same state as 新規作成's 権限
// section, `caps set-defaults` and an issue decision) and the caps audit —
// per capability, the tasks and schedules holding it (manage:#46 = tasks:F5 =
// data:#12). A schedule holds the bits of its stored grant, which every firing
// writes onto its bound task (cli.CapsAudit). The audit's rows are Go's
// (harness.capsAudit), re-read with each snapshot while this screen is open; a
// task holder leads to the task tree (tasks' showInTree) or its reach
// (enterReach), a schedule holder to the schedule (openSchedules). Each holder
// carries its revoke line, the command that takes the bit from it. Prompt text
// reaches the labels, so everything is text nodes (Preact), never HTML.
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
import { ApproveScope } from "./approve_scope.js";
import { groupCaps, maskOfNames } from "./caps_model.js";
import { capsRequestGroups, capsRequestActions, capsRequestDecideTokens, capsRequestForgetTokens, capsRequestCountsLabel } from "../kernel/classic.js";

const TIER_TONE = { "強": "danger", "中": "warn", "弱": "neutral" };
const scopeTone = (h) => (h.scope_kind === "none" || h.breadth === "global" ? "danger" : h.breadth === "subtree" ? "warn" : "ok");
// A schedule holder and its bound task share task_id.
const holderKey = (h) => `${h.schedule}:${h.task_id}`;
const showHolder = (h, cap) => (h.schedule
  ? invoke("openSchedules", { id: h.schedule })
  : invoke("showInTree", h.task_id, { capName: cap }));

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
  const [byTier, setByTier] = useState(false);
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
  // One capability's holders. Rows come strongest first, and stay so within a group.
  const row = (r) => html`<div key=${r.cap} class="manage-audit-cap">
    <button type="button" class="manage-link" aria-expanded=${String(openCaps.has(r.cap))} onClick=${() => toggle(r.cap)}>
      <strong>${r.cap}</strong> <${Badge} tone=${TIER_TONE[r.tier] || "neutral"}>${r.tier}<//> <span class="manage-note">${r.holders.length} holders</span>
      ${r.implied_by.length ? html`<span class="manage-note">(also: ${r.implied_by.join(", ")})</span>` : null}
    </button>
    <div class="manage-actions">
      ${r.holders.length ? r.holders.map((h) => html`<${Button} key=${holderKey(h)} size="sm" title=${h.schedule ? "schedule を開く" : "ツリーで位置を示す"}
          onClick=${() => showHolder(h, r.cap)}>${h.schedule ? "⏱ " : ""}${h.label} <${Badge} tone=${scopeTone(h)}>${h.scope_text}<//>${h.live ? "" : " (ended)"}${h.marker ? " ⚠" : ""}<//>`)
        : html`<span class="manage-note">—</span>`}
    </div>
    ${openCaps.has(r.cap) && r.holders.length ? html`<div class="manage-audit-detail">
      ${r.holders.map((h) => html`<div key=${holderKey(h)} class="manage-row-inline">
        <span>${h.schedule ? "⏱ " : ""}${h.label} — 親 ${h.parent} / scope <${Badge} tone=${scopeTone(h)}>${h.scope_text}<//>${h.override ? ` (${h.schedule ? "保存済み権限" : "task"} 全体は ${h.task_scope})` : ""} / ${h.live ? "live" : "ended"}${h.delegates ? " deleg" : ""}${h.authority ? ` granter=${h.authority}` : ""}</span>
        ${h.writes ? html`<span class="manage-warn">${h.writes}</span>` : null}
        ${h.marker ? html`<span class="manage-warn">${h.marker}</span>` : null}
        ${h.schedule ? html`<${Button} size="sm" onClick=${() => invoke("openSchedules", { id: h.schedule })}>⏱ Schedule<//>` : null}
        ${h.task_id ? html`<${Button} size="sm" onClick=${() => invoke("showInTree", h.task_id, { capName: r.cap })}>🌳 ツリー<//>` : null}
        ${h.task_id && !h.schedule ? html`<${Button} size="sm" onClick=${() => invoke("enterReach", h.task_id)}>🎯 到達範囲<//>` : null}
        <p class="manage-note">revoke: <code>${h.revoke}</code></p>
      </div>`)}
    </div>` : null}
  </div>`;
  return html`<section class="manage-audit">
    <div class="manage-listhead">
      <span class="manage-label">権限の棚卸し</span>
      <span class="manage-actions">
        <${Check} checked=${ended} onChange=${setEnded}>終了した task も<//>
        <${Check} checked=${empty} onChange=${setEmpty}>持ち主 0 の bit も<//>
        <${Check} checked=${byTier} onChange=${setByTier}>分類せず強い順に<//>
        <${Button} onClick=${() => setGen((g) => g + 1)}>↻ 更新<//>
      </span>
    </div>
    <p class="manage-note">scope の色: <${Badge} tone="danger">global<//> <${Badge} tone="warn">subtree / descendants<//> <${Badge} tone="ok">none / ids:<//>
      — <code>*</code> は --scope-for で絞った bit、<code>global(固定)</code> は scope で絞れない bit。
      ⏱ は schedule の保存済み権限で、発火のたびに紐づく task へ書き戻される(task が終了していても数える)。</p>
    ${err ? html`<p class="manage-warn" role="alert">${err}</p>` : null}
    ${rows === null && !err ? html`<p class="manage-note">読み込み中…</p>` : null}
    ${rows && !rows.length ? html`<p class="manage-note">この条件で capability を持つ task も schedule もない(終了した task も、で広げられる)</p>` : null}
    <div class="manage-list">
      ${byTier ? (rows || []).map(row) : groupCaps(capDefs(), rows, (r) => r.cap).map((g) => html`<section key=${g.group} aria-label=${g.group}>
        <h3 class="manage-audit-group">${g.group} <span class="manage-note">${g.items.length} bit</span></h3>
        ${g.items.map(row)}
      </section>`)}
    </div>
  </section>`;
}

// Caps requests (docs/superpowers/specs/2026-12-10-caps-request-design.md):
// `caps requests` per task, pending first — the bits a task asked for and the
// ones it was refused. Approve is the server's caps set adding the bit and
// nothing else; the decision is the verb's own argument line, parsed by the
// CLI's grammar in the bridge. The reason is the task's words and says so.
// Pending entries only unless 決定済みも (`caps requests --all`); 忘れる
// deletes an entry in any state (`caps requests --forget`), so the next
// refusal of the bit asks again. 範囲を指定して承認… approves the same bits
// with a range (`caps approve --scope-for`, approve_scope.js). Re-read with
// each snapshot while this screen is open, as the audit is.
function CapsRequests() {
  const seq = useStore((s) => (s.snap ? s.snap.seq : 0));
  const [all, setAll] = useState(false);
  const [res, setRes] = useState(null);
  const [err, setErr] = useState("");
  const [note, setNote] = useState("");
  const [gen, setGen] = useState(0);
  // The 範囲を指定して承認… dialog's target: {task, mask}, null when closed.
  const [scoped, setScoped] = useState(null);
  useEffect(() => {
    let live = true;
    harness.capsRequestList({ all }).then(
      (r) => { if (live) { setRes(r); setErr(""); } },
      (e) => { if (live) setErr(`caps requests: ${(e && e.message) || e}`); },
    );
    return () => { live = false; };
  }, [seq, gen, all]);
  const decide = async (task, bit, approve) => {
    try {
      setNote(await harness.capsRequestDecide(capsRequestDecideTokens(task, bit), approve));
    } catch (e) {
      setNote(`${approve ? "caps approve" : "caps reject"} ${task.slice(0, 8)}: ${(e && e.message) || e}`);
    }
    setGen((g) => g + 1);
    invoke("refreshSnapshot");
  };
  const forget = async (task, bit) => {
    try {
      setNote(await harness.capsRequestForget(capsRequestForgetTokens(task, bit)));
    } catch (e) {
      setNote(`caps requests --forget ${task.slice(0, 8)}: ${(e && e.message) || e}`);
    }
    setGen((g) => g + 1);
  };
  const scopedDone = (line) => {
    setNote(line);
    setGen((g) => g + 1);
    invoke("refreshSnapshot");
  };
  const openScoped = (task, names) => setScoped({ task, mask: maskOfNames(capDefs(), names) });
  const groups = res ? capsRequestGroups(res.rows) : [];
  const title = `caps request (${res ? res.pending : "?"} pending)`;
  return html`<${Card} title=${title} accent=${res && res.pending ? "warn" : "info"}
      actions=${[html`<${Check} key="a" checked=${all} onChange=${setAll}>決定済みも<//>`,
        html`<${Button} key="r" onClick=${() => setGen((g) => g + 1)}>↻ 更新<//>`]}>
    <p class="manage-note">task が要ると言った bit と、拒否された bit。承認はその bit を足す caps set で、ほかは変えない(範囲を指定して承認… は、その bit の範囲を task の scope に足す)</p>
    ${err ? html`<p class="manage-warn" role="alert">${err}</p>` : null}
    ${note ? html`<p class="manage-note" role="status">${note}</p>` : null}
    ${res === null && !err ? html`<p class="manage-note">読み込み中…</p>` : null}
    ${res ? html`<p class="manage-note">${capsRequestCountsLabel(res, all)} · ${groups.length} tasks</p>` : null}
    ${res && !groups.length ? html`<p class="manage-note">${all ? "caps request はない" : "承認待ちの caps request はない"}: task の拒否と caps request がここに並ぶ</p>` : null}
    <div class="manage-list">
      ${groups.map((g) => html`<div key=${g.task} class="manage-audit-cap">
        <div class="manage-row-inline">
          <strong title=${g.task}>${g.short}</strong>
          <span class="manage-note">pending=${g.pending.join(",") || "none"}</span>
          ${g.pending.length ? html`<${Button} size="sm" onClick=${() => decide(g.task, "", true)}>✓ 全部承認<//>` : null}
          ${g.pending.length ? html`<${Button} size="sm" title="承認待ちの bit 全部を、範囲(ids: / descendants)を決めて承認する"
              onClick=${() => openScoped(g.task, g.pending)}>範囲を指定して全部承認…<//>` : null}
          ${g.pending.length ? html`<${Button} size="sm" title="この task の承認待ちを全部却下する。却下した bit は次に拒否されても承認待ちにならない" onClick=${() => decide(g.task, "", false)}>✕ 全部却下<//>` : null}
          <${Button} size="sm" title="この task の記録を状態によらず全部消す。次に拒否されたら改めて承認待ちになる" onClick=${() => forget(g.task, "")}>全部忘れる<//>
        </div>
        ${g.rows.map((r) => html`<div key=${r.bit} class="manage-row-inline">
          <span><strong>${r.bit}</strong> <${Badge} tone=${r.state === "pending" ? "warn" : r.state === "rejected" ? "danger" : "ok"}>${r.state}<//>
            ${" "}${r.source} count=${r.count} refused=${r.refused || "-"} last=${r.last}${r.expiry ? ` ${r.expiry}` : ""}</span>
          ${capsRequestActions(r).map((a) => a === "approve"
            ? html`<${Button} key="a" size="sm" onClick=${() => decide(r.task, r.bit, true)}>✓ 承認<//>
                <${Button} key="s" size="sm" title="範囲(ids: / descendants)を決めて承認する" onClick=${() => openScoped(r.task, [r.bit])}>範囲を指定して承認…<//>`
            : html`<${Button} key="x" size="sm" onClick=${() => decide(r.task, r.bit, false)}>✕ 却下<//>`)}
          <${Button} key="f" size="sm" title="この記録を消す。次に拒否されたら改めて承認待ちになる" onClick=${() => forget(r.task, r.bit)}>忘れる<//>
          ${r.reason ? html`<p class="manage-note">理由 (task が書いたもの): ${r.reason}</p>` : null}
        </div>`)}
      </div>`)}
    </div>
    ${scoped ? html`<${ApproveScope} task=${scoped.task} mask=${scoped.mask} onDone=${scopedDone} onClose=${() => setScoped(null)} />` : null}
  <//>`;
}

export function PermsView() {
  return html`<div class="manage-screen">
    <${CapsRequests} />
    <${SpawnDefaults} />
    <${Audit} />
  </div>`;
}
