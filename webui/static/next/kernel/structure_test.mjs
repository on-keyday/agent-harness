// Structure checks (architecture spec §9.2, §9.3): import directions, the
// bridge and hook declarations, intents, command ctx keys, slices, views, CSS
// prefixes, classic names, caps bit operations, secrets, the parity ledger,
// and next/index.html.
import "./testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { NEXT, STATIC, UNITS, FEATURES, nextFiles, read, unitOf, stripJs, stripCss, bridgeExports, goFiles } from "./testing/source.mjs";
import { CLASSIC_ORDER } from "./testing/classic_env.mjs";
import { INTENTS } from "./intents.js";
import { CTX } from "./command.js";
import { HOOKS } from "./hooks.js";
import { VIEWS, NAV_NARROW, NAV_WIDE, HUB, DEFAULT_VIEW } from "./views.js";
import { CLASSIC_FILES } from "./classic.js";

const JS = nextFiles(".js");
const code = new Map(JS.map((f) => [f, stripJs(read(f))]));

// ---- §9.2 import directions -------------------------------------------------

const VENDOR = new Set(["preact", "preact/hooks", "htm"]);

function importsOf(src) {
  const out = [];
  const re = /(?:^|[;\s])(?:import|export)\s+(?:[^"';]*?\s+from\s+)?["']([^"']+)["']/g;
  let m;
  while ((m = re.exec(src))) out.push(m[1]);
  return out;
}

function target(from, spec) {
  if (VENDOR.has(spec)) return { kind: "vendor" };
  if (!spec.startsWith(".")) return { kind: "bare", spec };
  const abs = path.posix.normalize(path.posix.join(path.posix.dirname(from), spec));
  return { kind: "file", rel: abs, unit: abs.includes("/") ? abs.split("/")[0] : abs };
}

test("§9.2 imports follow the unit matrix", () => {
  const bad = [];
  for (const [f, src] of code) {
    const from = unitOf(f);
    const isModel = /_model\.js$/.test(f);
    for (const spec of importsOf(src)) {
      const t = target(f, spec);
      let ok;
      if (t.kind === "bare") ok = false;
      else if (f === "app.js") ok = t.kind === "vendor" || ["kernel", "kit"].includes(t.unit) || (FEATURES.includes(t.unit) && t.rel === `${t.unit}/index.js`);
      else if (isModel) ok = t.kind === "file" && (t.rel === "kernel/classic.js" || (t.unit === from && /_model\.js$/.test(t.rel)));
      else if (t.kind === "vendor") ok = true;
      else if (from === "kernel") ok = ["kernel", "kit"].includes(t.unit);
      else if (from === "kit") ok = t.unit === "kit";
      else if (FEATURES.includes(from)) ok = ["kernel", "kit", from].includes(t.unit);
      else ok = false;
      if (!ok) bad.push(`${f} imports ${spec}`);
    }
  }
  assert.deepEqual(bad, [], bad.join("\n"));
});

// ---- B1 / B2 / K2 bridge declarations ----------------------------------------

const EXPORTS = bridgeExports();

function declarations() {
  const out = new Map(); // unit -> {file, names}
  for (const [f, src] of code) {
    for (const m of src.matchAll(/bridgeFor\(\s*"(\w+)",\s*\[([\s\S]*?)\]\s*\)/g)) {
      assert.ok(!out.has(m[1]), `bridgeFor("${m[1]}") is declared twice (${f})`);
      out.set(m[1], { file: f, names: [...m[2].matchAll(/"(\w+)"/g)].map((x) => x[1]) });
    }
  }
  return out;
}
const DECL = declarations();

test("B1: the registration map in main.go has the 217 exports (170 this design counted, +7 workspaces, +2 issue archive, +1 transcript timing, +2 runner update, +3 maintenance: runnerMaintOffer, serverMaintOffer, runnerMaint, serverMaint replacing runnerUpdateOffer, +1 transcript usage, +4 runner roots, +3 agents condition: agentsUnbound, condNameText, storeKinds, +1 onOpenWarning, +1 influenceOf, +1 topology, +1 runnerDrain, +1 principal, +6 users: userAdd, userRekey, userList, userDisable, userRm, runnerServes, +11 OIDC login: userEnable, userInvite, userUnlink, userLogins, loginKey, loginSign, logout, oidcList, oidcSet, oidcProviderSet, oidcProviderRm, +1 userExpiry, +1 runnerDataRoutes)", () => {
  assert.equal(EXPORTS.size, 217);
});

test("an open's warning is shown by both pages", () => {
  // It arrives by callback, so a page that does not register shows nothing.
  assert.match(code.get("manage/index.js"), /harness\.onOpenWarning\(\(id, warning\) => report\(/);
  assert.match(fs.readFileSync(new URL("../../main.js", import.meta.url), "utf8"), /window\.harness\.onOpenWarning\(\(id, warning\) => appendCmdOutput\(/);
});

test("B1: every declared bridge name is a wasm export", () => {
  const bad = [];
  for (const [unit, d] of DECL) for (const n of d.names) if (!EXPORTS.has(n)) bad.push(`${unit} (${d.file}): ${n}`);
  assert.deepEqual(bad, []);
});

test("B1: every unit (and the command line) declares its bridge functions", () => {
  for (const u of [...UNITS.filter((u) => u !== "kit"), "command"]) assert.ok(DECL.has(u), `no bridgeFor("${u}", …)`);
  for (const u of FEATURES) assert.equal(DECL.get(u).file, `${u}/bridge.js`);
});

test("B2: a unit calls only the bridge functions it declared", () => {
  const bad = [];
  for (const [f, src] of code) {
    const u = unitOf(f);
    const d = DECL.get(u);
    if (!d || f.endsWith("bridge.js")) continue;
    // String contents blanked: "harness.next." (a storage key) and
    // "./harness.js" (an import path) are not calls.
    const noStrings = src.replace(/"(?:[^"\\\n]|\\.)*"|'(?:[^'\\\n]|\\.)*'/g, '""');
    for (const m of noStrings.matchAll(/\bharness\.(\w+)/g)) if (!d.names.includes(m[1])) bad.push(`${f}: harness.${m[1]}`);
  }
  assert.deepEqual(bad, []);
});

test("K2: the command line's bridge declaration is what cmdline.js calls through ctx.harness", () => {
  const used = new Set([...fs.readFileSync(path.join(STATIC, "cmdline.js"), "utf8").matchAll(/ctx\.harness\.([a-zA-Z]+)/g)].map((m) => m[1]));
  assert.deepEqual([...DECL.get("command").names].sort(), [...used].sort());
});

test("B3 (report only): wasm exports no unit declares", () => {
  const declared = new Set([...DECL.values()].flatMap((d) => d.names));
  const undeclared = [...EXPORTS].filter((n) => !declared.has(n)).sort();
  console.log(`B3: ${undeclared.length} of ${EXPORTS.size} exports are declared by no unit: ${undeclared.join(" ")}`);
});

// ---- F1 names the bridge sends ---------------------------------------------------
//
// A model test feeds a row written by hand, so it passes with a name the bridge
// does not send: an exec's `task_id` and the snapshot's `watchers` were read that
// way, and the screen showed a blank and an always-empty list.
const goText = [...goFiles("cmd/harness-webui-wasm"), ...goFiles("cli")].map((f) => fs.readFileSync(f, "utf8")).join("\n");

test("F1: every snap.<name> read is a name the snapshot sends", () => {
  const end = goText.indexOf('"idle_watchers": idleWatchers');
  const open = goText.lastIndexOf("resolve.Invoke(", end);
  const sent = new Set([...goText.slice(open, goText.indexOf("}))", end)).matchAll(/^\t{4,5}"(\w+)":/gm)].map((m) => m[1]));
  assert.ok(sent.has("tasks") && sent.has("idle_watchers"), "the snapshot's object was not found in main.go");
  for (const own of ["seq", "at"]) sent.add(own); // written by kernel/snapshot.js
  const bad = [];
  for (const [f, src] of code) for (const m of src.matchAll(/\bsnap\)?\??\.(\w+)/g)) if (!sent.has(m[1])) bad.push(`${f}: snap.${m[1]}`);
  assert.deepEqual(bad, []);
});

test("F1: a forward, exec or watcher row is read by the names its Go row has", () => {
  const src = code.get("data/conns_model.js");
  const keysAfter = (at) => { const i = goText.indexOf(at); assert.ok(i >= 0, at); return new Set([...goText.slice(i, i + 4000).split(/\n}\n|\n\t{4}}\)/)[0].matchAll(/"(\w+)":/g)].map((m) => m[1])); };
  for (const [fn, v, at] of [
    ["formatForwardSummary", "f", "func ForwardSnapshotRow("],
    ["formatExecSummary", "e", "func ExecSnapshotRow("],
    ["formatWatcherSummary", "w", "idleWatchers = append(idleWatchers, map[string]any{"],
  ]) {
    const i = src.indexOf(`function ${fn}(`);
    const body = src.slice(i, src.indexOf("\n}\n", i));
    const read = new Set([...body.matchAll(new RegExp(`\\b${v}\\.(\\w+)`, "g"))].map((m) => m[1]));
    const sent = keysAfter(at);
    assert.ok(read.size >= 4, fn);
    assert.deepEqual([...read].filter((k) => !sent.has(k)), [], fn);
  }
});

// ---- H1 hooks ----------------------------------------------------------------

test("H1: kernel/hooks.js defines exactly the harness_* hooks Go calls", () => {
  const names = new Set();
  for (const f of [...goFiles("cmd/harness-webui-wasm"), ...goFiles("cli")]) {
    for (const m of fs.readFileSync(f, "utf8").matchAll(/"(harness_[A-Za-z]+)"/g)) names.add(m[1]);
  }
  assert.deepEqual(Object.keys(HOOKS).sort(), [...names].sort());
  assert.equal(names.size, 17);
});

// ---- I1 intents --------------------------------------------------------------

test("I1: intents are declared once, provided by their unit, invoked by literal name", () => {
  const bad = [];
  for (const [name, d] of Object.entries(INTENTS)) if (!UNITS.includes(d.unit)) bad.push(`${name}: unit ${d.unit}`);
  for (const [f, src] of code) {
    if (f === "kernel/intents.js") continue;
    for (const m of src.matchAll(/\bprovide\(\s*([^,]*),\s*([^,]*),/g)) {
      const unit = /^"(\w+)"$/.exec(m[1].trim());
      const name = /^"(\w+)"$/.exec(m[2].trim());
      if (!unit || !name) { bad.push(`${f}: provide(${m[1]}, ${m[2]}) — both must be string literals`); continue; }
      if (unit[1] !== unitOf(f)) bad.push(`${f}: provide("${unit[1]}", …) from the ${unitOf(f)} unit`);
      if (!INTENTS[name[1]]) bad.push(`${f}: provide of undeclared ${name[1]}`);
      else if (INTENTS[name[1]].unit !== unit[1]) bad.push(`${f}: ${name[1]} belongs to ${INTENTS[name[1]].unit}`);
    }
    // kernel/command.js invokes by a name read from its CTX table, whose every
    // "intent:<name>" K1 checks against INTENTS; nothing else may.
    if (f === "kernel/command.js") continue;
    for (const m of src.matchAll(/\binvoke\(\s*([^,)]*)/g)) {
      const name = /^"(\w+)"$/.exec(m[1].trim());
      if (!name) { bad.push(`${f}: invoke(${m[1]}) — the name must be a string literal`); continue; }
      if (!INTENTS[name[1]]) bad.push(`${f}: invoke of undeclared ${name[1]}`);
    }
  }
  assert.deepEqual(bad, [], bad.join("\n"));
});

// ---- K1 command ctx ----------------------------------------------------------

test("K1: the command ctx has exactly the keys cmdline.js reads", () => {
  const src = fs.readFileSync(path.join(STATIC, "cmdline.js"), "utf8");
  const read = new Set([...src.matchAll(/\bctx\.([a-zA-Z_]+)/g)].map((m) => m[1]));
  assert.deepEqual(Object.keys(CTX).sort(), [...read].sort());
  assert.equal(read.size, 39);
  for (const [k, s] of Object.entries(CTX)) {
    if (s.startsWith("intent:")) assert.ok(INTENTS[s.slice(7)], `ctx.${k}: no intent ${s}`);
    else assert.ok(UNITS.includes(s), `ctx.${k}: ${s} is not a unit`);
  }
});

test("K1: contribute() is called by the unit the key belongs to", () => {
  const bad = [];
  for (const [f, src] of code) {
    for (const m of src.matchAll(/\bcontribute\(\s*"(\w+)"/g)) if (m[1] !== unitOf(f)) bad.push(`${f}: contribute("${m[1]}")`);
  }
  assert.deepEqual(bad, []);
});

// ---- S1 slices / V1 views ------------------------------------------------------

test("S1: a slice is defined once, by the unit of the defining file", () => {
  const seen = new Map();
  const bad = [];
  for (const [f, src] of code) {
    for (const m of src.matchAll(/\bdefineSlice\(\s*([^,]*),\s*([^,]*),/g)) {
      const unit = /^"(\w+)"$/.exec(m[1].trim());
      const name = /^"(\w+)"$/.exec(m[2].trim());
      if (f === "kernel/store.js" && m[1].trim() === "unit") continue; // the definition itself
      if (!unit || !name) { bad.push(`${f}: defineSlice with a non-literal argument`); continue; }
      if (unit[1] !== unitOf(f)) bad.push(`${f}: defineSlice("${unit[1]}", …)`);
      const id = `${unit[1]}.${name[1]}`;
      if (seen.has(id)) bad.push(`${id}: in ${seen.get(id)} and ${f}`);
      seen.set(id, f);
    }
  }
  assert.deepEqual(bad, []);
});

test("V1: the view declaration is whole, and registerView fills declared views of the caller's unit", () => {
  for (const [id, v] of Object.entries(VIEWS)) {
    assert.ok(UNITS.includes(v.owner), `${id}: owner ${v.owner}`);
    if (v.back) assert.ok(VIEWS[v.back], `${id}: back ${v.back}`);
  }
  for (const id of [...NAV_NARROW, ...NAV_WIDE.flatMap((g) => g.items), ...HUB.flatMap((g) => g.items), DEFAULT_VIEW]) {
    assert.ok(VIEWS[id], `nav / hub / default names an undeclared view ${id}`);
  }
  const bad = [];
  for (const [f, src] of code) {
    for (const m of src.matchAll(/\bregisterView\(\s*"(\w+)",\s*"(\w+)"/g)) {
      if (m[1] !== unitOf(f)) bad.push(`${f}: registerView("${m[1]}")`);
      if (!VIEWS[m[2]]) bad.push(`${f}: undeclared view ${m[2]}`);
      else if (VIEWS[m[2]].owner !== m[1]) bad.push(`${f}: view ${m[2]} belongs to ${VIEWS[m[2]].owner}`);
    }
  }
  assert.deepEqual(bad, []);
});

test("L1: registerLayer is called with a string literal naming the calling file's own unit", () => {
  const bad = [];
  for (const [f, src] of code) {
    if (f === "kernel/layers.js") continue; // the definition itself
    for (const m of src.matchAll(/\bregisterLayer\(\s*([^,)]*)/g)) {
      const unit = /^"(\w+)"$/.exec(m[1].trim());
      if (!unit) bad.push(`${f}: registerLayer(${m[1]}) — the unit must be a string literal`);
      else if (unit[1] !== unitOf(f)) bad.push(`${f}: registerLayer("${unit[1]}") from the ${unitOf(f)} unit`);
    }
  }
  assert.deepEqual(bad, [], bad.join("\n"));
});

// ---- X1 CSS prefixes ---------------------------------------------------------

// graph.js (a classic script data and tasks draw through) makes its own
// classes; those rules move with it into data.css / tasks.css.
const GRAPH_CLASS = /^\.(ct-|tt-|conn-|trsf-|topo-)/;
const PREFIX = { kernel: "shell-", kit: "kit-", tasks: "tasks-", session: "session-", manage: "manage-", data: "data-" };

test("X1: each unit's CSS styles its own prefix; elements, [hidden] and :root only in kit", () => {
  const bad = [];
  for (const f of nextFiles(".css")) {
    const unit = unitOf(f);
    const css = stripCss(read(f));
    // Every block's prelude. An at-rule's (@media, @supports, @keyframes) is
    // not a selector and is skipped — the rules inside it are still checked;
    // the old `[^{}@]+` capture started after the "@" and read "media (...)"
    // as a selector with no class. Keyframe steps (from / to / N%) too.
    const selectors = [...css.matchAll(/([^{}]+)\{/g)].map((m) => m[1].trim())
      .filter((s) => s && !s.startsWith("@") && !/^(from|to|\d+%)(\s*,\s*(from|to|\d+%))*$/.test(s));
    for (const group of selectors) {
      for (const sel of group.split(",").map((s) => s.trim())) {
        if (f === "kit/tokens.css") { if (sel !== ":root" && sel !== ".kit-dialog::backdrop") bad.push(`${f}: ${sel}`); continue; }
        if (unit === "kit") continue;
        const first = /\.[a-zA-Z][\w-]*/.exec(sel);
        if (!first) { bad.push(`${f}: ${sel} (no class: element selectors belong in kit.css)`); continue; }
        const own = first[0] === `.${PREFIX[unit].slice(0, -1)}` || first[0].startsWith(`.${PREFIX[unit]}`);
        if (!own &&!GRAPH_CLASS.test(first[0]) && !(unit === "session" && first[0].startsWith(".xterm"))) {
          bad.push(`${f}: ${sel}`);
        }
      }
    }
  }
  assert.deepEqual(bad, [], bad.join("\n"));
});

// ---- C1 classic names / C2 caps bits / C3 board seq / C4 secrets ---------------

const CLASSIC_NAMES = Object.values(CLASSIC_FILES).flat();

test("C1: a classic function is called only through an import from kernel/classic.js", () => {
  const bad = [];
  for (const [f, src] of code) {
    if (f === "kernel/classic.js") continue;
    const imported = new Set();
    for (const m of src.matchAll(/import\s*\{([^}]*)\}\s*from\s*["'][^"']*kernel\/classic\.js["']|import\s*\{([^}]*)\}\s*from\s*["']\.\/classic\.js["']/g)) {
      for (const n of (m[1] || m[2]).split(",")) imported.add(n.trim().split(/\s+as\s+/)[0]);
    }
    for (const n of CLASSIC_NAMES) {
      if (new RegExp(`(^|[^.\\w$])${n}\\(`, "m").test(src) && !imported.has(n)) bad.push(`${f}: ${n}`);
    }
  }
  assert.deepEqual(bad, [], bad.join("\n"));
});

test("C1: kernel/classic.js loads — every listed classic function exists", async () => {
  const mod = await import("./classic.js");
  for (const n of CLASSIC_NAMES) assert.equal(typeof mod[n], "function", n);
  assert.deepEqual(Object.keys(CLASSIC_FILES).sort(), [...CLASSIC_ORDER].sort());
});

test("C2: no bitwise operator on a caps / bits / mask value (capHas / capOr / capXor instead)", () => {
  const re = /\b\w*(caps|Caps|bits|Bits|mask|Mask)\w*\s*(&(?![&=])|\|(?![|=])|\^(?!=))|(&(?![&=])|\|(?![|=])|\^(?!=))\s*\w*(caps|Caps|bits|Bits|mask|Mask)\w*/;
  const bad = [];
  for (const [f, src] of code) src.split("\n").forEach((line, i) => { if (re.test(line)) bad.push(`${f}:${i + 1}: ${line.trim()}`); });
  assert.deepEqual(bad, []);
});

test("C3: no Number conversion in the board files (a 64-bit seq is a decimal string)", () => {
  const bad = [];
  for (const [f, src] of code) {
    if (!/^data\/board/.test(f)) continue;
    if (/\b(Number|parseInt|parseFloat)\(/.test(src)) bad.push(f);
  }
  assert.deepEqual(bad, []);
});

test("C4: a secret is handled only in manage/credentials.js (and named in the intent / ctx tables)", () => {
  // classic.js re-exports task_models.js's credentialSecretModel by name.
  const allowed = ["manage/credentials.js", "kernel/command.js", "kernel/intents.js", "kernel/classic.js"];
  const bad = [...code].filter(([f, src]) => !allowed.includes(f) && /\w*[Ss]ecret\w*/.test(src)).map(([f]) => f);
  assert.deepEqual(bad, []);
});

// ---- P1 parity ledger ----------------------------------------------------------

// The same rule as cli/verb/modal_surface_test.go's definesEntryPoint for JS.
function definesJs(src, name) {
  const q = name.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  return new RegExp(`(?:^|[\\s;{])(?:(?:async\\s+)?function\\s+${q}\\s*\\(|(?:const|let|var)\\s+${q}\\b|${q}\\s*\\([^)]*\\)\\s*\\{)`, "m").test(src);
}

test("P1: the parity ledger has its 219 rows, each in its unit's file, each status provable", () => {
  const ids = new Set();
  const bad = [];
  for (const u of UNITS) {
    const doc = JSON.parse(read(`${u}/parity.json`));
    assert.equal(doc.unit, u);
    for (const r of doc.rows) {
      if (ids.has(r.src)) bad.push(`${r.src}: twice`);
      ids.add(r.src);
      if (!["todo", "done", "drop"].includes(r.status)) bad.push(`${r.src}: status ${r.status}`);
      if (r.status === "done") {
        const m = /^webui\/static\/next\/(.+\.js):(\w+)$/.exec(r.at || "");
        if (!m || !fs.existsSync(path.join(NEXT, m[1])) || !definesJs(read(m[1]), m[2])) bad.push(`${r.src}: done, but at=${r.at} defines nothing`);
      }
      if (r.status === "drop" && !/^operator \d{4}-\d{2}-\d{2}$/.test(r.decided || "")) bad.push(`${r.src}: drop without decided="operator YYYY-MM-DD"`);
    }
  }
  assert.deepEqual(bad, [], bad.join("\n"));
  assert.equal(ids.size, 219);
});

// ---- C5 classic functions nothing calls ----------------------------------------
//
// classic.js imports a classic function by name; that proves it exists, not
// that the new UI USES it. The board's reply-to was lost that way (60b5eb26):
// boardComposeReplyDefault was imported, every model test passed, and the view
// never called it. So a classic function next/ loads must be called -- from
// next/ or from another classic file next/ loads -- or be listed here with
// what took its place:
//   replaced: "<file under next/>:<name>" -- the next/ code doing the same job
//   todo:     "<parity row>"             -- a ledger row still "todo"
//   dead:     "<why>"                    -- nothing called it in the old page either
const CLASSIC_UNCALLED = {
  stateBadgeColor: { replaced: "kit/task_row_model.js:badgeOf" }, // the same three tiers, as kit tones
  orderedRowsModel: { replaced: "tasks/list_model.js:groupsFrom" },
  composeRecordOption: { replaced: "manage/compose_model.js:sessionOpts" }, // tri(f.record)
  composePtyOption: { replaced: "manage/compose_model.js:sessionOpts" }, // tri(f.pty)
  composeAuthoritySummary: { replaced: "manage/caps_model.js:authoritySummary" },
  findTaskFresh: { replaced: "session/notify.js:FeedEntry" }, // refreshes, then looks up, on every open
  taskIdDialogModel: { replaced: "tasks/list.js:Toolbar" }, // the id dialog became the search box (T-006)
  capsRequestButtonLabel: { replaced: "kernel/caps_requests.js:capsRequestSummary" }, // a nav badge, not a button
  renderTrsfTargets: { replaced: "data/conns.js:ConnsView" }, // the picker draws trsfTargetRows' rows
  cmdResultToastText: { todo: "T-085" },
  capsRequestRefresher: { dead: "the snapshot re-read on every watch event reloads caps requests (kernel/snapshot.js)" },
  issueResumeRowLabel: { dead: "the decide form's resume pick is kit/task_pick.js since 601c4c94" },
  actionFormSetElement: { dead: "both pages call actionFormSetElementIx; this by-name wrapper only has its test" },
};

const callsOf = (src, n) => (src.match(new RegExp(`(?:^|[^\\w$.]|\\.\\.\\.)${n}\\s*\\(`, "gm")) || []).length;
const declsOf = (src, n) => (src.match(new RegExp(`\\bfunction\\s+${n}\\s*\\(`, "g")) || []).length;

test("C5: every classic function next/ loads is called, or the ledger above says what replaced it", () => {
  const classic = CLASSIC_ORDER.map((f) => stripJs(fs.readFileSync(path.join(STATIC, f), "utf8")));
  const ledger = new Map();
  for (const u of UNITS) for (const r of JSON.parse(read(`${u}/parity.json`)).rows) ledger.set(r.src, r);
  const bad = [];
  for (const n of CLASSIC_NAMES) {
    const inNext = [...code].some(([f, src]) => f !== "kernel/classic.js" && callsOf(src, n) > 0);
    const inClassic = classic.some((src) => callsOf(src, n) > declsOf(src, n));
    const entry = CLASSIC_UNCALLED[n];
    if (inNext || inClassic) {
      if (entry) bad.push(`${n}: called now -- drop its CLASSIC_UNCALLED entry`);
      continue;
    }
    if (!entry) { bad.push(`${n}: nothing in next/ or the classic files calls it, and CLASSIC_UNCALLED does not say why`); continue; }
    if (entry.replaced) {
      const m = /^(.+\.js):(\w+)$/.exec(entry.replaced);
      if (!m || !fs.existsSync(path.join(NEXT, m[1])) || !definesJs(read(m[1]), m[2])) bad.push(`${n}: replaced=${entry.replaced} defines nothing`);
    } else if (entry.todo) {
      if (ledger.get(entry.todo)?.status !== "todo") bad.push(`${n}: todo=${entry.todo} is not a "todo" ledger row`);
    } else if (!entry.dead) bad.push(`${n}: an entry needs replaced, todo or dead`);
  }
  for (const n of Object.keys(CLASSIC_UNCALLED)) if (!CLASSIC_NAMES.includes(n)) bad.push(`${n}: not a classic function classic.js lists`);
  assert.deepEqual(bad, [], bad.join("\n"));
});

// ---- next/index.html (architecture spec §4.11) ----------------------------------

test("index.html: import map first, the eight stylesheets, the classic scripts classic.js reads, one module", () => {
  const html = read("index.html");
  const importmap = html.indexOf('<script type="importmap">');
  const firstModule = html.indexOf('<script type="module"');
  assert.ok(importmap >= 0 && importmap < firstModule, "the import map must precede every module script");
  const links = [...html.matchAll(/<link rel="stylesheet" href="([^"]+)">/g)].map((m) => m[1]);
  assert.deepEqual(links, [
    "/static/xterm.css", "/static/next/kit/tokens.css", "/static/next/kit/kit.css", "/static/next/kernel/shell.css",
    "/static/next/tasks/tasks.css", "/static/next/session/session.css", "/static/next/manage/manage.css", "/static/next/data/data.css",
  ]);
  for (const l of links) assert.ok(fs.existsSync(path.join(STATIC, l.replace(/^\/static\//, ""))), l);
  const scripts = [...html.matchAll(/<script src="\/static\/([^"]+)" defer><\/script>/g)].map((m) => m[1]);
  assert.deepEqual(scripts.slice(0, 3), ["wasm_exec.js", "xterm.js", "addon-fit.js"]);
  assert.deepEqual(scripts.slice(3), CLASSIC_ORDER);
  assert.deepEqual([...html.matchAll(/<script type="module" src="([^"]+)">/g)].map((m) => m[1]), ["/static/next/app.js"]);
  assert.ok(!/(src|href)="(?!\/|data:)/.test(html), "every path is absolute (or a data: URI), so the file moves to webui/index.html unchanged");
  assert.ok(/<link rel="icon" href="data:[^"]*">/.test(html), "an inline icon, so no /favicon.ico request (the server serves none)");
});

// ---- the IA spec's DECIDED rows that kernel/views.js carries -------------------

test("views: the narrow nav, the terminal chip and the hub follow IA N1 / U3 = B and N4 (DECIDED)", async () => {
  const { TERMINAL_CHIP } = await import("./views.js");
  assert.deepEqual(NAV_NARROW, ["tasks", "notify", "issues", "board", "hub"]);
  assert.ok(!NAV_NARROW.includes("command"), "the command line is the header's ›_ (N8), not a nav slot (operator, 2026-12-10)");
  assert.ok(!NAV_NARROW.includes("terminal"), "the terminal is not in the narrow nav: it is the header chip while attached");
  assert.equal(TERMINAL_CHIP.view, "terminal");
  assert.ok(HUB.some((g) => g.items.includes("terminal")), "the hub's 「端末」 is the way in while nothing is attached");
  assert.ok(!Object.keys(VIEWS).includes("overview"), "no overview screen (N4)");
  assert.equal(INTENTS.overviewView.unit, "kernel", "the command line's `overview` opens the task list (N4)");
});
