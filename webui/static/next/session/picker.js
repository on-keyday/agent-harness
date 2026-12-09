// The runner picker (session inventory T9): an open matched more than one
// (runner, agent). One block per runner, one button per agent it offers; the
// pick is the candidate's `pin` — its identity, or its cid for a runner
// without one, decided in Go so the page never chooses (old
// pickRunnerAndRetry, main.js:7127-7193). host and ip are cleared by the
// caller: a hostname can itself be shared by two runners, which is why the
// picker exists.
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Dialog } from "../kit/dialog.js";
import { observable, useObservable } from "./state.js";
import { layersShown } from "./layers.js";

const request = observable(null); // {candidates, resolve}

// pickRunner answers {pin, agent} or null when cancelled.
export function pickRunner(candidates) {
  return new Promise((resolve) => {
    const prev = request.get();
    if (prev) prev.resolve(null);
    if (!layersShown("runner の選択")) { resolve(null); return; }
    request.set({ candidates: candidates || [], resolve });
  });
}

export function RunnerPicker() {
  const r = useObservable(request);
  if (!r) return null;
  const done = (v) => { request.set(null); r.resolve(v); };
  return html`<${Dialog} open size="md" title="runner / agent を選ぶ" onClose=${() => done(null)}
      actions=${[html`<${Button} key="cancel" onClick=${() => done(null)}>キャンセル<//>`]}>
    <p class="session-muted">複数の runner / agent が当てはまりました。開く先を選んでください。</p>
    ${r.candidates.map((c, i) => html`<div key=${c.pin || i} class="session-picker-runner">
      <div class="session-picker-head">
        <strong>${c.hostname || "(unknown)"}</strong>
        <span class="session-muted">[${c.activeTasks}/${c.maxTasks}]</span>
      </div>
      <div class="session-mono session-muted">${c.matchedRoot || "(no matched root)"}</div>
      <div class="session-mono session-muted">${c.cid || ""}</div>
      <div class="session-picker-agents">
        ${(c.profiles && c.profiles.length ? c.profiles : [""]).map((p) => html`<${Button} key=${p || "default"}
            onClick=${() => done({ pin: c.pin, agent: p })}>${p || "(default)"}<//>`)}
      </div>
    </div>`)}
  <//>`;
}
