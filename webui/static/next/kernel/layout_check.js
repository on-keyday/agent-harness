// The layout check of architecture spec §11.3 (5) and IA §12-5, as one
// function evaluated in the page. How it is run (by an agent with Playwright
// MCP, a script, CI) is architecture USER decision U6; the judgement is this
// file either way.
//
// layoutReport(doc, win) answers { violations, small }.
//
// violations ([] when there are none):
//   page-overflow   the document is wider than the viewport
//   dialog-overflow an open <dialog> is wider than itself
//   button-outside  a visible button is past the right edge or the left edge
//   button-short    on a narrow screen (NARROW_QUERY), a visible button under
//                   44px tall, the terminal's touch keys excepted — IA §12-5
//                   makes that a failure at 390px
//   hidden-shown    an element with the hidden attribute is still displayed
//   title-clipped   the header's title is cut off (…): a phone's header gave it
//                   78px and タスク read "タ…"
//
// small (a report, not a failure): every visible button under 44px tall OR
// under 44px wide, at any width, with both sizes. IA §12-5 sets a height and
// the left / right edges, and no width; a narrow button is listed here so it
// is seen, and the shell keeps its own header buttons 44px wide anyway.
import { NARROW_QUERY } from "./views.js";

export const MIN_TOUCH_PX = 44;

export function layoutReport(doc, win) {
  const violations = [];
  const narrow = !!(win.matchMedia && win.matchMedia(NARROW_QUERY).matches);
  const de = doc.documentElement;
  if (de.scrollWidth > de.clientWidth) {
    violations.push({ kind: "page-overflow", scrollWidth: de.scrollWidth, clientWidth: de.clientWidth });
  }
  for (const d of doc.querySelectorAll("dialog[open]")) {
    if (d.scrollWidth > d.clientWidth) {
      violations.push({ kind: "dialog-overflow", what: describe(d), scrollWidth: d.scrollWidth, clientWidth: d.clientWidth });
    }
  }
  const small = [];
  for (const b of doc.querySelectorAll("button, a, [role=button]")) {
    const r = b.getBoundingClientRect();
    if (r.width === 0 && r.height === 0) continue; // not displayed
    const touchKey = !!b.closest(".session-touch-keys");
    if (r.right > win.innerWidth + 0.5 || r.left < -0.5) {
      violations.push({ kind: "button-outside", what: describe(b), left: Math.round(r.left), right: Math.round(r.right) });
    }
    if (narrow && !touchKey && r.height < MIN_TOUCH_PX - 0.5) {
      violations.push({ kind: "button-short", what: describe(b), height: Math.round(r.height) });
    }
    if (r.height < MIN_TOUCH_PX - 0.5 || r.width < MIN_TOUCH_PX - 0.5) {
      small.push({ what: describe(b), width: Math.round(r.width), height: Math.round(r.height), touchKey });
    }
  }
  for (const t of doc.querySelectorAll(".shell-title")) {
    if (t.scrollWidth > t.clientWidth + 0.5) {
      violations.push({ kind: "title-clipped", what: describe(t), scrollWidth: t.scrollWidth, clientWidth: t.clientWidth });
    }
  }
  for (const el of doc.querySelectorAll("[hidden]")) {
    if (win.getComputedStyle(el).display !== "none") {
      violations.push({ kind: "hidden-shown", what: describe(el), display: win.getComputedStyle(el).display });
    }
  }
  return { violations, small };
}

function describe(el) {
  const id = el.id ? `#${el.id}` : "";
  const cls = el.classList && el.classList.length ? `.${[...el.classList].join(".")}` : "";
  const text = (el.textContent || "").trim().slice(0, 24);
  return `${el.tagName.toLowerCase()}${id}${cls}${text ? ` "${text}"` : ""}`;
}
