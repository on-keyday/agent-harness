// Button (architecture spec §5).
//
// type="button" always: a button inside a form never submits it by accident.
// An onClick that returns a Promise makes the button busy until it settles: a
// second tap does nothing, so a slow request cannot be sent twice. Busy is
// aria-disabled + aria-busy, NOT the disabled attribute: a disabled button
// drops focus to <body>, so a dialog the click opened (askConfirm returns a
// Promise) recorded <body> as where focus goes back, and closing it left focus
// nowhere (measured at 390px, architecture spec §17 A24). On a narrow screen
// the button is at least 44px tall (kit.css).
//
// needs names the act the button sends (kit/refused.js). While the caller is
// sure to be refused it, the button is dimmed and a press says why instead of
// sending: aria-disabled and not disabled, because a phone shows no title and a
// disabled button takes no press.
import { useEffect, useState } from "preact/hooks";
import { html } from "./html.js";
import { pushNotice } from "./notice.js";
import { refusalOf, subscribeRefused } from "./refused.js";
import { refreshLabel, REFRESH_MIN_BUSY_MS, REFRESH_DONE_SHOW_MS } from "./refresh_label.js";

export const VARIANTS = ["default", "primary", "danger", "ghost"];
export const SIZES = ["md", "sm"];

// useRefusal is refusalOf(act), kept current with the snapshots.
export function useRefusal(act) {
  const [text, setText] = useState(() => refusalOf(act));
  useEffect(() => {
    const read = () => setText(refusalOf(act));
    read();
    return subscribeRefused(read);
  }, [act]);
  return text;
}

export function Button({ variant = "default", size = "md", onClick, disabled = false, title, busyLabel, pressed, needs, children, class: extra }) {
  const refusal = useRefusal(needs);
  const [busy, setBusy] = useState(false);
  const click = async (ev) => {
    if (refusal) { pushNotice({ level: "warn", text: refusal }); return; }
    if (!onClick || busy) return;
    const r = onClick(ev);
    if (r && typeof r.then === "function") {
      setBusy(true);
      try { await r; } catch (e) { console.error("button", e); } finally { setBusy(false); }
    }
  };
  const cls = `kit-btn kit-btn-${variant} kit-btn-${size}${refusal ? " kit-btn-refused" : ""}${extra ? ` ${extra}` : ""}`;
  return html`<button type="button" class=${cls} disabled=${disabled} title=${refusal || title}
    aria-pressed=${pressed === undefined ? undefined : String(!!pressed)}
    aria-disabled=${busy || refusal ? "true" : undefined}
    aria-busy=${busy ? "true" : undefined} onClick=${click}>${busy && busyLabel ? busyLabel : children}</button>`;
}

// RefreshButton: a reload that says it ran. Its data arrives over the page's
// one WebSocket, so the browser's Network panel shows nothing, and a reply that
// matches the list on screen changes nothing either. The button therefore
// shows 更新中… while the request is out (at least REFRESH_MIN_BUSY_MS, so a
// fast reply is still seen) and then ✓ with the time it finished.
export function RefreshButton({ onRefresh, disabled = false, size = "sm", title = "最新の内容を読み直す" }) {
  const [st, setSt] = useState({ phase: "idle", at: 0 });
  const run = async () => {
    if (st.phase === "busy") return;
    setSt({ phase: "busy", at: 0 });
    const t0 = Date.now();
    try { await onRefresh(); } catch (e) { console.error("refresh", e); }
    const wait = REFRESH_MIN_BUSY_MS - (Date.now() - t0);
    if (wait > 0) await new Promise((r) => setTimeout(r, wait));
    const at = Date.now();
    setSt({ phase: "done", at });
    setTimeout(() => setSt((s) => (s.at === at ? { phase: "idle", at: 0 } : s)), REFRESH_DONE_SHOW_MS);
  };
  return html`<button type="button" class=${`kit-btn kit-btn-default kit-btn-${size}`} disabled=${disabled} title=${title}
    aria-disabled=${st.phase === "busy" ? "true" : undefined} aria-busy=${st.phase === "busy" ? "true" : undefined}
    aria-live="polite" onClick=${run}>${refreshLabel(st.phase, st.at)}</button>`;
}
