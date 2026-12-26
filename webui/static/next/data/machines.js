// 機械: the physical topology. The server and every machine a runner runs on is
// a box, with its runners and their live tasks inside; the line into a box
// carries the transport, who dialed, the address and the relay. The clients are
// listed after them by address. Everything drawn comes from
// harness.topology() (cli.BuildTopology), the picture `topology` prints and the
// TUI shows. 接続 draws the logical connections and is another screen.
import { useMemo, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Badge } from "../kit/badge.js";
import { useStore } from "../kernel/use_store.js";
import { invoke } from "../kernel/intents.js";
import { harness } from "./bridge.js";
import {
  machineTree, transportText, addrText, dialedText, relayText, agentsText, sameNameText, foldTasks,
} from "./machines_model.js";

const statusTone = (s) => (s === "Idle" ? "ok" : s === "Busy" || s === "Draining" ? "warn" : "muted");

// addr false: the runners of one box are at different addresses or come in
// different ways, and each runner's own line says which.
function Edge({ link, addr = true }) {
  const relay = relayText(link);
  return html`<div class="data-mach-edge">
    <span class="data-mach-transport">${transportText(link)}</span>
    <span>${dialedText(link)}</span>
    ${addr ? html`<span class="data-mach-id">${addrText(link)}</span>` : null}
    <span class=${relay.warn ? "data-mach-warn" : ""}>${relay.text}</span>
  </div>`;
}

function Tasks({ tasks }) {
  const [all, setAll] = useState(false);
  const { shown, more } = foldTasks(tasks, all);
  return html`${shown.map((t) => html`<button type="button" key=${t.id} class="data-mach-task" onClick=${() => invoke("navigate", "task", t.id)}>
      <span class="data-mach-id">${t.id.slice(0, 8)}</span>
      <${Badge} tone=${t.status}>${t.status}<//>
      <span class="data-mach-repo">${t.agent || "-"}</span>
      <span class="data-mach-repo">${t.repo}</span>
      <span class="data-mach-now">${t.now}</span>
    </button>`)}
    ${more > 0 ? html`<${Button} size="sm" onClick=${() => setAll(true)}>さらに ${more} 件<//>` : null}
    ${all && tasks.length > foldTasks(tasks, false).shown.length ? html`<${Button} size="sm" onClick=${() => setAll(false)}>畳む<//>` : null}`;
}

function Runner({ r, own }) {
  return html`<div class="data-mach-runner">
    <div class="data-mach-head">
      <button type="button" class="data-mach-open" title="Runners を開く" onClick=${() => invoke("navigate", "runners")}>runner <span class="data-mach-id">${r.id.slice(0, 8)}</span></button>
      <${Badge} tone=${statusTone(r.status)}>${r.status}<//>
      <span>${r.active_tasks}/${r.max_tasks}</span>
    </div>
    ${own ? html`<${Edge} link=${r.link} />` : null}
    <div class="data-mach-note">${agentsText(r)}</div>
    <${Tasks} tasks=${r.tasks} />
    ${r.unlisted_tasks > 0 ? html`<div class="data-mach-note">ほかに動いている task ${r.unlisted_tasks} 件(一覧に無い)</div>` : null}
  </div>`;
}

function Machine({ node }) {
  const m = node.machine;
  const same = sameNameText(m);
  return html`<li class="data-mach-node">
    <${Edge} link=${m.link} addr=${m.same_link} />
    <section class="data-mach-box">
      <div class="data-mach-head">
        <h3 class="data-mach-name">${m.hostname || "(hostname なし)"}</h3>
        <${Badge} tone="info">${m.goos}<//>
        <span>task ${m.active_tasks}/${m.max_tasks}</span>
        <span class="data-mach-note">runner ${m.runners.length}</span>
      </div>
      ${same ? html`<div class="data-mach-warn">${same}</div>` : null}
      <div class="data-mach-runners">${m.runners.map((r) => html`<${Runner} key=${r.id} r=${r} own=${!m.same_link} />`)}</div>
    </section>
    <${Machines} nodes=${node.children} />
  </li>`;
}

function Machines({ nodes }) {
  return nodes.length ? html`<ul class="data-mach-list">${nodes.map((n) => html`<${Machine} key=${n.machine.key} node=${n} />`)}</ul>` : null;
}

function Clients({ top }) {
  const total = top.clients.reduce((n, a) => n + a.conns.length, 0);
  return html`<section class="data-mach-box">
    <div class="data-mach-head"><h3 class="data-mach-name">クライアント</h3>
      ${top.clients_error ? html`<span class="data-mach-warn">読めなかった: ${top.clients_error}</span>` : html`<span>接続 ${total}</span>`}</div>
    <div class="data-mach-runners">${top.clients.map((a) => html`<div key=${a.addr} class="data-mach-runner">
      <div class="data-mach-id">${a.addr || "アドレス不明"}</div>
      ${a.conns.map((c) => html`<div key=${c.cid} class="data-mach-head" title=${c.cid}>
        <${Badge} tone="info">${c.label}<//><span>${c.transport}</span>
        ${c.principal_task ? html`<button type="button" class="data-mach-open" onClick=${() => invoke("navigate", "task", c.principal_task)}>task <span class="data-mach-id">${c.principal_task.slice(0, 8)}</span></button>` : null}
      </div>`)}
    </div>`)}</div>
    <p class="data-mach-note">アドレスごとのまとまりで、機械ごとではない。agent の接続は含まない(接続の画面にある)。</p>
  </section>`;
}

export function MachinesView() {
  const snap = useStore((s) => s.snap);
  const seq = snap ? snap.seq : 0;
  const top = useMemo(() => (seq ? harness.topology() : null), [seq]);
  if (!top) return html`<p class="data-mach-note">読み込み中…</p>`;
  const limits = top.runners_withheld ? snap.runnersWithheldNote : top.runners_limited ? snap.runnersLimitedNote : "";
  return html`<div class="data-view">
    <div class="data-mach-server"><h3 class="data-mach-name">server</h3>
      ${top.runners_withheld ? null : html`<span>機械 ${top.machines.length} · runner ${top.runner_count}</span>`}</div>
    ${limits ? html`<div class="data-mach-warn">(${limits})</div>` : null}
    ${!top.machines.length && !limits ? html`<p class="data-mach-note">接続している runner はありません。</p>` : null}
    <${Machines} nodes=${machineTree(top)} />
    ${top.unplaced.length ? html`<section class="data-mach-box">
      <h3 class="data-mach-name">一覧に無い runner の task (${top.unplaced.length})</h3>
      <${Tasks} tasks=${top.unplaced} />
    </section>` : null}
    <${Clients} top=${top} />
    <p class="data-mach-note">アドレスは server から見たもの(NAT や proxy があればその外側)。中継の先は dial record のアドレス。箱は runner が名乗った hostname と OS ごと。VM も独立した箱で、載っているホストとの関係は描かない。runner の無い機械は出ない。</p>
  </div>`;
}
