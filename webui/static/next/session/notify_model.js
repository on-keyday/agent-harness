// Notifications, without DOM (session inventory W1-W6).
//
// The server replays its ring (the last 64) to every subscriber, the
// re-subscribe after a reconnect included; notifySeenTracker (classic
// notify_models.js) drops what this page already showed by identity
// (server_epoch, seq). The toast and the beep also wait out a grace window
// after each 'connected' so the replay of what WAS missed lands in the feed
// without a burst of toasts (old main.js:261-267, 4397-4404).
import { notifySeenTracker, notifyIdLabel, watchChoices, watchArm } from "../kernel/classic.js";
import { isLive, isPtyKind, isStreamKind } from "./terminal_model.js";

export const FEED_CAP = 200;
export const TOAST_SUPPRESS_MS = 1500;

// entryOf derives what the feed entry and the toast both show (old
// notifyParts, main.js:4290-4299): level, time, "title — text" without a
// dangling separator, and the source with the full task id.
export function entryOf(e, now = Date.now()) {
  const level = e.level || "info";
  const time = new Date(e.ts ? e.ts * 1000 : now).toLocaleTimeString();
  let body = e.title || "";
  if (e.text) body = body ? `${body} — ${e.text}` : e.text;
  let src = e.hostname ? `${e.origin || ""}@${e.hostname}` : (e.origin || "");
  if (e.task_id) src += " · " + String(e.task_id);
  return { level, time, body: body || "(no body)", src, taskId: e.task_id ? String(e.task_id) : "", id: notifyIdLabel(e) };
}

// createFeed keeps the feed: admit(raw, now) parses one event, drops a replay,
// appends, caps at FEED_CAP and answers {entry, toast} — toast false inside
// the grace window — or null for a repeat / malformed event.
export function createFeed() {
  const seen = notifySeenTracker();
  let entries = [];
  let n = 0;
  let quietUntil = 0;
  return {
    entries: () => entries,
    connected(now = Date.now()) { quietUntil = now + TOAST_SUPPRESS_MS; },
    admit(json, now = Date.now()) {
      let e;
      try { e = typeof json === "string" ? JSON.parse(json) : json; } catch (_) { return null; }
      if (!e || !seen.admit(e)) return null;
      const entry = { key: ++n, ...entryOf(e, now) };
      entries = [...entries, entry];
      if (entries.length > FEED_CAP) entries = entries.slice(entries.length - FEED_CAP);
      return { entry, toast: now >= quietUntil };
    },
  };
}

// feedActions: what a tapped entry offers, gated by the task's CURRENT state
// (looked up at tap time — it may have changed since the notification): a live
// PTY session → preview and reattach; a live stream → the chat; a finished
// task → resume; a task the snapshot no longer has → all three, as a fallback
// (old main.js:4474-4497). Answers [{act, label}] or {note} when none applies.
export function feedActions(task) {
  if (task === null || task === undefined) {
    return [{ act: "preview", label: "🔍 プレビュー" }, { act: "reattach", label: "↪ Reattach" }, { act: "resume", label: "▶ 会話を継いで再開" }];
  }
  const out = [];
  if (isPtyKind(task) && isLive(task)) out.push({ act: "preview", label: "🔍 プレビュー" }, { act: "reattach", label: "↪ Reattach" });
  if (isStreamKind(task) && isLive(task)) out.push({ act: "chat", label: "💬 チャット" });
  if (["Succeeded", "Failed", "Cancelled"].includes(task.status)) out.push({ act: "resume", label: "▶ 会話を継いで再開" });
  out.push({ act: "detail", label: "詳細" });
  return out;
}

// watchMenu: the choices of 🔔 知らせる… for task, and the one to focus (the
// last pick, remembered). Each choice carries the bridge call it makes.
export function watchMenu(task, last) {
  const choices = watchChoices(task).map((c) => ({ ...c, arm: watchArm(c, task) }));
  const focus = choices.find((c) => c.key === last) || choices[0] || null;
  return { choices, focus: focus ? focus.key : "" };
}

// watchResultLine: what an armed watch reports (old main.js:7569-7572).
export function watchResultLine(fn, taskId, key, r) {
  const verb = fn === "awaitProgress" ? "await-progress" : "await-idle";
  return `${verb} ${String(taskId).slice(0, 12)} (${key}): ${r.status}${r.watcherId ? ` (watcher ${r.watcherId})` : ""}`;
}
