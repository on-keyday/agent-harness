// A literal "<word>" in an html`…` template is not text: htm parses it as an
// element. The credential re-key form's note said `credential rekey <id> --ttl
// …`; htm opened an <id> element there, the form's vnode tree came out
// malformed, and every re-render after the first threw in Preact's diff
// (insertBefore: not a Node). The commit never reached the ⟳ Re-key button, so
// it kept its first render's submit — ttl "" — and every re-key answered "a ttl
// is required" whatever the box showed (issue 06d5bcfe).
//
// This test runs each template of next/ through the vendored htm itself, with a
// stand-in for every ${…}, and fails on an element whose tag is not HTML or
// SVG. Write such text as an expression: ${"credential rekey <id>"}.
import { test } from "node:test";
import assert from "node:assert/strict";
import htm from "../../vendor/preact/htm.module.js";
import { nextFiles, read } from "./testing/source.mjs";

const ELEMENTS = new Set(`a abbr address area article aside audio b base bdi bdo blockquote body br button canvas caption
cite code col colgroup data datalist dd del details dfn dialog div dl dt em embed fieldset figcaption figure footer
form h1 h2 h3 h4 h5 h6 head header hgroup hr html i iframe img input ins kbd label legend li link main map mark menu
meta meter nav noscript object ol optgroup option output p param picture pre progress q rp rt ruby s samp script
search section select slot small source span strong style sub summary sup table tbody td template textarea tfoot th
thead time title tr track u ul var video wbr
svg g path circle ellipse line polyline polygon rect text tspan defs use symbol marker clippath lineargradient
radialgradient stop mask pattern foreignobject title desc`.split(/\s+/).filter(Boolean));

// templates(src): the static parts of every html`…` tagged template in src,
// nested ones included, as [strings[], line].
export function templates(src) {
  const out = [];
  // readTemplate: src[i] is just past the opening backtick; returns the index
  // past the closing one, collecting the static parts.
  const readTemplate = (i, collect) => {
    const start = i;
    const parts = [];
    let cur = "";
    while (i < src.length) {
      const c = src[i];
      if (c === "\\") { cur += src.slice(i, i + 2); i += 2; continue; }
      if (c === "`") { parts.push(cur); if (collect) collect(parts); return i + 1; }
      if (c === "$" && src[i + 1] === "{") { parts.push(cur); cur = ""; i = readExpr(i + 2); continue; }
      cur += c;
      i++;
    }
    throw new Error(`unterminated template from line ${lineOf(start)}`);
  };
  // readExpr: src[i] is just past "${"; returns the index past its "}".
  const readExpr = (i) => {
    let depth = 0;
    while (i < src.length) {
      const c = src[i];
      const j = skipCode(i);
      if (j !== i) { i = j; continue; }
      if (c === "{") depth++;
      if (c === "}") { if (depth === 0) return i + 1; depth--; }
      i++;
    }
    throw new Error("unterminated ${");
  };
  // skipCode: past a comment, a regex literal, a string or a template starting
  // at i (collecting an html one); i when none starts there. Comments are
  // skipped here, outside strings and templates only: the shared stripJs reads
  // htm's <//> closer inside a nested template as a comment.
  const skipCode = (i) => {
    const c = src[i];
    if (c === "/" && (src[i + 1] === "/" || src[i + 1] === "*")) return skipComment(i);
    if (c === "/" && regexMayStart(i)) return readRegex(i);
    if (c === "'" || c === '"') return readString(i, c);
    if (c === "`") return readTemplate(i + 1, isHtmlTag(i) ? collector(i) : null);
    return i;
  };
  // A "/" starts a regex literal after an operator, an opening bracket, a
  // comma, a keyword like return, or at the start (not after a value).
  const regexMayStart = (i) => {
    let k = i - 1;
    while (k >= 0 && /\s/.test(src[k])) k--;
    if (k < 0) return true;
    if ("(,=:[!&|?{};+-*%~^<>".includes(src[k])) return true;
    return /\b(return|typeof|in|of|case|do|else)$/.test(src.slice(Math.max(0, k - 6), k + 1));
  };
  const readRegex = (i) => {
    let inClass = false;
    for (i++; i < src.length; i++) {
      const c = src[i];
      if (c === "\\") { i++; continue; }
      if (c === "[") inClass = true;
      else if (c === "]") inClass = false;
      else if (c === "/" && !inClass) return i + 1;
      else if (c === "\n") return i;
    }
    return i;
  };
  const skipComment = (i) => {
    if (src[i + 1] === "/") { const n = src.indexOf("\n", i); return n < 0 ? src.length : n; }
    const n = src.indexOf("*/", i + 2);
    return n < 0 ? src.length : n + 2;
  };
  const readString = (i, q) => {
    i++;
    while (i < src.length && src[i] !== q) i += src[i] === "\\" ? 2 : 1;
    return i + 1;
  };
  const isHtmlTag = (i) => /\bhtml$/.test(src.slice(Math.max(0, i - 4), i));
  const lineOf = (i) => src.slice(0, i).split("\n").length;
  const collector = (i) => (parts) => out.push([parts, lineOf(i)]);
  let i = 0;
  while (i < src.length) {
    const c = src[i];
    const j = skipCode(i);
    i = j !== i ? j : i + 1;
  }
  return out;
}

// strayTags(parts): the element names htm builds from these static parts that
// are not HTML / SVG elements.
export function strayTags(parts) {
  const hole = () => null; // a component, a value or a child: any ${…}
  const bad = [];
  const h = (type, props, ...children) => {
    if (typeof type === "string" && !ELEMENTS.has(type.toLowerCase())) bad.push(type);
    return { type, children };
  };
  const strings = Object.assign([...parts], { raw: [...parts] });
  htm.call(h, strings, ...parts.slice(1).map(() => hole));
  return bad;
}

test("the scanner sees the defect it guards against", () => {
  const src = 'const x = html`<p>run credential rekey <id> --ttl …</p>`;';
  const ts = templates(src);
  assert.equal(ts.length, 1);
  assert.deepEqual(strayTags(ts[0][0]), ["id"]);
  // Inside ${…}, as text: fine.
  assert.deepEqual(strayTags(templates('html`<p>run ${"credential rekey <id>"}</p>`')[0][0]), []);
  // A component is a ${…} in tag position: fine; nested templates are scanned too.
  const nested = templates('html`<div>${ok ? html`<${Button} x=${1}>go<//>` : html`<p>a <b>b</b> <task-id></p>`}</div>`');
  assert.deepEqual(nested.flatMap(([p]) => strayTags(p)), ["task-id"]);
});

test("no html`…` template in next/ holds a literal <word> that is not an element", () => {
  const bad = [];
  let scanned = 0;
  for (const f of nextFiles(".js").filter((f) => !f.startsWith("vendor/"))) {
    for (const [parts, line] of templates(read(f))) {
      scanned++;
      for (const t of strayTags(parts)) bad.push(`${f}:${line}: <${t}> (write it as \${"…<${t}>…"})`);
    }
  }
  // A scanner that lost its way would find nothing and pass: next/ holds
  // about 650 templates (658 on 2026-12-10).
  assert.ok(scanned >= 600, `only ${scanned} html\`…\` templates found: the scanner no longer reads next/`);
  assert.deepEqual(bad, [], `htm reads these as elements:\n${bad.join("\n")}`);
});
