// The shared terminal (architecture spec §8 item 1; session inventory T1-T11,
// C1): the ONE xterm the browser drives a session with, its attach paths, the
// far-side close notice, the touch keys, and the terminal screen.
//
// Single writer: Go writes the shared xterm only from the current session's
// pump (cli/open_interactive_wasm.go) and calls harness_xtermWrite, which
// kernel/hooks.js lets exactly one listener claim — the one below. Every
// attach of the shared terminal is inside runAttach (terminal_model.js),
// which advances the epoch first; terminal_model_test.mjs checks that no
// attachSession / startInteractive call in session/ escapes it.
//
// The xterm outlives the screen: views mount and unmount with the route, so
// the Terminal is made once and its element moves into whichever host the
// terminal screen renders. Output that arrives while the screen is closed
// still lands in the terminal's buffer.
import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Card } from "../kit/card.js";
import { askConfirm, askText } from "../kit/dialog.js";
import { pushNotice } from "../kit/notice.js";
import { TaskPickDialog } from "../kit/task_field.js";
import { TaskRowBody } from "../kit/task_row.js";
import { rowModel } from "../kit/task_row_model.js";
import { writeText } from "../kit/clipboard.js";
import { defineSlice, getState } from "../kernel/store.js";
import { useSlice, useStore } from "../kernel/use_store.js";
import { claimHook } from "../kernel/hooks.js";
import { invoke } from "../kernel/intents.js";
import { connection } from "../kernel/runtime.js";
import { echo } from "../kernel/command.js";
import { NARROW_QUERY } from "../kernel/views.js";
import { parseDurationMs } from "../kernel/classic.js";
import { harness } from "./bridge.js";
import {
  createAttachGate, createResizeGate, keySequence, typedWithMods, TOUCH_KEYS, closedNotice,
  isLive, isStreamKind, liveSessions, emptyOffer,
} from "./terminal_model.js";
import { resumeRequest, resumeTarget, isRunnerBusy, isAmbiguous } from "./resume_model.js";
import { ChatPanel, openChat, closeChat, chatTask } from "./stream.js";
import { pickRunner } from "./picker.js";
import { openWatch } from "./watch.js";
import { observable, useObservable } from "./state.js";

// What the shell's header chip and other units read: the task this page is
// driving, in the shared xterm ("pty") or the chat ("chat"). kernel/views.js
// TERMINAL_CHIP names this slice.
export const attached = defineSlice("session", "attached", { taskId: "", mode: "", note: "" });

const quick = observable("");     // a session that closed but is still alive: one-tap reattach
const notice = observable("");    // the last detach / error line under the header

const FONT = '"Cascadia Mono", "JetBrains Mono", "DejaVu Sans Mono", "Liberation Mono", Menlo, Consolas, "Courier New", monospace';

const gate = createAttachGate();
const resizeGate = createResizeGate();

// ---- report: a button's result goes to the command output and a notice -----------

export function report(text, level = "info") {
  echo(text);
  pushNotice({ level, text });
}

// copyScreenText: what a terminal shows as plain text. The selection when there
// is one, else the rows now on screen. The browser's right-click Copy was seen
// missing from the menu over xterm, and a phone has no way to select at all.
export function screenText(term) {
  if (!term) return "";
  if (term.hasSelection && term.hasSelection()) return term.getSelection();
  const buf = term.buffer && term.buffer.active;
  if (!buf) return "";
  const lines = [];
  for (let y = buf.viewportY; y < buf.viewportY + term.rows; y++) {
    const l = buf.getLine(y);
    if (l) lines.push(l.translateToString(true));
  }
  return lines.join("\n").replace(/\s+$/, "");
}

export async function copyScreen(term) {
  const text = screenText(term);
  if (!text) { report("コピーする文字がありません", "warn"); return; }
  const ok = await writeText(text);
  report(ok ? `コピーしました (${text.length} 文字)` : "コピーに失敗しました", ok ? "info" : "warn");
}

// ---- touch keys (shared with the preview, pane.js) ----------------------------------

// createMods: one row's Ctrl / Shift. key(name) answers the bytes a special key
// sends and disarms both; typed(data) applies an armed Ctrl to the next typed
// character from the OS keyboard.
export function createMods() {
  const o = observable({ ctrl: false, shift: false });
  return {
    o,
    toggle(name) { o.update((m) => ({ ...m, [name]: !m[name] })); },
    reset() { o.set({ ctrl: false, shift: false }); },
    key(name) {
      const m = o.get();
      const seq = keySequence(name, m);
      if (m.ctrl || m.shift) o.set({ ctrl: false, shift: false });
      return seq;
    },
    typed(data) {
      const r = typedWithMods(data, o.get());
      if (r.usedCtrl) o.update((m) => ({ ...m, ctrl: false }));
      return r.data;
    },
  };
}

// TouchKeys sends straight to the session without focusing the terminal, so a
// touch-key-only action (Shift+Tab, Esc) does not pop the soft keyboard. The
// scroll keys move xterm's own scrollback and are never sent.
export function TouchKeys({ mods, send, getTerm }) {
  const m = useObservable(mods.o);
  const press = (k) => {
    if (k.mod) { mods.toggle(k.mod); return; }
    if (k.key) { const seq = mods.key(k.key); if (seq !== null) send(seq); return; }
    const t = getTerm();
    if (!t) return;
    if (k.scroll === "pageup") t.scrollPages(-1);
    else if (k.scroll === "pagedown") t.scrollPages(1);
    else t.scrollToBottom();
  };
  return html`<div class="session-touch-keys">
    ${TOUCH_KEYS.map((k) => html`<${Button} key=${k.label} class="session-touch-key" title=${k.title}
        pressed=${k.mod ? m[k.mod] : undefined} onClick=${() => press(k)}>${k.label}<//>`)}
  </div>`;
}

// ---- the shared Terminal -------------------------------------------------------------

const mods = createMods();
let term = null;
let fit = null;
const used = observable(false); // the terminal has been attached once on this page

function shared() {
  if (term) return term;
  term = new Terminal({ convertEol: true, fontSize: 13, fontFamily: FONT });
  fit = new FitAddon.FitAddon();
  term.loadAddon(fit);
  term.onData((d) => harness.sendInteractive(mods.typed(d)));
  return term;
}

// fitAndResize fits the xterm to its host and tells the PTY when the grid
// changed; force (after an attach) tells the new PTY even at the same size.
// A forced send that cannot run yet (the screen is not mounted: the route
// moves after the attach) waits for the host's mount.
let forcePending = false;
function fitAndResize(force) {
  if (force) forcePending = true;
  if (!term || !term.element || !term.element.isConnected) return;
  try { fit.fit(); } catch (_) { /* not laid out */ }
  // No PTY attached: nothing to tell (the bridge would log "no active
  // interactive session"); the next attach forces its own send.
  if (attached.get().mode !== "pty") return;
  if (forcePending) { resizeGate.forget(); forcePending = false; }
  if (resizeGate.send(term.cols, term.rows)) harness.resizeInteractive({ cols: term.cols, rows: term.rows });
}

// A replay leaves the viewport scrolled up; frames keep arriving after the
// attach resolves, so pin now, next frame and shortly after.
function scrollToBottom() {
  if (!term) return;
  term.scrollToBottom();
  requestAnimationFrame(() => term && term.scrollToBottom());
  setTimeout(() => term && term.scrollToBottom(), 120);
}

// prepareShow is the moment "the terminal is now what you look at": the chat
// goes away (it was wired at two of five paths on the old page), the quick
// reattach is moot, the old screen is cleared, and the route moves.
function prepareShow() {
  quick.set("");
  notice.set("");
  closeChat();
  shared().reset();
  used.set(true);
  invoke("navigate", "terminal").catch(() => {});
}

function setAttached(taskId, mode, note) {
  attached.set({ taskId: taskId || "", mode: taskId ? mode : "", note: taskId ? note : "" });
}

// ---- the attach paths -----------------------------------------------------------------

// reattach takes the control seat of a live session (old reattachTo).
// Read-only observation is the preview's job: the old 👁 route that
// view-attached THIS xterm was removed (no size authority, it mis-rendered).
export function reattach(taskId) {
  if (!taskId) return Promise.resolve();
  return gate.runAttach(async () => {
    prepareShow();
    try {
      const id = await harness.attachSession(taskId, "control");
      setAttached(id, "pty", "reattached");
      scrollToBottom();
    } catch (err) {
      setAttached("", "", "");
      notice.set(`error: ${err.message}`);
    }
    fitAndResize(true);
  });
}

// showTerminal: a foreground PTY open somebody else made (manage's openSession
// after harness.startInteractive resolved) becomes what the terminal shows.
export function showTerminal(taskId, note = "session") {
  return gate.runAttach(async () => {
    prepareShow();
    setAttached(taskId, "pty", note);
    scrollToBottom();
    fitAndResize(true);
  });
}

// openPty opens a session request on the shared terminal and shows it. It
// rejects as the bridge does; the caller routes ambiguous_runner / runner busy.
function openPty(req, note) {
  return gate.runAttach(async () => {
    const id = await harness.startInteractive(req);
    prepareShow();
    setAttached(id, "pty", note);
    scrollToBottom();
    fitAndResize(true);
    return id;
  });
}

// openResumed opens a one-tap resume: an event stream into its chat, anything
// else on the terminal. It rejects as openPty does.
async function openResumed(req, note) {
  if (!req.eventStream) return openPty(req, note);
  return gate.runAttach(async () => {
    const id = await harness.startInteractive(req);
    await openChatFor(id);
    return id;
  });
}

const runnerRows = () => (getState().snap && getState().snap.runners) || [];

// resumeOneClick (intent): a finished task resumed on the terminal, or in the
// chat for an event stream, with or without its conversation. anyRunner true / false names the destination (the
// explicit four, tasks C19-C22); undefined lets the D3 rule pick it.
export async function resumeOneClick(task, opts = {}) {
  if (!task) return;
  if (task.runMode === "background") return invoke("openResumeDialog", task);
  const conversation = !!opts.conversation;
  let runner;
  if (opts.anyRunner === true) runner = "";
  else if (opts.anyRunner === false) runner = typeof task.assignedTo === "string" ? task.assignedTo : "";
  else runner = resumeTarget(task, runnerRows()).runner;
  return resumeOn(task, conversation, runner);
}

async function resumeOn(task, conversation, runner) {
  const note = `${conversation ? "resumed conversation" : "resumed"} ${runner ? "assigned" : "any runner"}`;
  const req = resumeRequest(task, { conversation, runner });
  try {
    await openResumed(req, note);
  } catch (err) {
    if (isAmbiguous(err)) {
      const pick = await pickRunner(err.candidates);
      if (!pick) return;
      try { await openResumed({ ...req, host: "", ip: "", runner: pick.pin, agent: pick.agent }, note); }
      catch (e2) { report(`retry: ${e2.message}`, "error"); }
      return;
    }
    // The assigned runner filled up after the snapshot: offer any runner in
    // place, not an alert (IA §5.2 D3, §12-16).
    if (runner && isRunnerBusy(err)) {
      const ok = await askConfirm({
        title: "assigned の runner が満杯です",
        message: "その runner は新しい session を受け付けませんでした(runner busy)。any runner で再開しますか?",
        confirmLabel: "any runner で再開",
      });
      if (ok) return resumeOn(task, conversation, "");
      return;
    }
    report(`resume: ${err.message}`, "error");
  }
}

// openChatFor (intent): the chat is the terminal screen's view of a Stream task.
export async function openChatFor(taskId, opts) {
  if (!taskId) return;
  quick.set("");
  notice.set("");
  setAttached(taskId, "chat", "chat");
  invoke("navigate", "terminal").catch(() => {});
  await openChat(taskId, opts);
}

// detach leaves the session running and lets go of it (「切断」, old Stop streaming).
export function detach() {
  const a = attached.get();
  if (a.mode === "chat") closeChat();
  else harness.detachInteractive();
  setAttached("", "", "");
  quick.set("");
}

// switchRunMode moves a running session between foreground and background;
// background asks for a deadline, prefilled 1h (old main.js:8901-8930).
export async function switchRunMode(task) {
  if (!task) return;
  if (task.runMode === "background") {
    try {
      await harness.sessionMode({ taskId: task.id, runMode: "foreground" });
      report(`session mode ${task.id.slice(0, 12)}: foreground`);
      invoke("refreshSnapshot").catch(() => {});
    } catch (e) { report(`session mode: ${e.message}`, "error"); }
    return;
  }
  const validate = (v) => { try { return parseDurationMs("deadline", v) > 0 ? "" : "deadline を入れてください"; } catch (e) { return e.message; } };
  const dl = await askText({ title: `${task.id.slice(0, 12)}… を background にする`, message: "deadline (90s / 5m / 1h30m)", defaultValue: "1h", validate });
  if (dl === null) return;
  try {
    await harness.sessionMode({ taskId: task.id, runMode: "background", deadlineMs: parseDurationMs("deadline", dl) });
    report(`session mode ${task.id.slice(0, 12)}: background (deadline ${dl})`);
    invoke("refreshSnapshot").catch(() => {});
  } catch (e) { report(`session mode: ${e.message}`, "error"); }
}

// ---- hooks and the reconnect re-check ------------------------------------------------

export function installTerminal() {
  claimHook("harness_xtermWrite", (u8) => shared().write(u8));

  // The attached session ended from the far side: another client took it
  // over, or it exited. The terminal keeps its output (for reading what
  // happened); the header says what happened; a still-live session gets the
  // one-tap reattach. An attach during the snapshot below wins (epoch).
  claimHook("harness_onInteractiveClosed", async (taskId, reason) => {
    const mine = gate.epoch();
    let task;
    if (!reason) {
      try {
        await invoke("refreshSnapshot");
        task = ((getState().snap && getState().snap.tasks) || []).find((t) => t.id === taskId) || null;
      } catch (_) { task = undefined; } // the connection itself dropped
    }
    const n = closedNotice(reason, task);
    if (!gate.current(mine)) return;
    const short = String(taskId || "").slice(0, 12);
    setAttached("", "", "");
    notice.set(`detached: ${short}… (${n.kind})`);
    echo(`[interactive] ${short}… ${n.kind}`);
    if (n.ended) pushNotice({ level: "info", text: `[interactive] ${short}… ${n.kind}` });
    quick.set(n.reattachable ? taskId : "");
  });

  // After a reconnect, a reattach offered while the link was down is checked
  // against a working snapshot: kept if the session is alive, dropped if not.
  connection.registerOnConnected(async () => {
    const id = quick.get();
    if (!id) return;
    try {
      await invoke("refreshSnapshot");
      const t = ((getState().snap && getState().snap.tasks) || []).find((x) => x.id === id);
      quick.set(t && isLive(t) ? id : "");
    } catch (_) { /* still flaky: keep it for the next reconnect */ }
  });
}

// ---- the screen ------------------------------------------------------------------------

function useNarrow() {
  const mq = globalThis.matchMedia ? matchMedia(NARROW_QUERY) : null;
  const [narrow, setNarrow] = useState(mq ? mq.matches : false);
  useEffect(() => {
    if (!mq) return undefined;
    const on = () => setNarrow(mq.matches);
    mq.addEventListener("change", on);
    return () => mq.removeEventListener("change", on);
  }, []);
  return narrow;
}

// XtermHost: the shared xterm's place on screen. On a phone the column is
// pinned to the VISUAL viewport, so the terminal and its touch keys stay above
// the on-screen keyboard (the keyboard overlays content; dvh does not shrink).
function XtermHost({ column, narrow }) {
  const ref = useRef(null);
  useEffect(() => {
    const el = ref.current;
    const t = shared();
    if (!t.element) { t.open(el); }
    else el.appendChild(t.element);
    fitAndResize(false);
    try { t.refresh(0, t.rows - 1); } catch (_) { /* nothing drawn yet */ }
    const ro = new ResizeObserver(() => fitAndResize(false));
    ro.observe(el);
    const vv = globalThis.visualViewport;
    let raf = 0;
    let lastH = "";
    const fitColumn = () => {
      const col = column.current;
      if (!col) return;
      if (!vv || !narrow) { if (col.style.height) { col.style.height = ""; lastH = ""; } return; }
      const top = col.getBoundingClientRect().top - vv.offsetTop;
      // The frame reserves room at the bottom (the narrow nav sits there) as
      // its own bottom padding; whatever it reserves, the column ends above it.
      let reserve = 0;
      for (let el = col.parentElement; el; el = el.parentElement) {
        const cs = getComputedStyle(el);
        reserve += (parseFloat(cs.paddingBottom) || 0) + (parseFloat(cs.borderBottomWidth) || 0);
      }
      const h = Math.max(200, Math.round(vv.height - top - reserve)) + "px";
      // Re-applying the same height re-fires the viewport events: a loop.
      if (h === lastH) return;
      lastH = h;
      col.style.height = h;
      fitAndResize(false);
    };
    const onVV = () => { if (!raf) raf = requestAnimationFrame(() => { raf = 0; fitColumn(); }); };
    if (vv) { vv.addEventListener("resize", onVV); vv.addEventListener("scroll", onVV); }
    fitColumn();
    return () => {
      ro.disconnect();
      if (vv) { vv.removeEventListener("resize", onVV); vv.removeEventListener("scroll", onVV); }
      if (raf) cancelAnimationFrame(raf);
    };
  }, [narrow]);
  return html`<div class="session-xterm" ref=${ref}></div>`;
}

// Empty: nothing attached. Offers the most recently active live terminals as
// rows (IA §8.2), and every live session, chats included, in the shared picker.
// What a row says follows each poll; the order is taken again only when the set
// of sessions changes or the picker opens or closes, so a poll does not move a
// button under the finger.
function Empty() {
  const tasks = useStore((s) => (s.snap && s.snap.tasks) || NO_TASKS);
  const [picking, setPicking] = useState(false);
  const live = liveSessions(tasks);
  const order = useMemo(() => {
    const ids = live.map((t) => t.id);
    try { return (harness.orderTasks("activity", ids) || []).flatMap((g) => g.ids); }
    catch (_) { return ids; } // bridge not ready: snapshot order
  }, [live.map((t) => t.id).sort().join(), picking]);
  const { rows, all } = emptyOffer(live, order);
  const repoPaths = tasks.map((t) => t.repoPath).filter(Boolean);
  const pick = (id) => {
    const t = all.find((x) => x.id === id);
    return isStreamKind(t) ? openChatFor(id) : reattach(id);
  };
  return html`<${Card} class="session-empty" title="何も attach していません">
    <p class="session-muted">${all.length
      ? "最近動いた順に出しています。選ぶとこの画面で操作できます。"
      : "live な session はありません。"}</p>
    ${rows.map((t) => html`<div key=${t.id} class="session-empty-row" title=${`${t.id}\n${t.repoPath || ""}`}>
      <${TaskRowBody} r=${rowModel(t, Date.now(), repoPaths)} />
      <div class="session-empty-actions">
        <${Button} needs="AttachSession" onClick=${() => reattach(t.id)}>↪ Reattach<//>
        <${Button} needs="AttachSession" onClick=${() => invoke("openSessionPreview", t.id)}>🔍 プレビュー<//>
      </div>
    </div>`)}
    ${all.length > rows.length ? html`<${Button} onClick=${() => setPicking(true)}>他の session を選ぶ (全 ${all.length} 件)<//>` : null}
    <${TaskPickDialog} open=${picking} onClose=${() => setPicking(false)} onPick=${pick} tasks=${all}
      filter=${isLive} title="attach する session" />
  <//>`;
}

const NO_TASKS = [];

function TerminalView() {
  const a = useSlice(attached);
  const q = useObservable(quick);
  const n = useObservable(notice);
  const chatId = useObservable(chatTask);
  const wasUsed = useObservable(used);
  const narrow = useNarrow();
  const column = useRef(null);
  const task = useStore((s) => (a.taskId ? ((s.snap && s.snap.tasks) || []).find((t) => t.id === a.taskId) || null : null));
  const chatMode = a.mode === "chat" && chatId;
  const head = a.taskId
    ? `${chatMode ? "chat" : "attached"}: ${a.taskId.slice(0, 12)}… (${a.note})`
    : (n || "attach していません");
  // The touch keys show at every width, as the old page's #touch-keys did
  // (hidden only in chat mode, main.js:5635); showing them on a narrow screen
  // only was a misreading of that page (IA §15.10, corrected 2026-12-22).
  return html`<div class=${`session-term${narrow ? " session-term-narrow" : ""}`} ref=${column}>
    <div class="session-term-head">
      <span class="session-term-title" title=${a.taskId || ""}>${head}</span>
      <div class="session-term-actions">
        ${a.taskId && !chatMode && wasUsed ? html`<${Button} title="選択中の文字、なければ見えている画面をコピー" onClick=${() => copyScreen(term)}>⧉ コピー<//>` : null}
        ${a.taskId ? html`<${Button} onClick=${detach}>切断<//>` : null}
        ${a.taskId ? html`<${Button} onClick=${() => openWatch(a.taskId)}>🔔 知らせる…<//>` : null}
        ${task && isLive(task) ? html`<${Button} needs="SessionMode" onClick=${() => switchRunMode(task)}>${task.runMode === "background" ? "⇄ foreground に切替" : "⇄ background に切替…"}<//>` : null}
        ${q ? html`<${Button} variant="primary" needs="AttachSession" onClick=${() => reattach(q)}>↪ このセッションに再アタッチ<//>` : null}
      </div>
    </div>
    ${a.taskId && !chatMode && n ? html`<div class="session-muted">${n}</div>` : null}
    ${!a.taskId && !wasUsed ? html`<${Empty} />` : null}
    ${chatMode ? html`<${ChatPanel} />` : null}
    ${!chatMode && wasUsed ? html`<${XtermHost} column=${column} narrow=${narrow} />` : null}
    ${!chatMode && wasUsed && !a.taskId ? html`<${Empty} />` : null}
    ${!chatMode && wasUsed ? html`<${TouchKeys} mods=${mods} send=${(seq) => harness.sendInteractive(seq)} getTerm=${() => term} />` : null}
  </div>`;
}

export { TerminalView };
