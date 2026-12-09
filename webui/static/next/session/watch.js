// 「🔔 知らせる…」 (session inventory W5; IA §7-12 renamed it from 通知… so 通知
// names the screen only): pick what should wake the operator — the session
// going quiet, the hooks' lifecycle, the program's status, any of those, or
// the task's next progress line. Every choice notifies (the feed AND the
// server's --notify-hook egress). The last pick is remembered and focused.
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Dialog } from "../kit/dialog.js";
import { getState } from "../kernel/store.js";
import { prefFor } from "../kernel/prefs.js";
import { invoke } from "../kernel/intents.js";
import { harness } from "./bridge.js";
import { watchMenu, watchResultLine } from "./notify_model.js";
import { observable, useObservable } from "./state.js";
import { layersShown } from "./layers.js";
import { report } from "./terminal.js";

const prefs = prefFor("session");
const open = observable(null); // the task the menu is for

// The row a menu needs (kind, status, progressAt); a task the list has not
// drawn yet is taken as a live session with no progress yet (old main.js:7585).
function taskFor(id) {
  return ((getState().snap && getState().snap.tasks) || []).find((t) => t.id === id)
    || { id, kind: "Interactive", status: "Running", progressAt: "0" };
}

export function openWatch(taskId) {
  if (!taskId) return;
  const t = taskFor(taskId);
  if (!watchMenu(t, "").choices.length) {
    report(`watch ${taskId.slice(0, 12)}: a finished task has nothing left to watch`);
    return;
  }
  if (!layersShown("知らせる…")) return;
  open.set(t);
}

export function WatchDialog() {
  const t = useObservable(open);
  if (!t) return null;
  const m = watchMenu(t, prefs.get("watchChoice", ""));
  const close = () => open.set(null);
  const arm = async (c) => {
    close();
    prefs.set("watchChoice", c.key);
    try {
      const r = c.arm.fn === "awaitProgress" ? await harness.awaitProgress(c.arm.opts) : await harness.awaitIdle(c.arm.opts);
      report(watchResultLine(c.arm.fn, t.id, c.key, r));
      invoke("refreshSnapshot").catch(() => {});
    } catch (e) {
      report(`${c.arm.fn === "awaitProgress" ? "await-progress" : "await-idle"}: ${e.message}`, "error");
    }
  };
  return html`<${Dialog} open size="sm" title=${`${t.id.slice(0, 12)} — 何で知らせる?`} onClose=${close}>
    <div class="session-watch-choices">
      ${m.choices.map((c) => html`<${Button} key=${c.key} variant=${c.key === m.focus ? "primary" : "default"}
          onClick=${() => arm(c)}>${c.label} (${c.key})<//>`)}
    </div>
  <//>`;
}
