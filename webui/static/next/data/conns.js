// Conns view (data unit: D-020..D-026; IA §8.6: 5 collapsible sections).
// Uses classic graph.js renderConnTopology / renderConnList / renderTrsfTable
// inside dedicated empty Preact ref containers (architecture spec §4.7).
import { useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";
import { isKey } from "../kit/keys.js";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Row } from "../kit/row.js";
import { Card } from "../kit/card.js";
import { Badge } from "../kit/badge.js";
import { Field } from "../kit/field.js";
import { TaskField } from "../kit/task_field.js";
import { askConfirm } from "../kit/dialog.js";
import { pushNotice } from "../kit/notice.js";
import { useStore, useSlice } from "../kernel/use_store.js";
import { invoke } from "../kernel/intents.js";
import {
  renderConnTopology, renderConnList, renderTrsfTable, trsfTargetRows,
} from "../kernel/classic.js";
import { harness } from "./bridge.js";
import { connsFocus, rawState, tapState } from "./slices.js";
import { toggleForwardTap, toggleExecTap } from "./taps.js";
import {
  formatForwardSummary, formatExecSummary, formatWatcherSummary,
  parseRawHexInput, encodeRawTextInput, formatRawPane, rawCounters, rawTarget, httpRequestSpec, HTTP_METHODS,
} from "./conns_model.js";
import { rawConnect, rawClose, rawDrop, rawSelect, rawSendBytes, rawSendRequest } from "./raw.js";
import { isFileTaskEligible } from "./files_model.js";
import { pagePath } from "./preview_model.js";
import { openPreviewOverlay } from "./preview.js";

// A scrolling box that follows its newest line while the reader is at the
// bottom, and stays where it is once they have scrolled up.
function TailPre({ text, empty = "" }) {
  const ref = useRef(null);
  const stick = useRef(true);
  useLayoutEffect(() => {
    if (ref.current && stick.current) ref.current.scrollTop = ref.current.scrollHeight;
  }, [text]);
  return html`<pre class="data-pre" ref=${ref}
    onScroll=${(e) => { const el = e.currentTarget; stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 24; }}>${text || empty}</pre>`;
}

// killRow asks, naming the row, and says so when the kill is refused.
async function killRow(title, message, kill) {
  if (!(await askConfirm({ title, message, danger: true, confirmLabel: "Kill" }))) return;
  try {
    await kill();
    await invoke("refreshSnapshot");
  } catch (e) {
    pushNotice({ level: "error", text: `${title} 失敗: ${e.message || e}` });
  }
}

export function ConnsView() {
  const snap = useStore((s) => s.snap);
  const focus = useSlice(connsFocus);
  const taps = useSlice(tapState);
  const raw = useSlice(rawState);
  const [openExecs, setOpenExecs] = useState({}); // exec id -> its whole command is shown
  const conns = (snap && snap.conns) || [];
  const tasks = (snap && snap.tasks) || [];
  const forwards = (snap && snap.forwards) || [];
  const execs = (snap && snap.execs) || [];
  const watchers = (snap && snap.idle_watchers) || [];

  const topoRef = useRef(null);
  const listRef = useRef(null);
  const trsfRef = useRef(null);

  const [trsfOpen, setTrsfOpen] = useState(false);
  const [trsfTarget, setTrsfTarget] = useState(""); // "runner:<id>" | "client:<cid>" | ""
  const [trsfEvery, setTrsfEvery] = useState(1000);
  const [trsfErr, setTrsfErr] = useState("");
  const [trsfNote, setTrsfNote] = useState("");

  // Raw TCP / HTTP client state
  const [rawTask, setRawTask] = useState("");
  const [rawHost, setRawHost] = useState("127.0.0.1");
  const [rawPort, setRawPort] = useState("8080");
  // Where the runner connects from: the task's environment (forward_local)
  // unless ticked, then the runner's host (forward_local_host).
  const [rawOnHost, setRawOnHost] = useState(false);
  const [rawPagePath, setRawPagePath] = useState("/");
  const [rawMode, setRawMode] = useState("bytes"); // "bytes" | "http"
  const [rawView, setRawView] = useState("text"); // "text" | "hex"
  const [rawInput, setRawInput] = useState("");
  const [rawNewline, setRawNewline] = useState("crlf");
  const [rawHexIn, setRawHexIn] = useState(false);
  const [httpMethod, setHttpMethod] = useState("GET");
  const [httpPath, setHttpPath] = useState("/");
  const [httpHeaders, setHttpHeaders] = useState("");
  const [httpBody, setHttpBody] = useState("");

  // A `conns --trsf` names the target (none = the server) and maybe the pace;
  // both are set before the panel opens, so its first reading is already
  // aimed. The effect below restarts the poll when either changes.
  useEffect(() => {
    if (!focus.trsf) return;
    setTrsfTarget(focus.runner ? `runner:${focus.runner}` : focus.client ? `client:${focus.client}` : "");
    if (focus.watchMs) setTrsfEvery(focus.watchMs);
    setTrsfOpen(true);
  }, [focus.seq]);

  // Classic graph.js renders into empty ref containers (architecture spec §4.7).
  // Note: graph.js looks up fixed IDs (#conn-topology, #conn-list, #trsf-table)
  // internally in some helpers, so we give the ref divs those exact IDs.
  useEffect(() => {
    if (topoRef.current) {
      try { renderConnTopology(conns, tasks, forwards); } catch (_) { /* noop */ }
    }
    if (listRef.current) {
      try { renderConnList(conns, tasks); } catch (_) { /* noop */ }
    }
  }, [snap && snap.seq]);

  // The sampler keeps the previous reading per target: a new target starts a
  // new series (reset), a new pace is the same series read less or more often.
  const trsfSeries = useRef("");
  useEffect(() => {
    if (!trsfOpen) { trsfSeries.current = ""; return undefined; }
    let cancelled = false;
    let busy = false; // a read slower than the pace must not stack
    const read = async (reset) => {
      if (busy) return;
      busy = true;
      try {
        const req = { reset };
        if (trsfTarget.startsWith("runner:")) req.runner = trsfTarget.slice(7);
        else if (trsfTarget.startsWith("client:")) req.client = trsfTarget.slice(7);
        const rows = await harness.trsfState(req);
        if (cancelled) return;
        setTrsfErr("");
        setTrsfNote(!rows.length ? "見える接続がありません" : reset ? "差分の列は次の読み取りから出ます (2 回分が要るため)" : "");
        if (trsfRef.current) renderTrsfTable(rows);
      } catch (e) {
        if (!cancelled) setTrsfErr(e.message || String(e));
      } finally {
        busy = false;
      }
    };
    const series = trsfTarget || "server";
    read(trsfSeries.current !== series);
    trsfSeries.current = series;
    const id = setInterval(() => read(false), trsfEvery || 1000);
    return () => { cancelled = true; clearInterval(id); };
  }, [trsfOpen, trsfTarget, trsfEvery]);

  const fail = (e) => pushNotice({ level: "error", text: e.message || String(e) });
  const target = rawTarget(rawTask, rawHost, rawPort);

  const sendRawBytes = async () => {
    if (!raw.active) return;
    try {
      await rawSendBytes(raw.active, rawHexIn ? parseRawHexInput(rawInput) : encodeRawTextInput(rawInput, rawNewline));
      setRawInput("");
    } catch (e) { fail(e); }
  };

  const sendRawHTTP = async () => {
    if (!raw.active) return;
    try {
      await rawSendRequest(raw.active, httpRequestSpec({ method: httpMethod, path: httpPath, headers: httpHeaders, body: httpBody }));
    } catch (e) { fail(e); }
  };

  const activePane = raw.panes.find((p) => p.key === raw.active) || null;
  // Only the peers that can answer for their own transport (runners and the
  // cli / tui / webui / agent clients, as peerTargetFor in tui/conns.go), and
  // a target the command line named that this snapshot does not carry yet --
  // dropping it would move the reading back to the server unasked.
  const [trsfKind, trsfCid] = trsfTarget ? [trsfTarget.slice(0, trsfTarget.indexOf(":")), trsfTarget.slice(trsfTarget.indexOf(":") + 1)] : ["", ""];
  const trsfOptions = trsfTargetRows(conns, trsfCid, trsfKind).map((r) => ({
    value: `${r.kind}:${r.cid}`,
    label: `${r.cid} (${r.kind})`,
  }));
  const trsfPresets = [200, 1000, 2000, 5000];

  return html`<div class="data-view">
    <details class="data-section" open>
      <summary class="data-summary">1. 接続トポロジ (${conns.length})</summary>
      <div id="conn-topology" ref=${topoRef} class="data-graph-host"></div>
    </details>

    <details class="data-section" open>
      <summary class="data-summary">2. 接続一覧 (${conns.length})</summary>
      <div id="conn-list" ref=${listRef} class="data-graph-host"></div>
    </details>

    <details class="data-section" open=${trsfOpen} onToggle=${(e) => setTrsfOpen(e.currentTarget.open)}>
      <summary class="data-summary">3. 輻輳モニタ (trsf)</summary>
      <div class="data-bar">
        <select class="kit-select" value=${trsfTarget} onChange=${(e) => setTrsfTarget(e.currentTarget.value)}>
          <option value="">server (既定)</option>
          ${trsfOptions.map((o) => html`<option key=${o.value} value=${o.value}>${o.label}</option>`)}
        </select>
        <select class="kit-select" value=${String(trsfEvery)} onChange=${(e) => setTrsfEvery(Number(e.currentTarget.value))}>
          <option value="200">200ms</option>
          <option value="1000">1s</option>
          <option value="2000">2s</option>
          <option value="5000">5s</option>
          ${trsfPresets.includes(trsfEvery) ? null : html`<option value=${String(trsfEvery)}>${focus.watchMs === trsfEvery && focus.watchLabel ? focus.watchLabel : `${trsfEvery}ms`}</option>`}
        </select>
      </div>
      ${trsfErr ? html`<p class="data-error">${trsfErr}</p>` : null}
      ${trsfNote ? html`<p class="data-muted">${trsfNote}</p>` : null}
      <div class="data-graph-host"><table id="trsf-table" ref=${trsfRef} class="trsf-table"></table></div>
    </details>

    <details class="data-section" open=${focus.section === "forwards" || forwards.length > 0 || execs.length > 0}>
      <summary class="data-summary">4. Forwards (${forwards.length}) / Execs (${execs.length}) / Watchers (${watchers.length})</summary>
      <${Card} title=${`Forwards (${forwards.length})`}>
        ${forwards.length === 0 ? html`<p class="data-muted">なし</p>` : forwards.map((f) => {
          const m = formatForwardSummary(f);
          const t = taps.forwards[String(m.id)];
          return html`<div key=${m.id}>
            <${Row} title=${m.title}
              badges=${[
                html`<${Badge} key="t" tone="neutral">${m.taskShort}<//>`,
                m.place ? html`<${Badge} key="p" tone=${m.place === "host" ? "warn" : "neutral"}>place=${m.place}<//>` : null,
              ].filter(Boolean)}
              meta=${m.meta.map((x, i) => html`<span key=${i}>${x}</span>`)}
              actions=${[
                html`<${Button} key="tap" size="sm" pressed=${!!(t && t.open)} onClick=${() => toggleForwardTap(f)}>Tap<//>`,
                html`<${Button} key="kill" size="sm" variant="danger" needs="KillPortForward"
                  onClick=${() => killRow("Forward 終了", m.confirm, () => harness.forwardKill(m.id))}>Kill<//>`,
              ]} />
            ${t ? html`<${TailPre} text=${t.lines.join("\n")} empty="(通信を待っています)" />` : null}
          </div>`;
        })}
      <//>
      <${Card} title=${`Execs (${execs.length})`}>
        ${execs.length === 0 ? html`<p class="data-muted">なし</p>` : execs.map((e) => {
          const m = formatExecSummary(e);
          const t = taps.execs[String(m.id)];
          const whole = !!openExecs[m.id];
          return html`<div key=${m.id}>
            <${Row} title=${m.title} expanded=${whole} onToggle=${() => setOpenExecs({ ...openExecs, [m.id]: !whole })}
              badges=${[
                html`<${Badge} key="t" tone="neutral">${m.taskShort}<//>`,
                m.place ? html`<${Badge} key="p" tone=${m.place === "host" ? "warn" : "neutral"}>place=${m.place}<//>` : null,
              ].filter(Boolean)}
              meta=${[
                whole ? null : html`<span key="c" class="data-exec-command" title=${m.command}>${m.command}</span>`,
                ...m.meta.map((x, i) => html`<span key=${i}>${x}</span>`),
              ].filter(Boolean)}
              actions=${[
                html`<${Button} key="tap" size="sm" pressed=${!!(t && t.open)} onClick=${() => toggleExecTap(e)}>Tap<//>`,
                html`<${Button} key="kill" size="sm" variant="danger" needs="ExecRunKill"
                  onClick=${() => killRow("Exec 終了", m.confirm, () => harness.execRunKill(m.id))}>Kill<//>`,
              ]}><pre class="data-pre">${m.command}</pre><//>
            ${t ? html`<${TailPre} text=${t.lines.join("\n")} empty="(入出力を待っています)" />` : null}
          </div>`;
        })}
      <//>
      <${Card} title=${`Watchers (${watchers.length})`}>
        ${watchers.length === 0 ? html`<p class="data-muted">なし</p>` : watchers.map((w) => {
          const m = formatWatcherSummary(w);
          return html`<${Row} key=${m.id} title=${m.title}
            badges=${[m.waitsFor ? html`<${Badge} key="w" tone="info">${m.waitsFor}<//>` : null].filter(Boolean)}
            meta=${m.meta.map((x, i) => html`<span key=${i}>${x}</span>`)}
            actions=${[
              html`<${Button} key="kill" size="sm" variant="danger"
                onClick=${() => killRow("Watcher 解除", m.confirm, () => harness.awaitIdleKill(m.id))}>Kill<//>`,
            ]} />`;
        })}
      <//>
    </details>

    <details class="data-section">
      <summary class="data-summary">5. Raw TCP / HTTP クライアント</summary>
      <${Card} title="接続先">
        <div class="data-toolbar">
          <${TaskField} label="Task (実行中・Detached のみ)" tasks=${tasks} filter=${isFileTaskEligible} value=${rawTask} onChange=${setRawTask} />
          <${Field} label="Host">
            <input class="kit-input" value=${rawHost} onInput=${(e) => setRawHost(e.currentTarget.value)} />
          <//>
          <${Field} label="Port">
            <input class="kit-input" value=${rawPort} onInput=${(e) => setRawPort(e.currentTarget.value)} />
          <//>
        </div>
        <label class="data-check"><input type="checkbox" checked=${rawOnHost}
          onChange=${(e) => setRawOnHost(e.currentTarget.checked)} /> runner のホストから接続 (forward_local_host; 既定は task の環境 = forward_local)</label>
        <div class="data-bar">
          <${Button} size="sm" variant="primary" needs="OpenPortForward" disabled=${!target} onClick=${() => rawConnect({ ...target, onHost: rawOnHost })}>Connect<//>
          <input class="kit-input data-grow" value=${rawPagePath} placeholder="/path" onInput=${(e) => setRawPagePath(e.currentTarget.value)} />
          <${Button} size="sm" needs="OpenPortForward" disabled=${!target} onClick=${() => openPreviewOverlay({
            http: { taskId: rawTask, host: target.host, port: target.port, path: pagePath(rawPagePath), onHost: rawOnHost },
          })}>ページをプレビュー<//>
        </div>
        ${raw.panes.length ? html`<div class="data-bar">
          ${raw.panes.map((p) => html`<${Button} key=${p.key} size="sm" pressed=${p.key === raw.active} title=${p.note} onClick=${() => rawSelect(p.key)}>
            ${p.label}${p.open ? "" : " (closed)"}
          <//>`)}
          ${activePane && activePane.open ? html`<${Button} size="sm" variant="danger" onClick=${() => rawClose(activePane.key).catch(fail)}>切断<//>` : null}
          ${activePane ? html`<${Button} size="sm" title="接続中なら取りやめる。受信した内容も消える" onClick=${() => rawDrop(activePane.key)}>✕ 閉じる<//>` : null}
        </div>` : null}
        ${activePane ? html`<div>
          <div class="data-bar">
            <${Button} size="sm" pressed=${rawView === "text"} onClick=${() => setRawView("text")}>text<//>
            <${Button} size="sm" pressed=${rawView === "hex"} onClick=${() => setRawView("hex")}>hex<//>
            <${Button} size="sm" pressed=${rawMode === "bytes"} onClick=${() => setRawMode("bytes")}>bytes<//>
            <${Button} size="sm" pressed=${rawMode === "http"} onClick=${() => setRawMode("http")}>HTTP<//>
          </div>
          <p class="data-muted">${rawCounters(activePane)}</p>
          <${TailPre} key=${activePane.key} text=${formatRawPane(activePane, rawView === "hex")} empty="(no data)" />
          ${rawMode === "bytes" ? html`<div class="data-bar">
            <input class="kit-input data-grow" value=${rawInput} placeholder="送信データ"
              onInput=${(e) => setRawInput(e.currentTarget.value)}
              onKeyDown=${(e) => { if (isKey(e)) sendRawBytes(); }} />
            <select class="kit-select" value=${rawNewline} onChange=${(e) => setRawNewline(e.currentTarget.value)}>
              <option value="crlf">CRLF</option>
              <option value="lf">LF</option>
              <option value="none">なし</option>
            </select>
            <label class="data-check"><input type="checkbox" checked=${rawHexIn} onChange=${(e) => setRawHexIn(e.currentTarget.checked)} /> hex</label>
            <${Button} size="sm" variant="primary" disabled=${!activePane.open} onClick=${sendRawBytes}>Send<//>
          </div>` : html`<div class="data-editor">
            <div class="data-bar">
              <select class="kit-select" value=${httpMethod} onChange=${(e) => setHttpMethod(e.currentTarget.value)}>
                ${HTTP_METHODS.map((m) => html`<option key=${m} value=${m}>${m}</option>`)}
              </select>
              <input class="kit-input data-grow" value=${httpPath} onInput=${(e) => setHttpPath(e.currentTarget.value)} />
            </div>
            <textarea class="kit-textarea" rows="3" placeholder="Headers (1 行に 1 つ、Key: Value)" value=${httpHeaders} onInput=${(e) => setHttpHeaders(e.currentTarget.value)} />
            <textarea class="kit-textarea" rows="2" placeholder="Body" value=${httpBody} onInput=${(e) => setHttpBody(e.currentTarget.value)} />
            <${Button} size="sm" variant="primary" disabled=${!activePane.open} onClick=${sendRawHTTP}>Send request<//>
          </div>`}
        </div>` : null}
      <//>
    </details>
  </div>`;
}
