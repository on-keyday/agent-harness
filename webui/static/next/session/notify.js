// The 通知 screen (IA §8.4; session inventory W1-W6): the feed, the task
// events, the send form and the watchers armed now. Arriving notifications are taken in at all times
// (not only while this screen is up): each new one lands in the feed and, past
// the grace window after a (re)connect, pops a notice and beeps.
import { useEffect, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Card } from "../kit/card.js";
import { Badge } from "../kit/badge.js";
import { Field } from "../kit/field.js";
import { pushNotice } from "../kit/notice.js";
import { getState } from "../kernel/store.js";
import { useStore, useSlice } from "../kernel/use_store.js";
import { taskEvents } from "../kernel/task_events.js";
import { writeText } from "../kit/clipboard.js";
import { onHook } from "../kernel/hooks.js";
import { invoke } from "../kernel/intents.js";
import { prefFor } from "../kernel/prefs.js";
import { connection } from "../kernel/runtime.js";
import { watcherWaitsFor } from "../kernel/classic.js";
import { harness } from "./bridge.js";
import { createFeed, feedActions } from "./notify_model.js";
import { observable, useObservable } from "./state.js";
import { reattach, openChatFor, resumeOneClick, report } from "./terminal.js";
import { openSessionPreview } from "./pane.js";

const prefs = prefFor("session");
const feed = createFeed();
const entries = observable([]);

// ---- the beep (Web Audio; old main.js:4360-4395) ---------------------------------
// Browsers keep audio locked until a user gesture, so the context is made and
// resumed lazily and unlocked on the first pointer / key event. Default on.

const soundOn = () => prefs.get("notifySound", "on") !== "off";
let audio = null;
function ensureAudio() {
  if (!audio) {
    const AC = globalThis.AudioContext || globalThis.webkitAudioContext;
    if (!AC) return null;
    try { audio = new AC(); } catch (_) { return null; }
  }
  if (audio.state === "suspended") audio.resume().catch(() => {});
  return audio;
}
function beep() {
  const ctx = ensureAudio();
  if (!ctx || ctx.state !== "running") return; // not unlocked yet
  const t0 = ctx.currentTime;
  const osc = ctx.createOscillator();
  const gain = ctx.createGain();
  osc.type = "sine";
  osc.frequency.setValueAtTime(880, t0);
  osc.frequency.setValueAtTime(1175, t0 + 0.08);
  gain.gain.setValueAtTime(0.0001, t0);
  gain.gain.exponentialRampToValueAtTime(0.16, t0 + 0.01);
  gain.gain.exponentialRampToValueAtTime(0.0001, t0 + 0.25);
  osc.connect(gain).connect(ctx.destination);
  osc.start(t0);
  osc.stop(t0 + 0.26);
}

export function installNotify() {
  onHook("harness_onNotifyEvent", (json) => {
    const r = feed.admit(json);
    if (!r) return;
    entries.set(feed.entries());
    if (!r.toast) return;
    const e = r.entry;
    // A tap opens the 通知 screen, where the entry can be acted on (old
    // main.js:4339-4345); ✕ only dismisses.
    pushNotice({
      level: e.level === "error" ? "error" : e.level === "warn" ? "warn" : "info",
      title: `${e.level.toUpperCase()} ${e.time}`,
      text: e.src ? `${e.body}\n${e.src}` : e.body,
      onClick: () => invoke("navigate", "notify").catch(() => {}),
    });
    if (soundOn()) beep();
  });
  // The re-subscribe after every reconnect replays the server's ring; the
  // grace window keeps that burst out of the notices (it still reaches the
  // feed, deduplicated).
  connection.registerOnConnected(() => {
    feed.connected();
    harness.watchNotifications().catch((e) => console.error("watchNotifications:", e));
  });
  if (globalThis.addEventListener) {
    globalThis.addEventListener("pointerdown", ensureAudio, { once: true });
    globalThis.addEventListener("keydown", ensureAudio, { once: true });
  }
}

// ---- the screen ----------------------------------------------------------------------

const TONE = { error: "danger", warn: "warn", info: "info" };

function FeedEntry({ e }) {
  const [acts, setActs] = useState(null);
  // The actions follow the task's state NOW, read from a fresh snapshot.
  const open = async () => {
    if (acts) { setActs(null); return; }
    let t = null;
    try {
      await invoke("refreshSnapshot");
      t = ((getState().snap && getState().snap.tasks) || []).find((x) => x.id === e.taskId) || null;
    } catch (_) { t = null; }
    setActs({ task: t, list: feedActions(t) });
  };
  const run = (act) => {
    setActs(null);
    const id = e.taskId;
    if (act === "preview") openSessionPreview(id);
    else if (act === "reattach") reattach(id);
    else if (act === "chat") openChatFor(id);
    else if (act === "resume") resumeOneClick(acts.task || { id }, { conversation: true });
    else if (act === "detail") invoke("openTaskActions", id).catch(() => {});
  };
  return html`<div class="session-feed-entry">
    <div class="session-feed-head">
      <${Badge} tone=${TONE[e.level] || "info"}>${e.level.toUpperCase()}<//>
      <span class="session-muted">${e.time}</span>
      ${e.id ? html`<span class="session-muted" title=${e.id.title}>${e.id.text}</span>` : null}
    </div>
    <div class="session-feed-body">${e.body}</div>
    ${e.src ? html`<div class="session-muted session-mono">${e.src}</div>` : null}
    ${e.taskId ? html`<div class="session-feed-actions">
      <${Button} size="sm" pressed=${!!acts} onClick=${open}>▸ 操作<//>
      ${acts ? acts.list.map((a) => html`<${Button} key=${a.act} size="sm" onClick=${() => run(a.act)}>${a.label}<//>`) : null}
    </div>` : null}
  </div>`;
}

function Feed() {
  const list = useObservable(entries);
  if (!list.length) return html`<p class="session-muted">まだ通知はありません</p>`;
  // Newest first on a phone-sized list: the one just toasted is at the top.
  return html`<div class="session-feed">${[...list].reverse().map((e) => html`<${FeedEntry} key=${e.key} e=${e} />`)}</div>`;
}

// TaskEvents: what started, ended or connected, newest first
// (kernel/task_events.js).
function TaskEvents() {
  const list = useSlice(taskEvents) || [];
  if (!list.length) return html`<p class="session-muted">このページを開いてからの出来事はまだありません</p>`;
  const copy = async () => {
    const ok = await writeText(list.map((e) => `[${e.at}] ${e.text}`).join("\n"));
    pushNotice({ level: ok ? "info" : "warn", text: ok ? "コピーした" : "copy failed" });
  };
  return html`<div>
    <${Button} size="sm" title="全部を古い順にコピー" onClick=${copy}>⧉ コピー<//>
    <div class="session-feed">${[...list].reverse().map((e, i) => html`<div key=${list.length - i} class="session-feed-entry session-mono">
      <span class="session-muted" title=${e.at}>${e.time}</span> ${e.text.replace(/ ts=\d+/, "")}</div>`)}</div>
  </div>`;
}

function SendForm() {
  const [level, setLevel] = useState("info");
  const [title, setTitle] = useState("");
  const [text, setText] = useState("");
  const [result, setResult] = useState("");
  const [sound, setSound] = useState(soundOn());
  const send = async () => {
    setResult("sending…");
    try {
      await harness.sendNotification({ level, title, text });
      setResult("sent");
    } catch (e) { setResult(`error: ${e.message}`); }
  };
  return html`<${Card} title="通知を送る">
    <${Field} label="Level"><select value=${level} onChange=${(e) => setLevel(e.currentTarget.value)}>
      <option value="info">info</option><option value="warn">warn</option><option value="error">error</option>
    </select><//>
    <${Field} label="Title"><input type="text" maxlength="256" value=${title} placeholder="notification title"
      onInput=${(e) => setTitle(e.currentTarget.value)} /><//>
    <${Field} label="Text" hint="4000 文字まで(server は code point で数える。欄は UTF-16 単位なので先に止まる)">
      <textarea rows="4" maxlength="4000" value=${text} placeholder="notification body"
        onInput=${(e) => setText(e.currentTarget.value)}></textarea><//>
    <div class="session-pane-bar">
      <${Button} variant="primary" needs="Notify" onClick=${send}>Send<//>
      <span class="session-muted">${result}</span>
    </div>
    <label class="session-check"><input type="checkbox" checked=${sound}
      onChange=${(e) => { const on = e.currentTarget.checked; setSound(on); prefs.set("notifySound", on ? "on" : "off"); if (on) beep(); }} /> 🔔 通知音</label>
  <//>`;
}

// Watching: the armed watchers this operator can see (await-idle and
// await-progress share the registry), each with its kill (IA §7-15 moved it
// here from the connections screen).
function Watching() {
  const ws = useStore((s) => (s.snap && (s.snap.idle_watchers || s.snap.watchers)) || []);
  const [now, setNow] = useState(Date.now());
  useEffect(() => { setNow(Date.now()); }, [ws]);
  const kill = async (w) => {
    try {
      await harness.awaitIdleKill(Number(w.watcher_id));
      report(`killed watcher ${w.watcher_id}`);
      invoke("refreshSnapshot").catch(() => {});
    } catch (e) { report(`await-idle kill error: ${e.message}`, "error"); }
  };
  if (!ws.length) return html`<p class="session-muted">armed な watcher はありません</p>`;
  return html`<div class="session-watchers">${ws.map((w) => html`<div key=${w.watcher_id} class="session-watcher">
    <span class="session-mono">#${w.watcher_id} ${w.task ? w.task.slice(0, 8) + "…" : "-"} ${w.sink === "board" ? `board ${w.topic}` : w.sink}</span>
    <span>${watcherWaitsFor(w)}</span>
    <span class="session-muted">${w.armed_unix_ms ? `${Math.max(0, Math.round((now - w.armed_unix_ms) / 1000))}s` : "-"} · by ${w.by}</span>
    <${Button} size="sm" variant="danger" onClick=${() => kill(w)}>kill<//>
  </div>`)}</div>`;
}

export function NotifyView() {
  const [tab, setTab] = useState("feed");
  const nw = useStore((s) => ((s.snap && (s.snap.idle_watchers || s.snap.watchers)) || []).length);
  const tabs = [["feed", "feed"], ["events", "タスクの出来事"], ["send", "送信"], ["watch", `見張り中 (${nw})`]];
  return html`<div class="session-notify">
    <div class="session-tabs" role="tablist">
      ${tabs.map(([id, label]) => html`<${Button} key=${id} pressed=${tab === id} onClick=${() => setTab(id)}>${label}<//>`)}
    </div>
    ${tab === "feed" ? html`<${Feed} />` : tab === "events" ? html`<${TaskEvents} />` : tab === "send" ? html`<${SendForm} />` : html`<${Watching} />`}
  </div>`;
}
