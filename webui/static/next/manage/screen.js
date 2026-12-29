// The common shape of the manage screens (IA §6.2, M1): a list screen with
// ＋ 新規 on top, a detail screen (back, heading, body, actions wrapping under
// the body). On a wide screen the two sit side by side (IA §9); on a phone the
// detail replaces the list. The detail is the route's param, so the browser's
// back returns to the list.
import { useEffect, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button, RefreshButton } from "../kit/button.js";
import { NARROW_QUERY } from "../kernel/views.js";
import { onHook } from "../kernel/hooks.js";
import { invoke } from "../kernel/intents.js";
import { useStore } from "../kernel/use_store.js";

export function useNarrow() {
  const mq = globalThis.matchMedia ? matchMedia(NARROW_QUERY) : null;
  const [narrow, setNarrow] = useState(mq ? mq.matches : false);
  useEffect(() => {
    if (!mq) return undefined;
    const on = () => setNarrow(mq.matches);
    mq.addEventListener("change", on);
    return () => mq.removeEventListener("change", on);
  }, []);
  return narrow;
}

// useTaskLines(fn): fn(line) for every task event line while mounted.
export function useTaskLines(fn) {
  useEffect(() => onHook("harness_onTaskEvent", (json) => {
    let line = "";
    try { line = JSON.parse(json).line || ""; } catch (_) { return; }
    fn(line);
  }), []);
}

// useLoad(load, deps): {data, error, loading, reload}, where only the newest
// of overlapping loads lands (the old page's latestLoad).
// A load waits for the connection: a screen opened by URL mounts before the
// bridge is up, and its first RPC would fail "not connected" for good.
export function useLoad(load, deps) {
  const [st, setSt] = useState({ data: null, error: "", loading: true });
  const [gen, setGen] = useState(0);
  const up = useStore((s) => s.conn.phase === "connected");
  useEffect(() => {
    if (!up) return undefined;
    let live = true;
    setSt((s) => ({ ...s, loading: true }));
    Promise.resolve().then(load).then(
      (data) => { if (live) setSt({ data, error: "", loading: false }); },
      (e) => { if (live) setSt({ data: null, error: String((e && e.message) || e), loading: false }); },
    );
    return () => { live = false; };
  }, [...deps, gen, up]);
  return { ...st, reload: () => setGen((g) => g + 1) };
}

// MasterDetail: list beside detail on a wide screen; one of them on a phone.
export function MasterDetail({ view, detailId, list, detail }) {
  const narrow = useNarrow();
  return html`<div class=${`manage-screen manage-md${detailId && !narrow ? " manage-md-two" : ""}`}>
    ${!detailId || !narrow ? html`<div class="manage-md-list">${list}</div>` : null}
    ${detailId ? html`<div class="manage-md-detail">
      <div class="manage-row-inline">
        <${Button} size="sm" onClick=${() => invoke("navigate", view, "")}>← 一覧<//>
      </div>
      ${detail}
    </div>` : null}
  </div>`;
}

// ListHead: the list screen's top line — the count, ＋ 新規, ↻.
export function ListHead({ title, count, onNew, newLabel = "＋ 新規", newNeeds, onReload }) {
  return html`<div class="manage-listhead">
    <span class="manage-label">${title}${count === undefined ? "" : ` (${count})`}</span>
    <span class="manage-actions">
      ${onNew ? html`<${Button} variant="primary" needs=${newNeeds} onClick=${onNew}>${newLabel}<//>` : null}
      ${onReload ? html`<${RefreshButton} size="md" onRefresh=${onReload} />` : null}
    </span>
  </div>`;
}

export function Loading({ st }) {
  if (st.error) return html`<p class="manage-warn" role="alert">${st.error}</p>`;
  if (st.loading && !st.data) return html`<p class="manage-note">読み込み中…</p>`;
  return null;
}
