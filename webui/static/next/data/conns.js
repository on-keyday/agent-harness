// Conns view (data unit: D-020..D-026; IA §8.6: 5 collapsible sections).
// Uses classic graph.js renderConnTopology / renderConnList / renderTrsfTable
// inside dedicated empty Preact ref containers (architecture spec §4.7).
import { useEffect, useRef, useState } from "preact/hooks";
import { isKey } from "../kit/keys.js";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Row } from "../kit/row.js";
import { Card } from "../kit/card.js";
import { Badge } from "../kit/badge.js";
import { Field } from "../kit/field.js";
import { askConfirm } from "../kit/dialog.js";
import { pushNotice } from "../kit/notice.js";
import { useStore, useSlice } from "../kernel/use_store.js";
import { invoke } from "../kernel/intents.js";
import { claimKeyed } from "../kernel/hooks.js";
import {
  renderConnTopology, renderConnList, renderTrsfTable, trsfTargetRows,
} from "../kernel/classic.js";
import { harness } from "./bridge.js";
import { connsFocus, tapState } from "./slices.js";
import { toggleForwardTap, toggleExecTap } from "./taps.js";
import {
  formatForwardSummary, formatExecSummary, formatWatcherSummary,
  parseRawHexInput, encodeRawTextInput, formatRawChunks, parseHttpHeaders,
} from "./conns_model.js";
import { openPreviewOverlay } from "./preview.js";

let nextRawSeq = 1;

export function ConnsView() {
  const snap = useStore((s) => s.snap);
  const focus = useSlice(connsFocus);
  const taps = useSlice(tapState);
  const conns = (snap && snap.conns) || [];
  const tasks = (snap && snap.tasks) || [];
  const forwards = (snap && snap.forwards) || [];
  const execs = (snap && snap.execs) || [];
  const watchers = (snap && snap.watchers) || [];

  const topoRef = useRef(null);
  const listRef = useRef(null);
  const trsfRef = useRef(null);

  const [trsfOpen, setTrsfOpen] = useState(false);
  const [trsfTarget, setTrsfTarget] = useState(""); // "runner:<id>" | "client:<cid>" | ""
  const [trsfEvery, setTrsfEvery] = useState(1000);
  const [trsfErr, setTrsfErr] = useState("");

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
  const [rawNewline, setRawNewline] = useState("lf");
  const [rawHexIn, setRawHexIn] = useState(false);
  const [httpMethod, setHttpMethod] = useState("GET");
  const [httpPath, setHttpPath] = useState("/");
  const [httpHeaders, setHttpHeaders] = useState("");
  const [httpBody, setHttpBody] = useState("");
  const [rawPanes, setRawPanes] = useState([]); // [{ key, label, open, chunks }]
  const [rawActive, setRawActive] = useState("");
  const rawUnhooks = useRef(new Map());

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

  // Trsf stateful sampler polling (reset: true on open / target change).
  useEffect(() => {
    if (!trsfOpen) return undefined;
    let cancelled = false;
    const read = async (reset) => {
      try {
        const req = { reset };
        if (trsfTarget.startsWith("runner:")) req.runner = trsfTarget.slice(7);
        else if (trsfTarget.startsWith("client:")) req.client = trsfTarget.slice(7);
        const rows = await harness.trsfState(req);
        if (!cancelled && trsfRef.current) {
          setTrsfErr("");
          renderTrsfTable(rows);
        }
      } catch (e) {
        if (!cancelled) setTrsfErr(e.message || String(e));
      }
    };
    read(true);
    const id = setInterval(() => read(false), trsfEvery || 1000);
    return () => { cancelled = true; clearInterval(id); };
  }, [trsfOpen, trsfTarget, trsfEvery]);

  useEffect(() => () => {
    for (const un of rawUnhooks.current.values()) un();
    rawUnhooks.current.clear();
  }, []);

  const connectRaw = async () => {
    const portNum = Number(rawPort);
    if (!rawTask || !portNum) { pushNotice({ level: "warn", text: "task と port を指定してください" }); return; }
    const key = `raw:${nextRawSeq++}`;
    const u1 = claimKeyed("harness_rawData", key, (_k, arr) => {
      const u8 = new Uint8Array(arr || 0);
      setRawPanes((ps) => ps.map((p) => (p.key === key ? { ...p, chunks: [...p.chunks, u8] } : p)));
    });
    const u2 = claimKeyed("harness_rawClosed", key, (_k, reason) => {
      setRawPanes((ps) => ps.map((p) => (p.key === key ? { ...p, open: false, closedReason: reason || "closed" } : p)));
    });
    rawUnhooks.current.set(key, () => { u1(); u2(); });
    try {
      await harness.rawOpen(key, rawTask, rawHost || "127.0.0.1", portNum, rawOnHost);
      setRawPanes((ps) => [...ps, { key, label: `${rawTask.slice(0, 8)} ${rawHost}:${portNum}${rawOnHost ? " (host)" : ""}`, open: true, chunks: [] }]);
      setRawActive(key);
    } catch (e) {
      u1(); u2(); rawUnhooks.current.delete(key);
      pushNotice({ level: "error", text: `Raw 接続失敗: ${e.message || e}` });
    }
  };

  const closeRaw = async (key) => {
    try { await harness.rawClose(key); } catch (_) { /* ignore */ }
    const un = rawUnhooks.current.get(key);
    if (un) { un(); rawUnhooks.current.delete(key); }
    setRawPanes((ps) => ps.filter((p) => p.key !== key));
    if (rawActive === key) setRawActive("");
  };

  const sendRawBytes = async () => {
    if (!rawActive) return;
    try {
      const bytes = rawHexIn ? parseRawHexInput(rawInput) : encodeRawTextInput(rawInput, rawNewline);
      await harness.rawSend(rawActive, bytes);
      setRawInput("");
    } catch (e) {
      pushNotice({ level: "error", text: e.message || String(e) });
    }
  };

  const sendRawHTTP = async () => {
    if (!rawActive) return;
    try {
      await harness.rawSendHTTP(rawActive, {
        method: httpMethod,
        path: httpPath || "/",
        headers: parseHttpHeaders(httpHeaders),
        body: new TextEncoder().encode(httpBody),
      });
    } catch (e) {
      pushNotice({ level: "error", text: e.message || String(e) });
    }
  };

  const activePane = rawPanes.find((p) => p.key === rawActive) || null;
  // Only the peers that can answer for their own transport (runners and the
  // cli / tui / webui / agent clients, as peerTargetFor in tui/conns.go), and
  // a target the command line named that this snapshot does not carry yet --
  // dropping it would move the reading back to the server unasked.
  const [trsfKind, trsfCid] = trsfTarget ? [trsfTarget.slice(0, trsfTarget.indexOf(":")), trsfTarget.slice(trsfTarget.indexOf(":") + 1)] : ["", ""];
  const trsfOptions = trsfTargetRows(conns, trsfCid, trsfKind).map((r) => ({
    value: `${r.kind}:${r.cid}`,
    label: `${r.cid} (${r.kind})`,
  }));
  const trsfPresets = [1000, 2000, 5000];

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
          <option value="1000">1s</option>
          <option value="2000">2s</option>
          <option value="5000">5s</option>
          ${trsfPresets.includes(trsfEvery) ? null : html`<option value=${String(trsfEvery)}>${focus.watchMs === trsfEvery && focus.watchLabel ? focus.watchLabel : `${trsfEvery}ms`}</option>`}
        </select>
      </div>
      ${trsfErr ? html`<p class="data-error">${trsfErr}</p>` : null}
      <div id="trsf-table" ref=${trsfRef} class="data-graph-host"></div>
    </details>

    <details class="data-section" open=${focus.section === "forwards" || forwards.length > 0 || execs.length > 0}>
      <summary class="data-summary">4. Forwards (${forwards.length}) / Execs (${execs.length}) / Watchers (${watchers.length})</summary>
      <${Card} title=${`Forwards (${forwards.length})`}>
        ${forwards.length === 0 ? html`<p class="data-muted">なし</p>` : forwards.map((f) => {
          const m = formatForwardSummary(f);
          const t = taps.forwards[String(m.id)];
          return html`<div key=${m.id}>
            <${Row} title=${m.title}
              badges=${m.place ? [html`<${Badge} key="p" tone=${m.place === "host" ? "warn" : "neutral"}>place=${m.place}<//>`] : []}
              meta=${m.meta.map((x, i) => html`<span key=${i}>${x}</span>`)}
              actions=${[
                html`<${Button} key="tap" size="sm" pressed=${!!(t && t.open)} onClick=${() => toggleForwardTap(f)}>Tap<//>`,
                html`<${Button} key="kill" size="sm" variant="danger" onClick=${async () => {
                  const ok = await askConfirm({ title: "Forward 終了", message: `Forward #${m.id} を終了しますか?`, danger: true, confirmLabel: "Kill" });
                  if (!ok) return;
                  await harness.forwardKill(m.id);
                  await invoke("refreshSnapshot");
                }}>Kill<//>`,
              ]} />
            ${t && t.lines && t.lines.length ? html`<pre class="data-pre">${t.lines.join("\n")}</pre>` : null}
          </div>`;
        })}
      <//>
      <${Card} title=${`Execs (${execs.length})`}>
        ${execs.length === 0 ? html`<p class="data-muted">なし</p>` : execs.map((e) => {
          const m = formatExecSummary(e);
          const t = taps.execs[String(m.id)];
          return html`<div key=${m.id}>
            <${Row} title=${m.title}
              badges=${[
                m.taskShort ? html`<${Badge} key="t" tone="neutral">${m.taskShort}<//>` : null,
                m.place ? html`<${Badge} key="p" tone=${m.place === "host" ? "warn" : "neutral"}>place=${m.place}<//>` : null,
              ].filter(Boolean)}
              actions=${[
                html`<${Button} key="tap" size="sm" pressed=${!!(t && t.open)} onClick=${() => toggleExecTap(e)}>Tap<//>`,
                html`<${Button} key="kill" size="sm" variant="danger" onClick=${async () => {
                  const ok = await askConfirm({ title: "Exec 終了", message: `Exec #${m.id} を終了しますか?`, danger: true, confirmLabel: "Kill" });
                  if (!ok) return;
                  await harness.execRunKill(m.id);
                  await invoke("refreshSnapshot");
                }}>Kill<//>`,
              ]} />
            ${t && t.lines && t.lines.length ? html`<pre class="data-pre">${t.lines.join("\n")}</pre>` : null}
          </div>`;
        })}
      <//>
      <${Card} title=${`Watchers (${watchers.length})`}>
        ${watchers.length === 0 ? html`<p class="data-muted">なし</p>` : watchers.map((w) => {
          const m = formatWatcherSummary(w);
          return html`<${Row} key=${m.id} title=${m.title}
            badges=${[m.waitsFor ? html`<${Badge} key="w" tone="info">${m.waitsFor}<//>` : null].filter(Boolean)}
            actions=${[
              html`<${Button} key="kill" size="sm" variant="danger" onClick=${async () => {
                const ok = await askConfirm({ title: "Watcher 解除", message: `Watcher #${m.id} を解除しますか?`, danger: true, confirmLabel: "Kill" });
                if (!ok) return;
                await harness.awaitIdleKill(m.id);
                await invoke("refreshSnapshot");
              }}>Kill<//>`,
            ]} />`;
        })}
      <//>
    </details>

    <details class="data-section">
      <summary class="data-summary">5. Raw TCP / HTTP クライアント</summary>
      <${Card} title="接続先">
        <div class="data-toolbar">
          <${Field} label="Task">
            <select class="kit-select" value=${rawTask} onChange=${(e) => setRawTask(e.currentTarget.value)}>
              <option value="">(task を選択)</option>
              ${tasks.map((t) => html`<option key=${t.id} value=${t.id}>${String(t.id).slice(0, 8)} [${t.status}]</option>`)}
            </select>
          <//>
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
          <${Button} size="sm" variant="primary" disabled=${!rawTask} onClick=${connectRaw}>Connect<//>
          <input class="kit-input data-grow" value=${rawPagePath} placeholder="/path" onInput=${(e) => setRawPagePath(e.currentTarget.value)} />
          <${Button} size="sm" disabled=${!rawTask || !Number(rawPort)} onClick=${() => openPreviewOverlay({
            http: { taskId: rawTask, host: rawHost || "127.0.0.1", port: Number(rawPort), path: rawPagePath || "/", onHost: rawOnHost },
            title: `${rawHost}:${rawPort}${rawPagePath || "/"}`,
          })}>ページをプレビュー<//>
        </div>
        ${rawPanes.length ? html`<div class="data-bar">
          ${rawPanes.map((p) => html`<${Button} key=${p.key} size="sm" pressed=${p.key === rawActive} onClick=${() => setRawActive(p.key)}>
            ${p.label}${p.open ? "" : " (closed)"}
          <//>`)}
          ${activePane ? html`<${Button} size="sm" variant="danger" onClick=${() => closeRaw(activePane.key)}>Close<//>` : null}
        </div>` : null}
        ${activePane ? html`<div>
          <div class="data-bar">
            <${Button} size="sm" pressed=${rawView === "text"} onClick=${() => setRawView("text")}>text<//>
            <${Button} size="sm" pressed=${rawView === "hex"} onClick=${() => setRawView("hex")}>hex<//>
            <${Button} size="sm" pressed=${rawMode === "bytes"} onClick=${() => setRawMode("bytes")}>bytes<//>
            <${Button} size="sm" pressed=${rawMode === "http"} onClick=${() => setRawMode("http")}>HTTP<//>
          </div>
          <pre class="data-pre">${formatRawChunks(activePane.chunks, rawView === "hex") || "(no data)"}</pre>
          ${rawMode === "bytes" ? html`<div class="data-bar">
            <input class="kit-input data-grow" value=${rawInput} placeholder="送信データ"
              onInput=${(e) => setRawInput(e.currentTarget.value)}
              onKeyDown=${(e) => { if (isKey(e)) sendRawBytes(); }} />
            <select class="kit-select" value=${rawNewline} onChange=${(e) => setRawNewline(e.currentTarget.value)}>
              <option value="lf">LF</option>
              <option value="crlf">CRLF</option>
              <option value="none">なし</option>
            </select>
            <label class="data-check"><input type="checkbox" checked=${rawHexIn} onChange=${(e) => setRawHexIn(e.currentTarget.checked)} /> hex</label>
            <${Button} size="sm" variant="primary" disabled=${!activePane.open} onClick=${sendRawBytes}>Send<//>
          </div>` : html`<div class="data-editor">
            <div class="data-bar">
              <select class="kit-select" value=${httpMethod} onChange=${(e) => setHttpMethod(e.currentTarget.value)}>
                <option value="GET">GET</option>
                <option value="POST">POST</option>
                <option value="PUT">PUT</option>
                <option value="DELETE">DELETE</option>
              </select>
              <input class="kit-input data-grow" value=${httpPath} onInput=${(e) => setHttpPath(e.currentTarget.value)} />
            </div>
            <textarea class="kit-textarea" rows="2" placeholder="Headers (Key: Value)" value=${httpHeaders} onInput=${(e) => setHttpHeaders(e.currentTarget.value)} />
            <textarea class="kit-textarea" rows="2" placeholder="Body" value=${httpBody} onInput=${(e) => setHttpBody(e.currentTarget.value)} />
            <${Button} size="sm" variant="primary" disabled=${!activePane.open} onClick=${sendRawHTTP}>Send request<//>
          </div>`}
        </div>` : null}
      <//>
    </details>
  </div>`;
}
