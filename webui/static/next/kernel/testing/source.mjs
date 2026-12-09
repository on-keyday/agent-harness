// Helpers for the structure and ratchet tests: where the files are, and their
// code with comments removed (so a comment that MENTIONS innerHTML does not
// count as a use).
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

export const NEXT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..");
export const STATIC = path.resolve(NEXT, "..");
export const REPO = path.resolve(STATIC, "..", "..");

export const UNITS = ["kernel", "kit", "tasks", "session", "manage", "data"];
export const FEATURES = ["tasks", "session", "manage", "data"];

// nextFiles(ext): every file under next/ with that extension, as paths
// relative to next/ ("kernel/store.js"). Tests (*_test.mjs) are .mjs and so
// are not in the .js list.
export function nextFiles(ext) {
  const out = [];
  const walk = (dir) => {
    for (const e of fs.readdirSync(dir, { withFileTypes: true })) {
      const p = path.join(dir, e.name);
      if (e.isDirectory()) walk(p);
      else if (e.name.endsWith(ext)) out.push(path.relative(NEXT, p).split(path.sep).join("/"));
    }
  };
  walk(NEXT);
  return out.sort();
}

export const read = (rel) => fs.readFileSync(path.join(NEXT, rel), "utf8");
export const goSource = (rel) => fs.readFileSync(path.join(REPO, rel), "utf8");

// goFiles(dir): every non-test .go file under REPO/dir, absolute paths.
export function goFiles(dir) {
  const out = [];
  const walk = (d) => {
    for (const e of fs.readdirSync(d, { withFileTypes: true })) {
      const p = path.join(d, e.name);
      if (e.isDirectory()) walk(p);
      else if (e.name.endsWith(".go") && !e.name.endsWith("_test.go")) out.push(p);
    }
  };
  walk(path.join(REPO, dir));
  return out;
}

// bridgeExports: the names cmd/harness-webui-wasm/main.go registers on
// window.harness, read from its registration map.
export function bridgeExports() {
  const src = goSource("cmd/harness-webui-wasm/main.go");
  const start = src.indexOf('js.Global().Set("harness", js.ValueOf(map[string]any{');
  if (start < 0) throw new Error("main.go: the harness registration map moved");
  const end = src.indexOf("}))", start);
  return new Set([...src.slice(start, end).matchAll(/^\s*"([a-zA-Z0-9_]+)":\s*js\.FuncOf\(/gm)].map((m) => m[1]));
}
export const unitOf = (rel) => rel.split("/")[0];

// stripJs removes // and /* */ comments, keeping strings and template
// literals (with their ${…} code) intact. Regex literals are not recognised;
// next/ code avoids quote characters inside them.
export function stripJs(src) {
  let out = "";
  let i = 0;
  const stack = []; // "tpl" | brace depth counters for ${ } inside a template
  let braces = 0;
  while (i < src.length) {
    const c = src[i], n = src[i + 1];
    const inTpl = stack.length && stack[stack.length - 1] === "tpl";
    if (inTpl) {
      if (c === "\\") { out += c + n; i += 2; continue; }
      if (c === "`") { stack.pop(); out += c; i++; continue; }
      if (c === "$" && n === "{") { stack.push(braces); braces = 0; out += "${"; i += 2; continue; }
      out += c; i++; continue;
    }
    if (c === "/" && n === "/") { while (i < src.length && src[i] !== "\n") i++; continue; }
    if (c === "/" && n === "*") { const e = src.indexOf("*/", i + 2); i = e < 0 ? src.length : e + 2; continue; }
    if (c === '"' || c === "'") {
      let j = i + 1;
      while (j < src.length && src[j] !== c && src[j] !== "\n") j += src[j] === "\\" ? 2 : 1;
      out += src.slice(i, j + 1); i = j + 1; continue;
    }
    if (c === "`") { stack.push("tpl"); out += c; i++; continue; }
    if (c === "{") { braces++; out += c; i++; continue; }
    if (c === "}") {
      if (braces === 0 && stack.length && typeof stack[stack.length - 1] === "number") {
        braces = stack.pop(); out += c; i++; continue; // back into the template
      }
      braces--; out += c; i++; continue;
    }
    out += c; i++;
  }
  return out;
}

export function stripCss(src) {
  return src.replace(/\/\*[\s\S]*?\*\//g, "");
}

// count of a global regex's matches
export function count(re, text) {
  return (text.match(re) || []).length;
}
