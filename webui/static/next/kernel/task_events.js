// The record of task and runner events (T-084), for looking up what happened
// when: shown on the 通知 screen, apart from the notifications and from the
// command output. No toast and no sound. The snapshot refresh an event causes
// is the poll's, not this.
import { defineSlice } from "./store.js";
import { taskEventBanner } from "./classic.js";

export const MAX_TASK_EVENTS = 500;
const events = defineSlice("kernel", "taskEvents", []);
export const taskEvents = { get: events.get, id: events.id };

// recordTaskEvent keeps one event of harness_onTaskEvent, oldest first, the
// routine kinds left out by taskEventBanner.
export function recordTaskEvent(json, now = new Date()) {
  let line = "";
  try { line = JSON.parse(json).line; } catch (_) { return; }
  const text = taskEventBanner(line);
  if (text === null) return;
  events.set([...events.get(), { at: now.toISOString(), time: now.toLocaleTimeString(), text }].slice(-MAX_TASK_EVENTS));
}
