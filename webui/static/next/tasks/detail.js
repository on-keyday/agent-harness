// One task's screen (IA §5): header, the primary actions of its state (at
// most 3), the rest under headings, and 「情報」. It replaces the always-open
// sheet of 21 buttons per task (tasks:E1; the sheet's [hidden] lost to
// .task-sheet{display:flex}, style.css:354, so it never folded).
import { knownRepoPaths } from "../kernel/repo_label.js";
import { useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button, RefreshButton } from "../kit/button.js";
import { Badge } from "../kit/badge.js";
import { useStore } from "../kernel/use_store.js";
import { invoke } from "../kernel/intents.js";
import { levelView } from "../kernel/task_level.js";
import { poll } from "../kernel/runtime.js";
import { ACTIONS, detailModel, resumeTarget, infoRows, oneshotNote, stateKey, stateChange } from "./detail_model.js";
import { rowModel, heldFor } from "../kit/task_row_model.js";
import { run, resume } from "./actions.js";
import { harness } from "./bridge.js";
import { latestLoad } from "../kernel/classic.js";

const lastMessageLatest = latestLoad();
const timingLatest = latestLoad();
const usageLatest = latestLoad();

// TimingRow: 情報's 時間 row (issue 8e590833) — where the newest session's
// time went, as `transcript time` prints it: tool / model / gap, per tool,
// the longest calls with what they were given.
function TimingRow({ taskId }) {
  return html`<${SummedRow} taskId=${taskId} label="時間" title="transcript time" latest=${timingLatest} read=${harness.transcriptTiming} />`;
}

// UsageRow: 情報's トークン row (issue 4da8d0ab) — the tokens the task used,
// as `transcript usage` prints them.
function UsageRow({ taskId }) {
  return html`<${SummedRow} taskId=${taskId} label="トークン" title="transcript usage" latest=${usageLatest} read=${harness.transcriptUsage} cls="tasks-usage" />`;
}

// SummedRow is a text the task's runner sums from its transcripts, asked for
// when the row is shown and when 更新 is pressed, never on a timer.
function SummedRow({ taskId, label, title, latest, read, cls = "tasks-timing" }) {
  const [t, setT] = useState(null);
  const [error, setError] = useState("");
  const load = async () => {
    const tok = latest.begin();
    setError("");
    try {
      const r = await read(taskId);
      if (latest.current(tok)) setT(r);
    } catch (e) {
      if (latest.current(tok)) { setT(null); setError(e.message); }
    }
  };
  useEffect(() => { setT(null); load(); }, [taskId]);
  return html`
    <dt key="tmk" class="tasks-info-key" title=${title}>${label}</dt>
    <dd key="tmv" class=${`tasks-info-val${error ? " tasks-err" : ""}`}>
      <div class="tasks-last-message-head">${t ? t.header : ""} <${RefreshButton} onRefresh=${load} /></div>
      <pre class=${error ? "tasks-timing" : cls}>${error || (!t ? "読み込み中…" : t.text)}</pre>
    </dd>`;
}

// LastMessageRow: 情報's "last message" row (issue b3f4bca4) — the agent's
// last text, in full and in the prompt's shape (no height cap, nothing to
// expand). Read from the task's runner when the row is shown and when 更新
// is pressed, never on a timer; the header says when it was fetched.
function LastMessageRow({ taskId }) {
  const [m, setM] = useState(null);
  const [error, setError] = useState("");
  const load = async () => {
    const tok = lastMessageLatest.begin();
    setError("");
    try {
      const r = await harness.transcriptLastMessage(taskId);
      if (lastMessageLatest.current(tok)) setM(r);
    } catch (e) {
      if (lastMessageLatest.current(tok)) { setM(null); setError(e.message); }
    }
  };
  useEffect(() => { setM(null); load(); }, [taskId]);
  const body = error ? error
    : !m ? "読み込み中…"
    : m.none ? `(session ${m.session} に assistant の text はありません)`
    : m.text;
  return html`
    <dt key="lmk" class="tasks-info-key" title="transcript get --last 1 --roles assistant">last message</dt>
    <dd key="lmv" class=${`tasks-info-val${error ? " tasks-err" : ""}`}>
      <div class="tasks-last-message-head">${m ? m.header : ""} <${RefreshButton} onRefresh=${load} /></div>
      <div class="tasks-last-message">${body}</div>
      ${m && m.note ? html`<div class="tasks-dim">note: ${m.note}</div>` : null}
    </dd>`;
}

// Pointer tracking for the tap guard (IA §5.1 D2): a primary set that is
// replaced while a finger is down stays disabled until that finger lifts, so
// a press meant for the old button cannot land on the new one.
let pointerDown = false;
const lifts = new Set();
if (globalThis.document) {
  document.addEventListener("pointerdown", () => { pointerDown = true; }, true);
  const up = () => { pointerDown = false; for (const fn of [...lifts]) fn(); };
  document.addEventListener("pointerup", up, true);
  document.addEventListener("pointercancel", up, true);
}

function useTapGuard(key) {
  const prev = useRef(key);
  const [guard, setGuard] = useState(false);
  const [changed, setChanged] = useState("");
  useEffect(() => {
    if (!key) return undefined;
    const text = stateChange(prev.current, key);
    prev.current = key;
    if (!text) return undefined;
    setChanged(text);
    if (!pointerDown) return undefined;
    setGuard(true);
    const release = () => { setGuard(false); lifts.delete(release); };
    lifts.add(release);
    return () => lifts.delete(release);
  }, [key]);
  return { guard, changed };
}

function agentsOf(runners, own) {
  const set = new Set(own ? [own] : []);
  for (const r of runners || []) {
    const ps = r.agentProfiles && r.agentProfiles.length ? r.agentProfiles : (r.agentBin ? [r.agentBin] : []);
    ps.forEach((p) => set.add(p));
  }
  return [...set];
}

// ResumePair: a finished task's two primary buttons (IA §5.2 D3, DECIDED).
// The target is chosen from the snapshot; when the runner filled up after it
// (RunnerBusy, never queued — server/task_handler.go:2176-2179) the button
// below offers any runner instead of ending on an error.
function ResumePair({ t, runners, guard }) {
  const target = resumeTarget(t, runners);
  const [busy, setBusy] = useState(null); // the conversation flag refused as busy
  const go = (conversation, anyRunner) => async () => {
    const r = await resume(t, { conversation, anyRunner });
    setBusy(r === "busy" ? conversation : null);
  };
  return html`
    <${Button} variant="primary" needs=${ACTIONS.resumeContinue.needs} disabled=${guard} onClick=${go(true, target.anyRunner)}>${ACTIONS.resumeContinue.label} → ${target.label}<//>
    <${Button} variant="primary" needs=${ACTIONS.resumeFresh.needs} disabled=${guard} onClick=${go(false, target.anyRunner)}>${ACTIONS.resumeFresh.label} → ${target.label}<//>
    ${busy !== null ? html`<${Button} needs="resume" onClick=${go(busy, true)}>runner が満杯: any runner で再開<//>` : null}`;
}

function ActionButton({ id, t, guard, extra }) {
  const a = ACTIONS[id];
  return html`<${Button} variant=${a.danger ? "danger" : "default"} needs=${a.needs} disabled=${guard} title=${`tasks:${a.src}`}
    onClick=${() => run(id, t, extra)}>${a.label}<//>`;
}

function Info({ t }) {
  const [open, setOpen] = useState(false);
  const level = levelView(t);
  const rows = open ? infoRows(t, heldFor(t, Date.now()), level) : [];
  return html`<section class="tasks-section">
    <${Button} variant="ghost" class="tasks-info-toggle" pressed=${open} onClick=${() => setOpen(!open)}>${open ? "▼" : "▶"} 情報<//>
    ${open ? html`<dl class="tasks-info">
      ${rows.map((r, i) => html`<dt key=${`k${i}`} class="tasks-info-key" title=${r.help || null}>${r.label}</dt>
        <dd key=${`v${i}`} class=${`tasks-info-val${r.tone ? ` tasks-${r.tone === "danger" ? "err" : "warn"}` : ""}`} title=${r.help || null}>${r.value}</dd>`)}
      <${LastMessageRow} taskId=${t.id} />
      <${UsageRow} taskId=${t.id} />
      <${TimingRow} taskId=${t.id} />
    </dl>` : null}
  </section>`;
}

// onClose: given where the detail is a pane beside the list (wide); a narrow
// screen shows the detail alone and the header's ← leads back.
export function TaskDetail({ taskId, onClose }) {
  const t = useStore((s) => (s.snap && (s.snap.tasks || []).find((x) => x.id === taskId)) || null);
  const runners = useStore((s) => (s.snap && s.snap.runners) || []);
  const hasSnap = useStore((s) => !!s.snap);
  const omitted = useStore((s) => (s.snap && s.snap.finishedOmitted) || 0);
  const allFinished = useStore((s) => s.allFinished);
  const { guard, changed } = useTapGuard(t ? stateKey(t) : "");
  const [agent, setAgent] = useState(t ? t.agentProfile || "" : "");
  // On a narrow screen the page itself scrolls and the list leaves it scrolled
  // (list.js keeps that position for the way back), so a detail opened from
  // the middle of the list started below its primary buttons. A detail always
  // opens at its top.
  useLayoutEffect(() => {
    const el = document.scrollingElement;
    if (el) el.scrollTop = 0;
  }, [taskId]);

  if (!hasSnap) return html`<p class="tasks-empty">読み込み中…</p>`;
  if (!t) {
    return html`<div class="tasks-detail">
      <p class="tasks-empty">一覧に ${taskId.slice(0, 12)} のタスクはありません。</p>
      ${!allFinished && omitted ? html`<${Button} onClick=${() => poll.setAllFinished(true)}>終了 task をすべて読んで探す<//>` : null}
      <${Button} onClick=${() => invoke("navigate", "tasks")}>← タスク一覧<//>
    </div>`;
  }
  const m = detailModel(t);
  const r = rowModel(t, Date.now(), knownRepoPaths());
  const note = oneshotNote(t);
  const extra = { agent };
  return html`<article class="tasks-detail" aria-label=${`タスク ${t.id}`}>
    <div class="tasks-detail-top"><header class="tasks-detail-head">
      <${Badge} tone=${t.status}>${t.status}<//>
      ${r.lifecycle ? html`<${Badge} tone=${r.lifecycle.tone} title=${r.lifecycle.title}>${r.lifecycle.text}<//>` : null}
      ${r.program ? html`<${Badge} tone=${r.program.tone} title=${r.program.title}>${r.program.text}<//>` : null}
      <h2 class="tasks-detail-title">${r.title}</h2>
      ${r.agent ? html`<span class="tasks-agent">${r.agent}</span>` : null}
    </header>
    ${onClose ? html`<${Button} variant="ghost" size="sm" title="閉じる" onClick=${onClose}>✕<//>` : null}</div>
    <div class="tasks-id"><span class="tasks-id-text">${t.id}</span><${ActionButton} id="copy" t=${t} /></div>
    ${r.line2 ? html`<div class=${`tasks-now${r.line2Kind === "cleared" ? " tasks-dim" : ""}`}>${r.line2}${r.age ? ` (${r.age})` : ""}</div>` : null}
    ${r.err ? html`<div class="tasks-err">err=${r.err}</div>` : null}
    ${changed ? html`<div class="tasks-changed" role="status">状態が変わりました: ${changed}</div>` : null}
    <div class="tasks-primary" aria-label="主要な操作">
      ${m.primary.includes("resumeContinue")
        ? html`<${ResumePair} t=${t} runners=${runners} guard=${guard} />`
        : m.primary.map((id) => html`<${ActionButton} key=${id} id=${id} t=${t} guard=${guard} extra=${extra} />`)}
    </div>
    ${note ? html`<p class="tasks-dim">${note}</p>` : null}
    <${Info} t=${t} />
    ${m.categories.map((c) => html`<section key=${c.title} class="tasks-section">
      <h3 class="tasks-section-title">${c.title}</h3>
      ${c.title === "再開" && m.agentSelect ? html`<label class="tasks-agent-row">Agent:
        <select value=${agent} onChange=${(e) => setAgent(e.currentTarget.value)}>
          ${t.agentProfile ? null : html`<option value="">(task の agent)</option>`}
          ${agentsOf(runners, t.agentProfile).map((p) => html`<option key=${p} value=${p}>${p}</option>`)}
        </select></label>` : null}
      <div class="tasks-actions">
        ${c.ids.map((id) => html`<${ActionButton} key=${id} id=${id} t=${t} extra=${extra} />`)}
      </div>
    </section>`)}
  </article>`;
}
