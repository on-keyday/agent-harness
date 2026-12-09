// The session unit (共有端末・chat・preview / grid・通知・記録).
//
// register() runs once the wasm bridge is ready (app.js). It claims the Go→JS
// hooks this unit listens to, fills its views (terminal, notify, records),
// provides its intents and contributes its command-line ctx key — architecture
// spec §3, §4.5, §4.6, §4.8, §4.10.
import { registerView } from "../kernel/shell.js";
import { registerLayer } from "../kernel/layers.js";
import { provide, invoke } from "../kernel/intents.js";
import { contribute } from "../kernel/command.js";
import { defineSlice, subscribe, getState } from "../kernel/store.js";
import { TerminalView, installTerminal, showTerminal, reattach, openChatFor, resumeOneClick, switchRunMode } from "./terminal.js";
import { pickRunner } from "./picker.js";
import { installChatHooks, chatTask } from "./stream.js";
import { installPanes, openSessionPreview, openGridSet } from "./pane.js";
import { openWatch } from "./watch.js";
import { NotifyView, installNotify } from "./notify.js";
import { RecordsView } from "./records.js";
import { SessionLayers } from "./layers.js";
import { resumeTarget, resumeLabel, oneTapAvailable } from "./resume_model.js";

// The two one-tap resume buttons' labels for every finished task, for the
// detail (tasks) to draw: {[taskId]: {conversation, fresh, runner, any}}. The
// destination rule (IA §5.2 D3) lives once, in resume_model.js; the buttons
// invoke resumeOneClick(task, {conversation}) and the same rule picks it.
const resumeLabels = defineSlice("session", "resumeLabels", {});

function trackResumeLabels() {
  let seen = -1;
  const update = (s) => {
    if (!s.snap || s.snap.seq === seen) return;
    seen = s.snap.seq;
    const out = {};
    for (const t of s.snap.tasks || []) {
      if (!oneTapAvailable(t)) continue;
      const target = resumeTarget(t, s.snap.runners);
      out[t.id] = { conversation: resumeLabel(true, target), fresh: resumeLabel(false, target), runner: target.runner, any: target.any };
    }
    resumeLabels.set(out);
  };
  subscribe(update);
  update(getState());
}

export function register() {
  installTerminal();
  installChatHooks();
  installPanes();
  installNotify();
  trackResumeLabels();

  registerView("session", "terminal", TerminalView);
  registerView("session", "notify", NotifyView);
  registerView("session", "records", RecordsView);
  // The preview, the grid, the watch menu and the runner picker: over any screen.
  registerLayer("session", SessionLayers);

  provide("session", "showTerminal", (taskId, note) => showTerminal(taskId, note));
  provide("session", "reattach", (taskId) => reattach(taskId));
  provide("session", "openChatFor", (taskId, opts) => openChatFor(taskId, opts));
  provide("session", "openSessionPreview", (taskId) => openSessionPreview(taskId));
  provide("session", "openGridSet", (req) => openGridSet(req));
  provide("session", "openWatchMenu", (taskId) => openWatch(taskId));
  provide("session", "openRecords", (taskId) => invoke("navigate", "records", taskId));
  provide("session", "openTranscripts", (taskId) => invoke("navigate", "records", taskId));
  provide("session", "resumeOneClick", (task, opts) => resumeOneClick(task, opts));
  // The detail's ⇄ foreground / background (tasks C13 / C14).
  provide("session", "switchRunMode", (task) => switchRunMode(task));
  // One runner picker for every open that can be ambiguous (manage's opens too).
  provide("session", "pickRunner", (candidates) => pickRunner(candidates));

  contribute("session", { chatTaskID: () => chatTask.get() });
}
