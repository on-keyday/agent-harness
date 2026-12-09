// Spike: the task list as Preact components over the existing wasm bridge.
import { h, render } from "preact";
import { useEffect, useState } from "preact/hooks";
import htm from "htm";
import { bootHarness } from "./boot.js";
import { taskRowsModel } from "./task_rows.js";

const html = htm.bind(h);
const POLL_MS = 5000;

// Milliseconds since navigation start, read by the Playwright measurement.
const timings = (window.__nextTimings = {});
const mark = (k) => { if (timings[k] === undefined) timings[k] = Math.round(performance.now()); };

function TaskRow({ row }) {
  return html`<li class="row" data-id=${row.id}>
    <code class="id">${row.idShort}</code>
    <span class=${"status s-" + row.status.toLowerCase()}>${row.status}</span>
    <span class="agent">${row.agent}</span>
  </li>`;
}

function TaskList({ model }) {
  return html`<section>
    <h2>Tasks <span class="count">${model.count}</span></h2>
    ${model.count === 0
      ? html`<p class="empty">no tasks</p>`
      : html`<ul class="tasks">${model.rows.map((r) => html`<${TaskRow} key=${r.id} row=${r} />`)}</ul>`}
  </section>`;
}

function App() {
  const [conn, setConn] = useState({ phase: "loading wasm" });
  const [harness, setHarness] = useState(null);
  const [snap, setSnap] = useState(null);
  const [err, setErr] = useState("");

  useEffect(() => {
    mark("firstRender");
    bootHarness((s) => {
      if (s.phase === "connected") mark("connected");
      setConn(s);
    }).then((hs) => { mark("wasmReady"); setHarness(hs); }, (e) => setErr(String(e.message || e)));
  }, []);

  const up = conn.phase === "connected";
  useEffect(() => {
    if (!harness || !up) return undefined;
    let stop = false;
    const tick = async () => {
      try {
        const s = await harness.snapshot({});
        if (stop) return;
        setSnap(s);
        setErr("");
      } catch (e) {
        if (!stop) setErr(String(e.message || e));
      }
    };
    tick();
    const id = setInterval(tick, POLL_MS);
    return () => { stop = true; clearInterval(id); };
  }, [harness, up]);

  useEffect(() => { if (snap) mark("firstTasks"); }, [snap]);

  return html`<header>
      <h1>harness · next</h1>
      <span class=${"conn " + (up ? "up" : "down")}>${conn.phase}${conn.error ? `: ${conn.error}` : ""}</span>
    </header>
    ${err && html`<p class="err">${err}</p>`}
    ${snap ? html`<${TaskList} model=${taskRowsModel(snap)} />` : html`<p class="empty">waiting for the first snapshot…</p>`}`;
}

render(html`<${App} />`, document.getElementById("root"));
