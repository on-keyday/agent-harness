// Badge (architecture spec §5). The tone picks a colour role from tokens.css;
// a task status name picks that status's colour (taskStatusColor on the old
// page, main.js:8489-8498).
import { html } from "./html.js";
import { badgeTone } from "./tone.js";

export function Badge({ tone = "neutral", title, children }) {
  return html`<span class=${`kit-badge kit-tone-${badgeTone(tone)}`} title=${title}>${children}</span>`;
}
