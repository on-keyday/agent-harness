// NoticeHost draws the notices (kit/notice.js). The shell draws one.
// A notice with onClick has its text as a button (tap = onClick + dismiss);
// the ✕ is a separate button, so dismissing never triggers onClick.
import { useEffect, useState } from "preact/hooks";
import { html } from "./html.js";
import { getNotices, subscribeNotices, dismissNotice, activateNotice } from "./notice.js";

export function NoticeHost() {
  const [list, setList] = useState(getNotices());
  useEffect(() => subscribeNotices(setList), []);
  if (!list.length) return null;
  return html`<div class="kit-notices" aria-live="polite">
    ${list.map((n) => {
      const body = html`${n.title ? html`<strong>${n.title}</strong>` : null}<span>${n.text}</span>`;
      return html`<div key=${n.id} class=${`kit-notice kit-tone-${n.level === "error" ? "danger" : n.level === "warn" ? "warn" : "info"}`}>
        ${n.onClick
          ? html`<button type="button" class="kit-notice-text kit-notice-action" onClick=${() => activateNotice(n.id)}>${body}</button>`
          : html`<div class="kit-notice-text">${body}</div>`}
        <button type="button" class="kit-btn kit-btn-ghost kit-btn-sm" title="閉じる" onClick=${() => dismissNotice(n.id)}>✕</button>
      </div>`;
    })}
  </div>`;
}
