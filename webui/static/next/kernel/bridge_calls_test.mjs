// Bridge call shapes: next/ code calling window.harness with a name, a git
// kind or a seq the wasm bridge (cmd/harness-webui-wasm) does not accept. A
// model test cannot see these — it calls no bridge — so each one used to
// surface only in a browser: gitQuery kind "summary" (3c26e260), boardArchiveRead
// beforeSeq "" (e175ee9a). What the bridge accepts is read from the Go source
// here, never restated: the registration map, gitKindFromJS's cases (through
// the cli/verb constants they name), and the `harness.X(params)` signature
// lines in the doc comments.
//
// Only literal arguments are checked; a value computed at run time is the
// smoke's job (make webui-smoke).
import { test } from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import { nextFiles, read, stripJs, goSource, goFiles, bridgeExports } from "./testing/source.mjs";

const EXPORTS = bridgeExports();
const WASM_GO = goFiles("cmd/harness-webui-wasm").map((f) => fs.readFileSync(f, "utf8")).join("\n");

// ---- parsing helpers ----------------------------------------------------------

// blankStrings: string and template contents replaced by spaces, same length,
// so a regex over it finds code only and its indexes still address the source.
function blankStrings(src) {
  return src.replace(/"(?:[^"\\\n]|\\.)*"|'(?:[^'\\\n]|\\.)*'|`(?:[^`\\]|\\.)*`/g, (s) => s[0] + " ".repeat(s.length - 2) + s[0]);
}

// callArgs(src, open): the top-level argument texts of the call whose "(" is
// at src[open], trimmed. Strings, templates and nested brackets are skipped.
function callArgs(src, open) {
  const args = [];
  let depth = 0, start = open + 1;
  for (let i = open; i < src.length; i++) {
    const c = src[i];
    if (c === '"' || c === "'" || c === "`") {
      for (i++; i < src.length && src[i] !== c; i++) if (src[i] === "\\") i++;
      continue;
    }
    if (c === "(" || c === "[" || c === "{") depth++;
    else if (c === ")" || c === "]" || c === "}") {
      depth--;
      if (depth === 0) {
        const last = src.slice(start, i).trim();
        if (last || args.length) args.push(last);
        return args;
      }
    } else if (c === "," && depth === 1) {
      args.push(src.slice(start, i).trim());
      start = i + 1;
    }
  }
  throw new Error(`unclosed call at ${open}`);
}

// literal: the value of a plain string literal ("x", 'x', `x` without ${}),
// else undefined.
function literal(arg) {
  const m = /^"((?:[^"\\]|\\.)*)"$|^'((?:[^'\\]|\\.)*)'$|^`([^`$\\]*)`$/.exec(arg || "");
  return m ? (m[1] ?? m[2] ?? m[3]) : undefined;
}

const lineOf = (src, i) => src.slice(0, i).split("\n").length;

// calls(re, files): every match of re (a global regex ending at the call's
// "(", group 1 the callee name) in code, not strings, of next/**/*.js (or of
// files), with its file, line, offset and argument texts.
function calls(re, files = nextFiles(".js")) {
  const out = [];
  for (const f of files) {
    const src = stripJs(read(f));
    const code = blankStrings(src);
    for (const m of code.matchAll(re)) {
      const open = m.index + m[0].length - 1;
      out.push({ f, line: lineOf(src, m.index), name: m[1], at: m.index, args: callArgs(src, open) });
    }
  }
  return out;
}

const HARNESS_CALLS = calls(/\bharness\.(\w+)\s*\(/g);

// ---- what the bridge accepts, from the Go source -------------------------------

function goFuncBody(src, name) {
  const i = src.indexOf(`\nfunc ${name}(`);
  assert.ok(i >= 0, `main.go: func ${name} moved`);
  return src.slice(i, src.indexOf("\n}\n", i));
}

function verbConst(name) {
  for (const f of goFiles("cli/verb")) {
    const m = new RegExp(`^\\s*${name}\\s*=\\s*"([^"]*)"`, "m").exec(fs.readFileSync(f, "utf8"));
    if (m) return m[1];
  }
  throw new Error(`cli/verb: no string constant ${name}`);
}

// GIT_KINDS: the strings gitKindFromJS maps to a GitQueryKind.
const GIT_KINDS = (() => {
  const body = goFuncBody(goSource("cmd/harness-webui-wasm/main.go"), "gitKindFromJS");
  const out = new Set();
  for (const m of body.matchAll(/^\s*case ([^:]+):/gm)) {
    for (const e of m[1].split(",").map((s) => s.trim())) {
      const lit = /^"([^"]*)"$/.exec(e);
      const ref = /^verb\.(\w+)$/.exec(e);
      if (lit) out.add(lit[1]);
      else if (ref) out.add(verbConst(ref[1]));
      else throw new Error(`gitKindFromJS: cannot read case ${e}`);
    }
  }
  return out;
})();

// SIGNATURES: name -> parameter names, from the doc comments' signature lines
// ("//	harness.boardRead(topic, beforeSeq?, limit?) -> Promise<…>"). A trailing
// "?" marks an optional parameter.
const SIGNATURES = (() => {
  const out = new Map();
  for (const m of WASM_GO.matchAll(/^\/\/\s+harness\.(\w+)\(([^)]*)\)/gm)) {
    out.set(m[1], m[2].split(",").map((s) => s.trim()).filter(Boolean));
  }
  return out;
})();

// SEQ_PARAMS: name -> indexes of its seq parameters. The bridge parses a seq
// as a decimal string (strconv.ParseUint(…, 10, 64)): a 64-bit board seq does
// not fit a JS Number.
const SEQ_PARAMS = (() => {
  const out = new Map();
  for (const [name, params] of SIGNATURES) {
    const idx = params.map((p, i) => (/^(seq|beforeSeq)\??$/.test(p) ? i : -1)).filter((i) => i >= 0);
    if (idx.length) out.set(name, idx);
  }
  return out;
})();

test("the accepted sets were read from the Go source", () => {
  assert.ok(GIT_KINDS.size > 0 && ![...GIT_KINDS].includes(""), `gitKindFromJS: ${[...GIT_KINDS]}`);
  for (const n of ["boardRead", "boardArchiveRead"]) assert.ok(SEQ_PARAMS.has(n), `no seq parameter read for harness.${n}`);
  assert.ok(HARNESS_CALLS.length > 0, "no harness.<name>( call found under next/");
});

// ---- the checks ---------------------------------------------------------------

test("every harness.<name> next/ calls is a name main.go registers", () => {
  const bad = HARNESS_CALLS.filter((c) => !EXPORTS.has(c.name)).map((c) => `${c.f}:${c.line}: harness.${c.name}`);
  assert.deepEqual(bad, [], bad.join("\n"));
});

// gitWrappers: the functions that pass one of their own parameters on as
// gitQuery's kind (data/git.js's query(tid, kind, opts)), so a literal kind
// given to the wrapper is checked as if given to gitQuery. One hop, same file.
function gitWrappers(gitCalls) {
  const out = [];
  const bad = [];
  for (const c of gitCalls) {
    if (literal(c.args[1]) !== undefined) continue;
    const param = /^\w+$/.exec(c.args[1] || "");
    const code = blankStrings(stripJs(read(c.f))).slice(0, c.at);
    let found = null;
    if (param) {
      const defs = /(?:(?:const|let|var)\s+(\w+)\s*=\s*(?:async\s*)?\(([^)]*)\)\s*=>|function\s+(\w+)\s*\(([^)]*)\))/g;
      for (const d of code.matchAll(defs)) {
        const params = (d[2] ?? d[4]).split(",").map((p) => p.split("=")[0].replace("...", "").trim());
        const index = params.indexOf(param[0]);
        if (index >= 0) found = { f: c.f, name: d[1] ?? d[3], index, at: d.index };
      }
    }
    if (found) out.push(found);
    else bad.push(`${c.f}:${c.line}: harness.gitQuery(…, ${c.args[1]}, …) — the kind is neither a literal nor a parameter of an enclosing function this test can follow`);
  }
  return { wrappers: out, bad };
}

test("every literal git kind is one gitKindFromJS accepts", () => {
  const gitCalls = HARNESS_CALLS.filter((c) => c.name === "gitQuery");
  const { wrappers, bad } = gitWrappers(gitCalls);
  let checked = 0;
  const check = (c, arg, via) => {
    const k = literal(arg);
    if (k === undefined) return;
    checked++;
    if (!GIT_KINDS.has(k)) bad.push(`${c.f}:${c.line}: ${via} kind "${k}" — gitKindFromJS accepts ${[...GIT_KINDS].join(", ")}`);
  };
  for (const c of gitCalls) check(c, c.args[1], "harness.gitQuery");
  for (const w of wrappers) {
    for (const c of calls(new RegExp(`(?<![\\w.$])(${w.name})\\s*\\(`, "g"), [w.f])) {
      if (c.at !== w.at) check(c, c.args[w.index], `${w.name}(…)`);
    }
  }
  assert.deepEqual(bad, [], bad.join("\n"));
  assert.ok(checked > 0, "no literal git kind found: the code passes kinds in a shape this test does not follow");
});

test("every literal seq given to the bridge is a decimal string", () => {
  const bad = [];
  let checked = 0;
  for (const c of HARNESS_CALLS) {
    for (const i of SEQ_PARAMS.get(c.name) || []) {
      const v = literal(c.args[i]);
      if (v === undefined) continue;
      checked++;
      if (!/^\d+$/.test(v)) bad.push(`${c.f}:${c.line}: harness.${c.name} ${SIGNATURES.get(c.name)[i]} "${v}" is not a decimal seq`);
    }
  }
  assert.deepEqual(bad, [], bad.join("\n"));
  assert.ok(checked > 0, "no literal seq found under next/");
});

// harnessBoardRead reads beforeSeq only when a positive limit follows it
// (`len(args) >= 3 && args[2].Type() == js.TypeNumber`); with two arguments it
// ignores beforeSeq and answers every retained message.
test("harness.boardRead passes beforeSeq only together with a limit", () => {
  const body = goFuncBody(goSource("cmd/harness-webui-wasm/main.go"), "harnessBoardRead");
  assert.ok(body.includes("len(args) >= 3 && args[2].Type() == js.TypeNumber"),
    "harnessBoardRead no longer gates beforeSeq on a numeric limit: revisit this test");
  const bad = HARNESS_CALLS.filter((c) => c.name === "boardRead" && c.args.length === 2)
    .map((c) => `${c.f}:${c.line}: harness.boardRead(${c.args.join(", ")}) — beforeSeq without a limit is ignored`);
  assert.deepEqual(bad, [], bad.join("\n"));
});

// A topic's and an archive's messages are both boardMessageJS maps, and
// data/board.js names one `m`. A field the bridge does not send reads as
// undefined, which a `|| ""` turns into an empty message: m.body instead of
// m.payload, on the topic view and later on the archive view.
test("data/board.js reads only message fields boardMessageJS sends", () => {
  const sent = new Set([...goFuncBody(goSource("cmd/harness-webui-wasm/main.go"), "boardMessageJS")
    .matchAll(/^\t\t"(\w+)":/gm)].map((m) => m[1]));
  assert.ok(sent.has("seq") && sent.has("payload"), `boardMessageJS keys: ${[...sent]}`);
  const files = nextFiles(".js").filter((f) => f.endsWith("data/board.js"));
  assert.equal(files.length, 1, "data/board.js moved");
  const src = stripJs(read(files[0]));
  const reads = [...src.matchAll(/(?<![\w.$])m\.(\w+)/g)];
  assert.ok(reads.length > 0, "no m.<field> read found: messages are named something else now");
  const bad = reads.filter((m) => !sent.has(m[1])).map((m) => `${files[0]}:${lineOf(src, m.index)}: m.${m[1]}`);
  assert.deepEqual(bad, [], bad.join("\n"));
});
