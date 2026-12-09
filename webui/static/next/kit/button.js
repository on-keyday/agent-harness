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
import { useState } from "preact/hooks";
import { html } from "./html.js";

export const VARIANTS = ["default", "primary", "danger", "ghost"];
export const SIZES = ["md", "sm"];

export function Button({ variant = "default", size = "md", onClick, disabled = false, title, busyLabel, pressed, children, class: extra }) {
  const [busy, setBusy] = useState(false);
  const click = async (ev) => {
    if (!onClick || busy) return;
    const r = onClick(ev);
    if (r && typeof r.then === "function") {
      setBusy(true);
      try { await r; } catch (e) { console.error("button", e); } finally { setBusy(false); }
    }
  };
  const cls = `kit-btn kit-btn-${variant} kit-btn-${size}${extra ? ` ${extra}` : ""}`;
  return html`<button type="button" class=${cls} disabled=${disabled} title=${title}
    aria-pressed=${pressed === undefined ? undefined : String(!!pressed)}
    aria-disabled=${busy ? "true" : undefined}
    aria-busy=${busy ? "true" : undefined} onClick=${click}>${busy && busyLabel ? busyLabel : children}</button>`;
}
