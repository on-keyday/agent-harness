// The htm tag bound to Preact's h: html`<div>…</div>` builds a vnode. Every
// view in next/ writes markup this way; nothing builds DOM by hand.
import { h, Fragment } from "preact";
import htm from "htm";

export const html = htm.bind(h);
export { h, Fragment };
