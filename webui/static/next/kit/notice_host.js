// NoticeHost draws the notices (kit/notice.js). The shell draws one.
import { useEffect, useState } from "preact/hooks";
import { html } from "./html.js";
import { getNotices, subscribeNotices, dismissNotice } from "./notice.js";

export function NoticeHost() {
  const [list, setList] = useState(getNotices());
  useEffect(() => subscribeNotices(setList), []);
  if (!list.length) return null;
  return html`<div class="kit-notices" aria-live="polite">
    ${list.map((n) => html`<div key=${n.id} class=${`kit-notice kit-tone-${n.level === "error" ? "danger" : n.level === "warn" ? "warn" : "info"}`}>
      <div class="kit-notice-text">
        ${n.title ? html`<strong>${n.title}</strong>` : null}
        <span>${n.text}</span>
      </div>
      <button type="button" class="kit-btn kit-btn-ghost kit-btn-sm" title="閉じる" onClick=${() => dismissNotice(n.id)}>✕</button>
    </div>`)}
  </div>`;
}
