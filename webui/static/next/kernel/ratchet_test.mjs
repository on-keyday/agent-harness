// Ratchets (architecture spec §9.1).
//
// The old page's counts must EQUAL their baselines — not stay under them: with
// "at most", a later change could quietly climb back to the old number. A
// change that lowers one lowers its baseline here in the same commit. While
// both pages run the old page takes bug fixes only (operator, 2026-12-09), so
// these numbers also freeze it against new string-built UI.
//
// In next/, the same constructs are 0, and a few are allowed in one named
// file only.
import { test } from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { STATIC, nextFiles, read, stripJs, stripCss, count } from "./testing/source.mjs";

const OLD_APP = ["admin_models.js", "board.js", "cmdline.js", "files.js", "graph.js", "issue_models.js",
  "lowbandwidth.js", "main.js", "notify_models.js", "overview.js", "reconnect.js", "selects.js", "task_models.js"];

// Counted exactly as the spec's §1.3 commands count them (raw text, comments
// included, except the native-dialog line count which skips comment lines).
const OLD_BASELINE = {
  createElement: 436,
  innerHTMLAssign: 33,
  showModal: 25,
  nativeDialogLines: 45,
};

test("old page: raw-DOM and native-dialog counts equal their baselines", () => {
  const got = { createElement: 0, innerHTMLAssign: 0, showModal: 0, nativeDialogLines: 0 };
  for (const f of OLD_APP) {
    const src = fs.readFileSync(path.join(STATIC, f), "utf8");
    got.createElement += count(/document\.createElement\(/g, src);
    got.innerHTMLAssign += count(/\.innerHTML\s*=/g, src);
    got.showModal += count(/\.showModal\(/g, src);
    for (const line of src.split("\n")) {
      if (/(^|[^.\w])(window\.)?(confirm|prompt|alert)\(/.test(line) && !/^\s*\/\//.test(line)) got.nativeDialogLines++;
    }
  }
  assert.deepEqual(got, OLD_BASELINE,
    "the old page's counts changed: a new string-built UI went into it, or a fix removed one — " +
    "lower the baseline in kernel/ratchet_test.mjs in the same commit");
});

const JS = nextFiles(".js").filter((f) => !f.startsWith("vendor/"));
const code = new Map(JS.map((f) => [f, stripJs(read(f))]));

// [what, regex, files allowed to contain it (with the exact count each), or {} for none anywhere]
const ONLY = [
  ["hand-made DOM", /\.createElement(NS)?\(/g, { "kit/clipboard.js": 1 }],
  ["HTML strings", /\b(innerHTML|outerHTML|insertAdjacentHTML|dangerouslySetInnerHTML)\b/g, {}],
  ["native confirm / prompt / alert", /(^|[^.\w$])(window\.)?(confirm|prompt|alert)\(/gm, {}],
  ["showModal", /\.showModal\(/g, { "kit/dialog.js": 1 }],
  // A task is picked and shown through kit/task_pick.js and kit/task_field.js;
  // the one allowed list of ids is runners.
  ["an <option> per id", /<option[^>]*\bvalue=\$\{\w+\.id\}/g, { "manage/runners.js": 1 }],
  // The same rule for a list of buttons: the row is kit/task_row.js's. The one
  // allowed is a runner's task in the machines tree, one line inside a node.
  ["a hand-written task row (id, then state)", /\$\{(\w+)\.id\.slice\([^)]*\)\}[^`]{0,40}\$\{\1\.status\}/g, { "data/machines.js": 1 }],
  ["dynamic import", /(^|[^.\w$])import\(/gm, {}],
];

for (const [what, re, allowed] of ONLY) {
  test(`next/: ${what} only where allowed`, () => {
    const bad = [];
    for (const [f, src] of code) {
      const n = count(re, src);
      const want = allowed[f] ?? 0;
      if (n !== want) bad.push(`${f}: ${n} (allowed ${want})`);
    }
    assert.deepEqual(bad, [], `${what}:\n${bad.join("\n")}`);
  });
}

// [what, regex, files that may contain it (any count)]
const CONFINED = [
  ["new Terminal (the shared terminal and the throwaway pane)", /\bnew\s+Terminal\s*\(/g, ["session/terminal.js", "session/pane.js"]],
  ["the clipboard API", /\.clipboard\b/g, ["kit/clipboard.js"]],
  ["defining window.harness_* hooks", /\b(window|globalThis|self)\.harness_/g, ["kernel/hooks.js"]],
  ["reading window.harness", /\b(window|globalThis|self)\.harness\b/g, ["kernel/bridge.js", "kernel/boot.js"]],
  ["dynamic global access", /\b(window|globalThis|self)\s*\[/g, ["kernel/hooks.js", "kernel/classic.js"]],
  ["web storage", /\b(localStorage|sessionStorage)\b/g, ["kernel/prefs.js"]],
  ["an iframe sandbox", /setAttribute\(\s*["']sandbox|\.sandbox\s*=|\bsandbox=/g, ["data/preview.js"]],
  ["kernelWrite (the kernel's own store keys)", /\bkernelWrite\b/g, ["kernel/store.js", "kernel/connection.js", "kernel/snapshot.js", "kernel/runtime.js"]],
];

for (const [what, re, files] of CONFINED) {
  test(`next/: ${what} only in ${files.join(", ")}`, () => {
    const bad = [...code].filter(([f, src]) => !files.includes(f) && count(re, src) > 0).map(([f]) => f);
    assert.deepEqual(bad, [], `${what} outside ${files.join(", ")}: ${bad.join(", ")}`);
  });
}

test("next/: a session/terminal.js or session/pane.js makes at most one Terminal each", () => {
  for (const f of ["session/terminal.js", "session/pane.js"]) {
    if (code.has(f)) assert.ok(count(/\bnew\s+Terminal\s*\(/g, code.get(f)) <= 1, f);
  }
});

const COLOR = /#[0-9a-fA-F]{3,8}\b|\b(rgba?|hsla?)\(/g;
test("next/: colour values only in kit/tokens.css", () => {
  const bad = [];
  for (const [f, src] of code) if (count(COLOR, src)) bad.push(f);
  for (const f of nextFiles(".css")) {
    if (f === "kit/tokens.css") continue;
    if (count(COLOR, stripCss(read(f)))) bad.push(f);
  }
  assert.deepEqual(bad, [], `colour literals outside kit/tokens.css: ${bad.join(", ")}`);
});
