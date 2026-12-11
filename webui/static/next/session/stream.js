// The event-stream chat (the terminal screen's view of a Stream task) and the
// transcript panel a grid cell over a stream session reuses (session
// inventory C1-C3, P9). The folding rules are stream_model.js; this draws them
// and sends what the operator writes through the bridge.
import { useEffect, useRef, useState } from "preact/hooks";
import { isKey } from "../kit/keys.js";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { askText } from "../kit/dialog.js";
import { claimHook, claimKeyed } from "../kernel/hooks.js";
import { harness } from "./bridge.js";
import { createStreamLog, answersOf, answerLine, suggestionLabel } from "./stream_model.js";
import { observable, useObservable } from "./state.js";

const summarize = (req) => harness.questionSummary(JSON.stringify(req));

// streamStop / streamPaneStop may answer a Promise or throw synchronously when
// nothing is attached; either is fine.
function quietly(fn) {
  try {
    const r = fn();
    if (r && typeof r.catch === "function") r.catch(() => {});
  } catch (_) { /* nothing attached */ }
}

// A stream: an observable snapshot of its log plus the log itself.
function makeStream() {
  const obs = observable({ lines: [], pending: null, status: "" });
  const log = createStreamLog((s) => obs.set(s));
  return { obs, log };
}

// ---- the chat ----------------------------------------------------------------

export const chatTask = observable("");   // "" = no chat attached
const chat = makeStream();

// The three hooks cli/streamchat_wasm.go calls for the chat, by task id.
export function installChatHooks() {
  claimHook("harness_streamOpen", (taskId) => { if (taskId === chatTask.get()) chat.log.setStatus("attached"); });
  claimHook("harness_streamLine", (taskId, line, display) => {
    if (taskId === chatTask.get()) chat.log.line(line, display, summarize);
  });
  claimHook("harness_streamClosed", (taskId, err) => {
    if (taskId === chatTask.get()) chat.log.setStatus(err ? `stream ended: ${err}` : "stream ended");
  });
}

// openChat attaches the chat to a stream task. noScrollback asks for the tail
// only (the command line's --no-scrollback; low-bandwidth mode does it for
// every attach in the bridge).
export async function openChat(taskId, opts) {
  quietly(() => harness.streamStop());
  chatTask.set(taskId);
  chat.log.reset();
  // Said explicitly: a chat on a freshly RESUMED task shows nothing for a
  // while — the replay comes from a new ring and the agent reads its own
  // history first. A blank panel there reads as broken (old main.js:5652-5656).
  chat.log.setStatus("attaching… (resume 直後はエージェントが履歴を読み終えるまで無言のことがあります)");
  try {
    await harness.streamStart(taskId, { noScrollback: !!(opts && opts.noScrollback) });
  } catch (err) {
    chat.log.setStatus(`attach failed: ${err.message}`);
  }
}

export function closeChat() {
  if (!chatTask.get()) return;
  quietly(() => harness.streamStop());
  chatTask.set("");
  chat.log.reset();
}

export function ChatPanel() {
  const taskId = useObservable(chatTask);
  return html`<${StreamPanel} taskId=${taskId} stream=${chat} />`;
}

// ---- grid cells over stream sessions -------------------------------------------

// openStreamCell attaches one grid cell (key "grid:<id>") and answers it with
// close(), which detaches and releases its hooks.
export function openStreamCell(key, taskId) {
  const s = makeStream();
  const releases = [
    claimKeyed("harness_streamPaneOpen", key, () => s.log.setStatus("attached")),
    claimKeyed("harness_streamPaneLine", key, (_k, line, display) => s.log.line(line, display, summarize)),
    claimKeyed("harness_streamPaneClosed", key, (_k, err) => s.log.setStatus(err ? `stream ended: ${err}` : "stream ended")),
  ];
  s.log.setStatus("attaching…");
  harness.streamPaneStart(key, taskId).catch((err) => s.log.setStatus(`attach failed: ${err.message}`));
  return {
    stream: s,
    close() {
      for (const r of releases) r(); // before the stop, so a racing hook finds no listener
      quietly(() => harness.streamPaneStop(key));
    },
  };
}

// ---- the panel -------------------------------------------------------------------

// StreamPanel draws one stream: the transcript, the pending request's control,
// and the turn box. compact is a grid cell.
export function StreamPanel({ taskId, stream, compact = false }) {
  const s = useObservable(stream.obs);
  const logRef = useRef(null);
  const atBottom = useRef(true);
  const [text, setText] = useState("");

  // Follow the tail only when the reader was already there: scrolling up to
  // read must not be yanked back by the next event.
  useEffect(() => {
    const el = logRef.current;
    if (el && atBottom.current) el.scrollTop = el.scrollHeight;
  }, [s.lines]);

  const fail = (what) => (err) => stream.log.append(`✗ ${what}: ${err.message}`, "err");
  // No local echo: the adapter puts the turn on the stream, so this view shows
  // it the way every other client and a later replay do.
  const send = () => {
    const t = text.trim();
    if (!t || !taskId) return;
    setText("");
    stream.log.setStatus("");
    return harness.streamTurn(taskId, t).catch(fail("送信できませんでした"));
  };
  const interrupt = () => {
    if (!taskId) return;
    stream.log.append("▶ 中断", "you");
    return harness.streamInterrupt(taskId).catch(fail("中断"));
  };
  const finish = () => {
    if (!taskId) return;
    stream.log.append("▶ finish（このターンを完走して終了します）", "you");
    return harness.streamFinish(taskId).catch(fail("finish"));
  };
  // Enter sends, Shift+Enter is a newline, Esc interrupts — and never leaves:
  // in a grid cell Esc would otherwise close the whole grid.
  const onKey = (e) => {
    if (isKey(e) && !e.shiftKey) { e.preventDefault(); send(); return; }
    if (isKey(e, "Escape")) { e.preventDefault(); e.stopPropagation(); interrupt(); }
  };

  return html`<div class=${`session-stream${compact ? " session-stream-compact" : ""}`}>
    <div class="session-stream-log" ref=${logRef} aria-live="polite"
        onScroll=${(e) => { const el = e.currentTarget; atBottom.current = el.scrollTop + el.clientHeight >= el.scrollHeight - 8; }}>
      ${s.lines.map((l) => html`<div key=${l.n} class=${`session-stream-line session-tone-${l.tone}`}>${l.text}</div>`)}
    </div>
    ${s.pending ? html`<${Pending} key=${s.pending.id} taskId=${taskId} req=${s.pending} stream=${stream} />` : null}
    <div class="session-stream-input">
      <textarea class="session-stream-text" rows=${compact ? 1 : 2} value=${text}
        placeholder="message the agent… (Enter 送信 · Esc 中断)"
        onInput=${(e) => setText(e.currentTarget.value)} onKeyDown=${onKey}></textarea>
      <div class="session-stream-buttons">
        <${Button} variant="primary" onClick=${send}>送信<//>
        <${Button} title="走っているターンを中断する（セッションは生きたまま）" onClick=${interrupt}>⏹ 中断<//>
        <${Button} title="agent の stdin を閉じる: 実行中のターンは完走して終了する（kill ではない）" onClick=${finish}>⏏ finish<//>
      </div>
    </div>
    <div class="session-stream-status">${s.status}</div>
  </div>`;
}

// Pending: the request awaiting an answer — an approval (the tool and its
// input WHOLE, which the log's one-liner drops) or a question form.
function Pending({ taskId, req, stream }) {
  const settle = () => stream.log.setPending(null);
  const answer = async (behavior, message, suggestion) => {
    settle();
    stream.log.append((behavior === "deny" ? "▶ 拒否 " : "▶ 許可 ") + (req.tool || "") + (message ? ": " + message : ""),
      behavior === "deny" ? "err" : "you");
    stream.log.setStatus("resuming…");
    try {
      await harness.streamApprove(taskId, req.id, behavior, message, suggestion);
    } catch (err) {
      stream.log.append("✗ 応答を送れませんでした: " + err.message, "err");
    }
  };
  // A refusal's reason reaches the agent verbatim; cancelling the reason
  // dialog leaves the request pending.
  const deny = async () => {
    const reason = await askText({ title: "拒否の理由", message: "エージェントがそのまま読みます。空でも可", defaultValue: "" });
    if (reason === null) return;
    return answer("deny", reason, -1);
  };
  if (req.questions && req.questions.length) {
    return html`<${QuestionForm} taskId=${taskId} req=${req} stream=${stream} onDeny=${deny} />`;
  }
  let input = null;
  if (req.input !== undefined) {
    try { input = JSON.stringify(req.input, null, 2); } catch (_) { input = String(req.input); }
  }
  return html`<div class="session-approval">
    <h3 class="session-approval-title">⚑ ${req.tool || "?"} を実行してよいか (${req.id || ""})</h3>
    ${req.description ? html`<div class="session-muted">${req.description}</div>` : null}
    ${input !== null ? html`<pre class="session-approval-input">${input}</pre>` : null}
    <div class="session-approval-buttons">
      <${Button} variant="primary" title="このツール呼び出しを実行させる" onClick=${() => answer("allow", "", -1)}>✔ 許可<//>
      <${Button} variant="danger" title="実行させない。理由はエージェントに verbatim で届く" onClick=${deny}>✘ 拒否<//>
      ${(req.suggestions || []).map((sg, i) => html`<${Button} key=${i}
          title="許可した上で、この提案も受け入れる（以後の挙動が変わる標準の変更）"
          onClick=${() => answer("allow", "", i)}>${suggestionLabel(sg)}<//>`)}
    </div>
  </div>`;
}

// QuestionForm: per question a radio row (pick one) or checkboxes (pick any)
// plus its own free text, then a free reply. Whether 送信 is enabled is Go's
// rule (harness.questionComplete).
function QuestionForm({ taskId, req, stream, onDeny }) {
  const qs = req.questions;
  const [picks, setPicks] = useState(() => qs.map(() => []));
  const [other, setOther] = useState(() => qs.map(() => ""));
  const [reply, setReply] = useState("");
  const answers = answersOf(qs, picks, other);
  let complete = false;
  try { complete = !!harness.questionComplete(JSON.stringify(req), JSON.stringify(answers), reply); } catch (_) { complete = false; }
  const pick = (i, label, multi, on) => setPicks((p) => p.map((v, j) => {
    if (j !== i) return v;
    if (!multi) return on ? [label] : [];
    return on ? [...v.filter((x) => x !== label), label] : v.filter((x) => x !== label);
  }));
  const send = async () => {
    stream.log.setPending(null);
    stream.log.append(answerLine(qs, answers, reply.trim()), "you");
    stream.log.setStatus("resuming…");
    try {
      await harness.streamAnswer(taskId, req.id, answers, reply.trim());
    } catch (err) {
      stream.log.append("✗ 回答を送れませんでした: " + err.message, "err");
    }
  };
  return html`<div class="session-approval">
    <h3 class="session-approval-title">❓ 質問に答えてください (${req.id || ""})</h3>
    ${qs.map((q, i) => html`<fieldset key=${i} class="session-question">
      <legend>${(q.header ? q.header + ": " : "") + q.question + (q.multi_select ? "（複数選択）" : "（1つ選択）")}</legend>
      ${(q.options || []).map((o) => html`<label key=${o.label} class="session-question-opt">
        <input type=${q.multi_select ? "checkbox" : "radio"} name=${`q-${taskId}-${req.id}-${i}`} value=${o.label}
          checked=${picks[i].includes(o.label)}
          onChange=${(e) => pick(i, o.label, q.multi_select, e.currentTarget.checked)} />
        ${" " + o.label}
        ${o.description ? html`<span class="session-muted"> — ${o.description}</span>` : null}
      </label>`)}
      <input class="session-question-other" type="text" placeholder="その他（自分の言葉で答える）" value=${other[i]}
        onInput=${(e) => { const v = e.currentTarget.value; setOther((o) => o.map((x, j) => (j === i ? v : x))); }} />
    </fieldset>`)}
    <textarea class="session-question-reply" rows="2" placeholder="自由回答（どの質問にも当てはまらない返事）" value=${reply}
      onInput=${(e) => setReply(e.currentTarget.value)}></textarea>
    <div class="session-approval-buttons">
      <${Button} variant="primary" disabled=${!complete} onClick=${send}>✔ 送信<//>
      <${Button} variant="danger" title="質問に答えない。理由はエージェントに verbatim で届く" onClick=${onDeny}>✘ 拒否<//>
    </div>
  </div>`;
}
