// Row: one record of a list (architecture spec §5, D9).
//
// The body (children) is drawn ONLY while expanded — collapsing does not rely
// on [hidden], which a class's display rule overrode on the old page
// (.task-sheet{display:flex}, style.css:354): the task sheets never hid.
// expanded is the parent's state, kept per id, so it survives a poll.
// meta is a list of vnodes, not one joined string.
import { html } from "./html.js";

export function Row({ title, badges, meta, expanded, onToggle, onOpen, actions, children, class: extra }) {
  const press = onOpen || onToggle;
  const head = html`<span class="kit-row-title">${title}</span>
    ${badges && badges.length ? html`<span class="kit-row-badges">${badges}</span>` : null}
    ${meta && meta.length ? html`<span class="kit-row-meta">${meta}</span>` : null}`;
  return html`<div class=${`kit-row${expanded ? " kit-row-expanded" : ""}${extra ? ` ${extra}` : ""}`}>
    <div class="kit-row-line">
      ${press
        ? html`<button type="button" class="kit-row-main" aria-expanded=${onToggle ? String(!!expanded) : undefined} onClick=${press}>${head}</button>`
        : html`<div class="kit-row-main">${head}</div>`}
      ${actions && actions.length ? html`<div class="kit-row-actions">${actions}</div>` : null}
    </div>
    ${expanded && children ? html`<div class="kit-row-body">${children}</div>` : null}
  </div>`;
}
