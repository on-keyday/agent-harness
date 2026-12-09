// Opening a session (the intent openSession, and the command line's ctx
// openSession / sessionReq / routeAmbiguous): 新規作成's button, `session new`
// and a resume all open through here, so one request cannot open two ways
// depending on where it was made (main.js:7227-7264).
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Dialog } from "../kit/dialog.js";
import { invoke } from "../kernel/intents.js";
import { harness } from "./bridge.js";
import { spawnFlags, report, errorText } from "./state.js";
import { sessionRequest, openKind, retryRequest } from "./session_req_model.js";
import { openManageDialog, registerDialogKind } from "./layer.js";

// sessionReq: a request with the spawn defaults as its panel.
export function sessionReq(opts) {
  return sessionRequest(opts, spawnFlags());
}

// openSession resolves with the task id: queued in background / opened
// detached (nothing mounts; the new task's detail opens), streamed into the
// chat, or attached to the shared terminal — the session unit's
// showTerminal, which owns the one xterm (architecture spec §8 item 1).
// It rejects as the bridge does, ambiguous_runner included; each caller
// routes that to the picker with its own re-issue.
export async function openSession(req) {
  const kind = openKind(req);
  const id = await harness.startInteractive(req);
  if (kind === "detached") {
    invoke("refreshSnapshot").catch(() => {});
  } else if (kind === "chat") {
    await invoke("openChatFor", id);
  } else {
    await invoke("showTerminal", id);
  }
  return id;
}

// openAndReport: openSession for a button — the result line, the move IA §8.1
// asks for, and the picker on ambiguous_runner.
export async function openAndReport(req) {
  const done = (id, r) => {
    if (r.runMode === "background") report(`background: ${id} queued`);
    else if (openKind(r) === "detached") report(`session: ${id} (detached)`);
    if (openKind(r) === "detached") invoke("navigate", "task", id).catch(() => {});
  };
  try {
    done(await openSession(req), req);
    return true;
  } catch (e) {
    if (routeAmbiguous(e, req, async (r) => done(await openSession(r), r))) return true;
    const what = req.runMode === "background" ? "background" : req.eventStream ? "startInteractive --stream" : "startInteractive";
    report(`${what}: ${errorText(e)}`, "error");
    return false;
  }
}

// routeAmbiguous: true (and the picker opens) when e is an ambiguous_runner
// refusal with candidates; false otherwise.
export function routeAmbiguous(e, baseReq, reissue) {
  if (e && e.code === "ambiguous_runner" && Array.isArray(e.candidates)) {
    openManageDialog("runnerPicker", { candidates: e.candidates, baseReq, reissue: reissue || ((r) => openSession(r)) });
    return true;
  }
  return false;
}

// RunnerPicker: one block per runner, one button per agent it offers. A pick
// re-issues the failed request pinned to that runner (retryRequest).
function RunnerPicker({ candidates, baseReq, reissue, onClose }) {
  const pick = async (c, agent) => {
    onClose();
    try {
      await reissue(retryRequest(baseReq, c, agent));
    } catch (e) {
      report(`retry: ${errorText(e)}`, "error");
    }
  };
  return html`<${Dialog} open size="md" title="Ambiguous runner — pick one" onClose=${onClose}>
    <div class="manage-list">
      ${candidates.map((c, i) => html`<div key=${i} class="manage-picker-row">
        <div class="manage-row-inline"><strong>${c.hostname || "(unknown)"}</strong>
          <span class="manage-note">[${c.activeTasks}/${c.maxTasks}]</span></div>
        <div class="manage-note">${c.matchedRoot || "(no matched root)"}</div>
        <div class="manage-note"><code>${c.cid || ""}</code></div>
        <div class="manage-actions">
          ${(c.profiles && c.profiles.length ? c.profiles : [""]).map((p) =>
            html`<${Button} key=${p || "default"} onClick=${() => pick(c, p)}>${p || "(default)"}<//>`)}
        </div>
      </div>`)}
    </div>
  <//>`;
}
registerDialogKind("runnerPicker", RunnerPicker);
