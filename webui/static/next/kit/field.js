// Field: a label over one control (architecture spec §5). Not in the older
// primitives design; added because textarea colours came in five variants,
// three of them white (visual audit, inconsistency 7), and a <select>'s
// longest option once widened the whole page on a phone (fixed by
// `input, select { max-width:100% }`, 0b7244ab). kit.css styles input /
// select / textarea once, for every field.
import { html } from "./html.js";

export function Field({ label, hint, error, children }) {
  return html`<label class="kit-field">
    <span class="kit-field-label">${label}</span>
    ${children}
    ${hint ? html`<span class="kit-field-hint">${hint}</span>` : null}
    ${error ? html`<span class="kit-field-error">${error}</span>` : null}
  </label>`;
}
