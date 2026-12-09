// Card: a bordered block of several parts (architecture spec §5).
// accent marks the left edge: "info" | "warn" | "error" | "ok".
import { html } from "./html.js";

export const ACCENTS = ["info", "warn", "error", "ok"];

export function Card({ title, badges, accent, actions, children, class: extra }) {
  const cls = `kit-card${accent ? ` kit-accent-${accent}` : ""}${extra ? ` ${extra}` : ""}`;
  return html`<section class=${cls}>
    ${title || (badges && badges.length) ? html`<header class="kit-card-head">
      ${title ? html`<h3 class="kit-card-title">${title}</h3>` : null}
      ${badges && badges.length ? html`<span class="kit-row-badges">${badges}</span>` : null}
    </header>` : null}
    <div class="kit-card-body">${children}</div>
    ${actions && actions.length ? html`<footer class="kit-card-foot">${actions}</footer>` : null}
  </section>`;
}
