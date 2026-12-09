// The layout check of architecture spec §11.3 (5), as one function evaluated
// in the page. How it is run (by an agent with Playwright MCP, a script, CI)
// is architecture USER decision U6; the judgement is this file either way.
//
// layoutReport(doc, win) answers the violations, [] when there are none:
//   page-overflow   the document is wider than the viewport
//   dialog-overflow an open <dialog> is wider than itself
//   button-outside  a visible button is past the right edge or the left edge
//   hidden-shown    an element with the hidden attribute is still displayed
// and, apart from the violations, the buttons under 44px tall (a report for
// IA acceptance 5, which exempts the terminal's touch keys).

export function layoutReport(doc, win) {
  const violations = [];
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
    if (r.right > win.innerWidth + 0.5 || r.left < -0.5) {
      violations.push({ kind: "button-outside", what: describe(b), left: Math.round(r.left), right: Math.round(r.right) });
    }
    if (r.height < 44 && !b.closest(".session-touch-keys")) small.push({ what: describe(b), height: Math.round(r.height) });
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
