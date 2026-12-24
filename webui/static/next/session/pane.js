// Preview and grid (session inventory P1-P11): live views of sessions in
// throwaway xterms, each over its own cowrite attach (harness.previewStart),
// independent of the shared terminal. A cowrite attach never takes the
// control seat and carries no size authority, so peeking is always safe —
// including at the session this page is attached to — and a click focuses the
// pane so typing goes to what is being watched.
//
// previewPanes is the registry of every live pane, keyed by the paneKey the
// wasm side tags every harness_preview* call with ("preview", "grid:<id>"),
// so N panes share the one client. The start / stop / epoch rules are the old
// page's (main.js:7701-7772), whose races they close:
//   - p.live flips before the attach settles; a stale continuation is caught
//     by the epoch AND by the registry still mapping the key to this object
//     (teardown never bumps the epoch, so a recreated same-key pane looks
//     current to the epoch alone);
//   - wantLive is the operator's intent: a reconnect restarts every pane that
//     still wants to be live (classic resumePanes), a paused one stays paused;
//   - a start that timed out probes the link and retries (classic
//     retryTimedOutStart).
import { knownRepoPaths } from "../kernel/repo_label.js";
import { useEffect, useRef, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Dialog } from "../kit/dialog.js";
import { claimKeyed } from "../kernel/hooks.js";
import { getState, defineSlice } from "../kernel/store.js";
import { useStore, useSlice } from "../kernel/use_store.js";
import { connection } from "../kernel/runtime.js";
import { NARROW_QUERY } from "../kernel/views.js";
import {
  previewStartFailure, retryTimedOutStart, resumePanes, cropBottomRow, cropScrollTop,
  paneStateBadge, paneAboutText,
} from "../kernel/classic.js";
import { harness } from "./bridge.js";
import {
  PREVIEW_KEY, gridKey, PANE_FONT_BASE, fitFontSize, gridCellLabel, initialCrop, liveSessions,
  gridIds, gridPage, gridSetLine, pauseLabel, cropLabel,
} from "./pane_model.js";
import { isStreamKind } from "./terminal_model.js";
import { observable, useObservable } from "./state.js";
import { reattach, openChatFor, createMods, TouchKeys, copyScreen } from "./terminal.js";
import { openStreamCell, StreamPanel } from "./stream.js";
import { openWatch } from "./watch.js";

const FONT = '"Cascadia Mono", "JetBrains Mono", "DejaVu Sans Mono", "Liberation Mono", Menlo, Consolas, "Courier New", monospace';

// The grid's per-session exclusions (old gridExcluded, main.js:835): kept by
// id, so they last across openings of the grid.
export const gridExcluded = defineSlice("session", "gridExcluded", []);

const panes = new Map(); // paneKey -> pane

function newPane(key, taskId, { capReplay, typed }) {
  return {
    key, taskId, capReplay, typed,
    live: false, wantLive: false, epoch: 0, timeoutRetries: 0,
    term: null, box: null, body: null, baseCellW: 0,
    crop: false, follow: true, followRaf: 0, cropAt: null,
    note: observable(""), state: observable({ live: false, follow: true }),
    pausedNoted: false, releases: [],
  };
}

const publish = (p) => p.state.set({ live: p.live, follow: p.follow });

function disposeTerm(p) {
  if (p.term) { p.term.dispose(); p.term = null; }
  p.baseCellW = 0;
}

// startPane (re)opens key's stream. The grid size arrives with
// harness_previewOpen, which builds the terminal; until then the note says so.
async function startPane(key, p) {
  const epoch = ++p.epoch;
  p.pausedNoted = false;
  disposeTerm(p);
  p.note.set("connecting…");
  p.live = true;
  p.wantLive = true;
  publish(p);
  try {
    await harness.previewStart(key, p.taskId, !!p.capReplay);
    p.timeoutRetries = 0;
  } catch (e) {
    if (epoch !== p.epoch || panes.get(key) !== p) return;
    // A start that timed out is the connection not answering, not an error
    // in the session: say so; the reconnect (or the probe) restarts it.
    const failure = previewStartFailure(e);
    p.note.set(failure.text);
    p.live = false;
    publish(p);
    if (failure.waiting) {
      retryTimedOutStart(harness, panes, key, p, epoch, startPane).catch((err) => console.error("preview retry", err));
    }
    return;
  }
  // The previous stream's death was delivered while this attach was in
  // flight: the stream just installed would run unrendered behind a ▶. Stop
  // it — but only if this object still owns the key.
  if (epoch === p.epoch && !p.live && panes.get(key) === p) harness.previewStop(key);
}

// stopPane: not live (before the stop, so a racing hook no-ops), then
// disconnect. wantLive false: an operator pause is not undone by a reconnect.
function stopPane(key) {
  const p = panes.get(key);
  if (!p) return;
  p.live = false;
  p.wantLive = false;
  publish(p);
  harness.previewStop(key);
}

function togglePaneLive(p) {
  if (p.live) { stopPane(p.key); return; }
  p.follow = true;
  resetScroll(p);
  startPane(p.key, p);
}

// openPane registers a pane and claims its four hooks; closePane undoes it.
// A pane already holding the key is closed first: its hooks must be released
// before the new claims (a keyed hook has one listener).
function openPane(key, taskId, opts) {
  const old = panes.get(key);
  if (old) closePane(old);
  const p = newPane(key, taskId, opts);
  p.releases = [
    claimKeyed("harness_previewOpen", key, (_k, rows, cols, hasSize) => {
      if (!p.live) return;
      buildTerm(p, hasSize && rows > 0 ? rows : 24, hasSize && cols > 0 ? cols : 80);
    }),
    claimKeyed("harness_previewWrite", key, (_k, u8) => { if (p.live && p.term) p.term.write(u8); }),
    claimKeyed("harness_previewResize", key, (_k, rows, cols) => {
      if (!p.live || !p.term) return;
      p.term.resize(cols, rows);
      layout(p);
    }),
    claimKeyed("harness_previewClosed", key, () => {
      if (!p.live) return;
      p.live = false;
      publish(p);
      // The note holds while the link stays up; after a reconnect the pane
      // restarts on its own (resumePanes), which replaces it.
      p.note.set("(ストリーム終了 — ▶ で再接続)");
    }),
  ];
  panes.set(key, p);
  return p;
}

// closePane closes THIS pane object. When a newer pane already holds the key
// (an overlay reopened: the old one's unmount runs after the new one's
// render), the key's stream belongs to the newer one and is left alone.
function closePane(p) {
  p.epoch++;          // invalidate an in-flight start
  if (panes.get(p.key) === p) {
    stopPane(p.key);
    panes.delete(p.key);
  } else {
    p.live = false;
    p.wantLive = false;
  }
  disposeTerm(p);
  for (const r of p.releases) r();
  p.releases = [];
}

export function installPanes() {
  connection.registerOnConnected(() => resumePanes(panes, (key, p) => startPane(key, p)));
}

// ---- drawing a pane ----------------------------------------------------------------

// buildTerm creates the throwaway xterm at the session's TRUE grid (drawing a
// full-screen TUI at a smaller grid corrupts it), then fits it to the pane.
function buildTerm(p, rows, cols) {
  if (!p.box) return;
  disposeTerm(p);
  p.note.set("");
  p.term = new Terminal({ cols, rows, disableStdin: false, convertEol: true, fontSize: PANE_FONT_BASE, fontFamily: FONT });
  p.term.open(p.box);
  // Every pane takes keystrokes when focused (xterm fires onData only for the
  // focused one). A paused pane says so instead of swallowing them.
  p.term.onData((d) => paneInput(p, p.live && p.typed ? p.typed(d) : d));
  p.term.onWriteParsed(() => scheduleFollow(p));
  layout(p);
}

export function paneInput(p, data) {
  if (p.live) { harness.previewInput(p.key, data); return; }
  if (p.pausedNoted) return;
  p.pausedNoted = true;
  p.note.set("一時停止中 — ▶ で再開すると入力できます");
}

const layout = (p) => (p.crop ? cropPane(p) : fitPane(p));

// fitPane shrinks the pane's terminal to the pane body's width by lowering the
// FONT SIZE (a CSS transform desynced the pointer from the selection).
function fitPane(p) {
  if (!p.term || !p.box || !p.body) return;
  const screen = p.box.querySelector(".xterm-screen");
  if (!screen) return;
  const avail = p.body.clientWidth - 12;
  if (avail <= 0) return;
  if (!p.baseCellW) {
    if (p.term.options.fontSize !== PANE_FONT_BASE) p.term.options.fontSize = PANE_FONT_BASE;
    const w = screen.getBoundingClientRect().width;
    if (w <= 0) return;
    p.baseCellW = w / p.term.cols;
  }
  const size = fitFontSize(p.baseCellW, p.term.cols, avail);
  if (p.term.options.fontSize !== size) p.term.options.fontSize = size;
}

// cropPane is the other mode (the TUI grid's): full size, showing the part
// that fits, scrolled to the bottom-left of what the session has drawn.
function cropPane(p) {
  if (!p.term) return;
  if (p.term.options.fontSize !== PANE_FONT_BASE) p.term.options.fontSize = PANE_FONT_BASE;
  follow(p);
}

function scheduleFollow(p) {
  if (!p.crop || !p.follow || p.followRaf) return;
  p.followRaf = requestAnimationFrame(() => { p.followRaf = 0; follow(p); });
}

// follow scrolls a following pane so the last drawn row sits at the bottom and
// column 0 at the left (tui/pane_streamer.go Render's rule, classic
// cropBottomRow), and records the position so the scroll event this raises is
// not taken for the operator's pan.
function follow(p) {
  if (!p.crop || !p.follow || !p.term || !p.body || !p.box) return;
  const screen = p.box.querySelector(".xterm-screen");
  if (!screen) return;
  const buf = p.term.buffer.active;
  const lines = [];
  for (let y = 0; y < p.term.rows; y++) {
    const line = buf.getLine(buf.viewportY + y);
    lines.push(line ? line.translateToString(true) : "");
  }
  const bottom = cropBottomRow(lines, buf.baseY + buf.cursorY - buf.viewportY);
  const body = p.body;
  const sr = screen.getBoundingClientRect();
  const br = body.getBoundingClientRect();
  const termTop = sr.top - br.top - body.clientTop + body.scrollTop;
  body.scrollTop = cropScrollTop(termTop, bottom, sr.height / p.term.rows, body.clientHeight);
  body.scrollLeft = 0;
  p.cropAt = { top: body.scrollTop, left: body.scrollLeft };
}

function resetScroll(p) {
  if (!p.body) return;
  p.cropAt = { top: 0, left: 0 };
  p.body.scrollTop = 0;
  p.body.scrollLeft = 0;
}

function refollow(p) {
  p.follow = true;
  publish(p);
  follow(p);
}

function setCrop(p, crop) {
  p.crop = crop;
  p.follow = true;
  publish(p);
  if (!crop) resetScroll(p);
  layout(p);
}

// PaneView: the pane's body. It starts the pane on mount and closes it on
// unmount, so closing an overlay disconnects at once.
function PaneView({ p, crop }) {
  const body = useRef(null);
  const box = useRef(null);
  const note = useObservable(p.note);
  useEffect(() => {
    p.body = body.current;
    p.box = box.current;
    p.crop = crop;
    resetScroll(p);
    startPane(p.key, p);
    const ro = new ResizeObserver(() => layout(p));
    ro.observe(body.current);
    return () => { ro.disconnect(); closePane(p); };
  }, [p]);
  useEffect(() => { if (p.crop !== crop) setCrop(p, crop); }, [crop]);
  // A scroll the operator made stops the pane following (its ⤓ appears); a
  // tap focuses the terminal, which takes no pointer events while cropped.
  const onScroll = () => {
    if (!p.crop || !p.follow) return;
    const at = p.cropAt;
    if (at && Math.abs(p.body.scrollTop - at.top) < 1 && Math.abs(p.body.scrollLeft - at.left) < 1) return;
    p.follow = false;
    publish(p);
  };
  const onClick = () => { if (p.crop && p.term) p.term.focus(); };
  return html`<div class=${`session-pane-body${crop ? " session-pane-crop" : ""}`} ref=${body} onScroll=${onScroll} onClick=${onClick}>
    ${note ? html`<p class="session-pane-note">${note}</p>` : null}
    <div class="session-pane-spacer"><div class="session-pane-term" ref=${box}></div></div>
  </div>`;
}

function useNarrow() {
  const mq = globalThis.matchMedia ? matchMedia(NARROW_QUERY) : null;
  return mq ? mq.matches : false;
}

function LifeBadge({ taskId }) {
  const t = useStore((s) => ((s.snap && s.snap.tasks) || []).find((x) => x.id === taskId) || null);
  const b = paneStateBadge(t || {});
  const about = paneAboutText(t || {});
  return html`<span class="session-pane-life">
    ${b ? html`<span class="session-pane-badge" data-tone=${b.attention ? "attention" : b.quiet ? "quiet" : "ready"}>${b.text}</span>` : null}
    ${about ? html`<span class="session-pane-about" title=${about}>${about}</span>` : null}
  </span>`;
}

// ---- the preview overlay ----------------------------------------------------------------

const preview = observable(null); // {taskId}
let previewCropChoice = null;      // the operator's last 表示 toggle on this page

export function openSessionPreview(taskId) {
  if (!taskId) return;
  preview.set({ taskId, n: Date.now() });
}

export function PreviewOverlay() {
  const o = useObservable(preview);
  if (!o) return null;
  return html`<${PreviewBody} key=${o.n} taskId=${o.taskId} />`;
}

function PreviewBody({ taskId }) {
  const narrow = useNarrow();
  const [mods] = useState(() => createMods());
  const [p] = useState(() => openPane(PREVIEW_KEY, taskId, { capReplay: false, typed: (d) => mods.typed(d) }));
  const [crop, setCropState] = useState(() => initialCrop(narrow, previewCropChoice));
  const st = useObservable(p.state);
  const task = useStore((s) => ((s.snap && s.snap.tasks) || []).find((t) => t.id === taskId) || null);
  const label = gridCellLabel(taskId, task || undefined, knownRepoPaths());
  const close = () => { mods.reset(); preview.set(null); };
  const pl = pauseLabel(st.live);
  const cl = cropLabel(crop);
  return html`<${Dialog} open size="full" title=${`🔍 ${label.text} · クリックで入力`} onClose=${close}>
    <div class="session-pane-bar">
      <${LifeBadge} taskId=${taskId} />
      <${Button} class="session-icon-btn" title=${pl.title} onClick=${() => togglePaneLive(p)}>${pl.text}<//>
      <${Button} title=${cl.title} pressed=${crop} onClick=${() => { previewCropChoice = !crop; setCropState(!crop); }}>${cl.text}<//>
      ${crop && !st.follow ? html`<${Button} class="session-icon-btn" title="左下に戻して追従" onClick=${() => refollow(p)}>⤓<//>` : null}
      <${Button} title="選択中の文字、なければ見えている画面をコピー" onClick=${() => copyScreen(p.term)}>⧉ コピー<//>
      <${Button} onClick=${() => { close(); reattach(taskId); }}>↪ Reattach<//>
    </div>
    <div class="session-preview">
      <${PaneView} p=${p} crop=${crop} />
      <${TouchKeys} mods=${mods} send=${(seq) => paneInput(p, seq)} getTerm=${() => p.term} />
    </div>
  <//>`;
}

// ---- the grid overlay --------------------------------------------------------------------

const grid = observable(null); // {label, candidates: [id], n}
let gridCropChoice = null;

// openGridSet (intent, and the command's `grid`): cli.GridSet picks the
// candidate TASKS and names the set; which of them is tileable — the live
// sessions not excluded — is decided here. Never throws; answers the line to
// report. An empty result opens nothing and says why.
export async function openGridSet(req) {
  let res;
  try { res = await harness.gridSet(req || { mode: "all" }); }
  catch (e) { return `grid: ${e.message}`; }
  const inSet = new Set(res.ids || []);
  const label = res.label || "all";
  const ordered = orderedLive();
  const total = gridIds(ordered, inSet, gridExcluded.get()).length;
  const line = gridSetLine(label, total, inSet.size);
  if (total === 0) return line;
  grid.set({ label, candidates: ordered.filter((t) => inSet.has(t.id)).map((t) => t.id), n: Date.now() });
  return line;
}

// orderedLive: the live sessions, most recently active first, by Go's own
// activity order (the JS copy of the activity time was dropped, IA D-1).
function orderedLive() {
  const live = liveSessions((getState().snap && getState().snap.tasks) || []);
  try {
    const groups = harness.orderTasks("activity", live.map((t) => t.id)) || [];
    const ids = groups.flatMap((g) => g.ids);
    return ids.map((id) => live.find((t) => t.id === id)).filter(Boolean);
  } catch (_) {
    return live;
  }
}

export function GridOverlay() {
  const o = useObservable(grid);
  if (!o) return null;
  return html`<${GridBody} key=${o.n} label=${o.label} candidates=${o.candidates} />`;
}

function GridBody({ label, candidates }) {
  const narrow = useNarrow();
  const excluded = useSlice(gridExcluded);
  const [dismissed, setDismissed] = useState(() => new Set());
  const [crop, setCropState] = useState(() => initialCrop(narrow, gridCropChoice));
  const [choosing, setChoosing] = useState(false);
  const [wanted, setWanted] = useState(0);
  const top = useRef(null);
  const tasks = useStore((s) => (s.snap && s.snap.tasks) || []);
  const byId = new Map(tasks.map((t) => [t.id, t]));
  const pg = gridPage(gridIds(candidates.map((id) => ({ id })), null, [...excluded, ...dismissed]), wanted);
  const ids = pg.ids;
  // The new page is read from its first cell, also when turned from the bottom.
  const turn = (d) => { setWanted(pg.page + d); if (top.current) top.current.scrollIntoView({ block: "start" }); };
  const pager = html`<span class="session-grid-pager">
    ${pg.pages > 1 ? html`<${Button} title="前のページ" disabled=${pg.page === 0} onClick=${() => turn(-1)}>‹ 前<//>` : null}
    <span class="session-grid-count">${pg.label}</span>
    ${pg.pages > 1 ? html`<${Button} title="次のページ" disabled=${pg.page === pg.pages - 1} onClick=${() => turn(1)}>次 ›<//>` : null}
  </span>`;
  const toggle = (id) => gridExcluded.set(excluded.includes(id) ? excluded.filter((x) => x !== id) : [...excluded, id]);
  const close = () => grid.set(null);
  const cl = cropLabel(crop);
  // Esc in a stream cell's turn box interrupts that agent; it must not ALSO
  // close the grid.
  const onClose = (reason) => {
    const el = globalThis.document && document.activeElement;
    if (reason === "cancel" && el && el.closest && el.closest(".session-stream")) return;
    close();
  };
  return html`<${Dialog} open size="full" title=${`セッショングリッド (scope: ${label || "all"})`} onClose=${onClose}>
    <div class="session-pane-bar" ref=${top}>
      <${Button} pressed=${choosing} onClick=${() => setChoosing(!choosing)}>含める session ▾<//>
      <${Button} title=${cl.title} pressed=${crop} onClick=${() => { gridCropChoice = !crop; setCropState(!crop); }}>${cl.text}<//>
      ${pager}
    </div>
    ${choosing ? html`<div class="session-grid-choose">
      <div class="session-pane-bar">
        <${Button} onClick=${() => gridExcluded.set([])}>☑ 全<//>
        <${Button} onClick=${() => gridExcluded.set([...new Set([...excluded, ...candidates])])}>☐ 全解除<//>
      </div>
      ${candidates.map((id) => html`<label key=${id} class="session-grid-choice">
        <input type="checkbox" checked=${!excluded.includes(id)} onChange=${() => toggle(id)} />
        <span class="session-mono">${gridCellLabel(id, byId.get(id), knownRepoPaths()).text}</span>
      </label>`)}
    </div>` : null}
    ${ids.length === 0 ? html`<p class="session-muted">表示する session がありません(含める session で選び直せます)。</p>` : null}
    <div class="session-grid">
      ${ids.map((id) => html`<${GridCell} key=${id} id=${id} task=${byId.get(id)} crop=${crop} onClose=${close}
          onDismiss=${() => setDismissed(new Set([...dismissed, id]))} />`)}
    </div>
    ${pg.pages > 1 ? html`<div class="session-pane-bar session-grid-foot">${pager}</div>` : null}
  <//>`;
}

// GridCell: a PTY cell owns its pane (made here, started and closed by
// PaneView's mount / unmount); a stream cell owns its stream attach.
function GridCell({ id, task, crop, onClose, onDismiss }) {
  const stream = isStreamKind(task);
  const label = gridCellLabel(id, task, knownRepoPaths());
  const [pending, setPending] = useState(false);
  const [p] = useState(() => (stream ? null : openPane(gridKey(id), id, { capReplay: true }))); // 128 KiB of replay: a small crop
  const attach = () => { onClose(); if (stream) openChatFor(id); else reattach(id); };
  return html`<section class="session-grid-cell">
    <header class="session-grid-head">
      <span class="session-grid-label" title=${label.title}>${label.text}${stream ? " ‹stream›" : ""}${pending ? " ⚑" : ""}</span>
      <${LifeBadge} taskId=${id} />
      ${p ? html`<${PaneControls} p=${p} crop=${crop} />` : null}
      <${Button} class="session-icon-btn" size="sm" title=${stream ? "チャット" : "リアタッチ"} onClick=${attach}>${stream ? "💬" : "↪"}<//>
      <${Button} class="session-icon-btn" size="sm" title="知らせる… (何で起こすかを選ぶ)" onClick=${() => openWatch(id)}>🔔<//>
      <${Button} class="session-icon-btn" size="sm" title="閉じる" onClick=${onDismiss}>✕<//>
    </header>
    ${p ? html`<${PaneView} p=${p} crop=${crop} />` : html`<${StreamCell} id=${id} onPending=${setPending} />`}
  </section>`;
}

// PaneControls: a cell's ⤓ (after the operator panned a cropped cell) and ⏸ / ▶.
function PaneControls({ p, crop }) {
  const st = useObservable(p.state);
  const pl = pauseLabel(st.live);
  return html`${crop && !st.follow ? html`<${Button} class="session-icon-btn" size="sm" title="左下に戻して追従" onClick=${() => refollow(p)}>⤓<//>` : null}
    <${Button} class="session-icon-btn" size="sm" title=${pl.title} onClick=${() => togglePaneLive(p)}>${pl.text}<//>`;
}

function StreamCell({ id, onPending }) {
  const [cell] = useState(() => openStreamCell(gridKey(id), id));
  const s = useObservable(cell.stream.obs);
  useEffect(() => () => cell.close(), [cell]);
  useEffect(() => { onPending(!!s.pending); }, [s.pending]);
  return html`<${StreamPanel} taskId=${id} stream=${cell.stream} compact />`;
}
