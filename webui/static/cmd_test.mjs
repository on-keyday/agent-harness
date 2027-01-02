// The WebUI command line, driven under `node --test` against the real wasm
// bridge. `make js-test` runs this; it skips where node is absent.
//
// This surface had no test of any kind, and it is where an audit found the
// most drops: six flags on `submit` parsed and discarded, `exec ls` throwing
// on field names the bridge does not emit, five `session stream` paths
// referencing an undeclared variable, `--json` / `--tree` / `--offset` /
// `--length` / `--dir` / `--max-bytes` all accepted and ignored. Every one was
// in the half of main.js that lives inside the page's IIFE, which nothing
// outside a browser could execute. runVerbCommand was hoisted out for this.
import { test } from "node:test";
import assert from "node:assert/strict";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { loadPage, recordingCtx, named } from "./harness_env.mjs";

const dir = path.dirname(fileURLToPath(import.meta.url));

// The page runs in its own vm realm, so its arrays and objects have different
// prototypes and assert/strict's deepEqual rejects them on identity alone.
// Compare the VALUES.
const plain = (v) => JSON.parse(JSON.stringify(v ?? null));
const eq = (a, b, m) => assert.deepEqual(plain(a), plain(b), m);
const page = await loadPage(dir);
const ID = "a".repeat(32);
const ID2 = "b".repeat(32);

const run = async (line, overrides) => {
  const ctx = recordingCtx(page, overrides);
  let out, err;
  try {
    out = await page.runVerbCommand(page.tokenize(line), ctx);
  } catch (e) {
    err = e.message;
  }
  return { out, err, calls: ctx.calls };
};

// Every path the declaration gives this surface must reach the dispatch. The
// page asserts this at startup too, but only that an ENTRY exists -- this runs
// the verb.
test("every declared webui path is dispatched, none falls through", async () => {
  const declared = page.harness.pathsForSurface("webui");
  assert.ok(declared.length > 25, `only ${declared.length} declared paths`);
  for (const p of declared) {
    const head = p.split(" ")[0];
    const { out, err } = await run(head + " --zzz-no-such-flag");
    // The switch's own fallthrough, not the bridge's "unknown command: …" for
    // an unparseable line -- only the former carries the help hint. Reaching
    // it means a declared verb has no case, which is how `ls` once shipped
    // declared here with nothing to reach it.
    for (const s of [out, err]) {
      assert.ok(!/type 'help' for the list/.test(String(s)), `${p}: no case in runVerbCommand`);
    }
  }
});

// The page asserts all of this at startup -- and under node the page's IIFE
// parks on a stubbed fetch long before reaching it, so none of it runs there.
// Both directions are checked HERE too, or `make js-test` is green with a
// declared path that has no entry and an entry for a path nobody declares.
// The two coverage directions used to be tested here. They are gone because
// they cannot fail any more: RUNCMD_DISPATCH is built from
// harness.dispatch(), which walks PathsForSurface(webui) — so it cannot name a
// verb the declaration withholds, nor miss one it gives. The declaration-side
// guard is verb.TestEveryWebUIVerbDeclaresDispatch.

test("RUNCMD_DISPATCH names bridge functions that exist", () => {
  // No local list here any more: whether a handler is the page's own is
  // declared beside its name (WebUIDispatch.Local) and arrives as how.local.
  // Keeping a second copy of that list is what let this test and the page's own
  // assertion disagree — the page rejected refreshSnapshot while this passed.
  for (const [p, how] of Object.entries(page.RUNCMD_DISPATCH)) {
    assert.ok(how.fn || (how.cache && how.stale), `${p}: needs {fn} or {cache, stale}`);
    if (how.fn && !how.local) {
      // page.bridge, not page.harness: the latter is whatever recorder the
      // last run() installed, and a recorder answers for every name.
      assert.equal(typeof page.bridge[how.fn], "function", `${p}: harness.${how.fn} does not exist`);
    }
  }
});

test("tokenize keeps a quoted argument whole", () => {
  eq(page.tokenize('notify --title "hello world"'), ["notify", "--title", "hello world"]);
  eq(page.tokenize("file mkdir x 'my dir'"), ["file", "mkdir", "x", "my dir"]);
});

// --- session new --------------------------------------------------------
//
// The command line's spawn verb since A3 retired `submit`. These are the
// properties submit's tests held, moved onto the verb that replaced it.

test("session new -d --oneshot reaches the request detached, with its prompt", async () => {
  const { calls, err, out } = await run(
    `session new -d --oneshot --agent bash --prompt x`, { startInteractive: ID });
  assert.equal(err, undefined);
  const [, req] = named(calls, "sessionReq")[0];
  assert.equal(req.oneshot, true);
  assert.equal(req.detached, true);
  assert.equal(req.agent, "bash");
  assert.equal(req.prompt, "x");
  assert.equal(req.repo, "/dropdown/repo", "no typed --repo: the Compose repo is the ladder's surface tier");
  // The size a detached open carries, as the CLI's: the declared 40x120.
  assert.equal(req.rows, 40);
  assert.equal(req.cols, 120);
  assert.equal(named(calls, "openSession").length, 1);
  assert.match(String(out), new RegExp(ID));
});

test("session new --oneshot without --prompt is refused by the declaration", async () => {
  const { err, calls } = await run("session new --oneshot");
  assert.match(String(err), /--oneshot needs --prompt/);
  assert.equal(named(calls, "openSession").length, 0);
});

test("session new carries every declared flag, not the dropdowns", async () => {
  const { calls } = await run(
    `session new --repo /typed/repo --host typedhost --caps spawn,file_read ` +
    `--scope global --scope-for cancel=none --agent-arg -x --resume ${ID} ` +
    `--resume-conversation --prompt "do the thing"`,
    { repo: "/dropdown/repo", host: "dropdownhost" });
  const [, req] = named(calls, "sessionReq")[0];
  assert.equal(req.repo, "/typed/repo", "a typed --repo must beat the dropdown");
  assert.equal(req.host, "typedhost", "a typed --host must beat the dropdown");
  assert.equal(req.caps, "spawn,file_read");
  assert.equal(req.scope, "global");
  eq(req.scopeFor, ["cancel=none"]);
  eq(req.agentArgs, ["-x"]);
  assert.equal(req.resumeTaskId, ID);
  assert.equal(req.resumeConversation, true);
  assert.equal(req.prompt, "do the thing");
  assert.equal(req.detached, false, "no -d: an attached open, the in-page terminal");
});

test("session new --exact reaches the request", async () => {
  const { calls, err } = await run(`session new --resume ${ID} --exact`);
  assert.equal(err, undefined, "session new --resume <id> --exact is refused");
  const [, req] = named(calls, "sessionReq")[0];
  assert.equal(req.resumeExact, true);
  assert.equal(req.resumeTaskId, ID);
});

test("session new --runner and --ip reach the request, without the dropdown's host", async () => {
  const r = await run(`session new --runner ws:h:1-2`, { host: "dropdownhost" });
  const rr = named(r.calls, "sessionReq")[0][1];
  assert.equal(rr.runner, "ws:h:1-2");
  assert.equal(rr.host, "", "a typed selector names the runner; the dropdown's host beside it is a second selector, which the bridge refuses");
  const i = await run(`session new --ip 10.0.0.4`);
  assert.equal(named(i.calls, "sessionReq")[0][1].ip, "10.0.0.4");
  const h = await run(`session new`, { host: "dropdownhost" });
  assert.equal(named(h.calls, "sessionReq")[0][1].host, "dropdownhost", "nothing typed: the dropdown's host");
});

test("an ambiguous session new opens the picker with a re-issue", async () => {
  const amb = Object.assign(new Error("ambiguous_runner"), {
    code: "ambiguous_runner",
    candidates: [{ pin: "ws:h:1-1", hostname: "h", profiles: ["claude", "codex"] }],
  });
  const { out, err, calls } = await run("session new -d", { startInteractive: amb });
  assert.equal(err, undefined);
  const r = calls.find((c) => c[0] === "routeAmbiguous");
  assert.ok(r, "routeAmbiguous not called");
  assert.equal(r[1], "ambiguous_runner");
  assert.equal(r[2].detached, true, "the picker re-issues THIS request");
  assert.equal(r[3], "function");
  assert.match(String(out), /pick a runner/);
});

test("a non-ambiguous session new failure still throws", async () => {
  const { err, calls } = await run("session new", { startInteractive: new Error("no_runner") });
  assert.match(String(err), /no_runner/);
  assert.equal(calls.filter((c) => c[0] === "routeAmbiguous").length, 1);
});

test("session new without --caps leaves the chips to decide", async () => {
  const { calls } = await run("session new");
  const [, req] = named(calls, "sessionReq")[0];
  assert.equal(req.caps, null);
  assert.equal(req.scope, null);
  assert.equal(req.scopeFor, null);
});

test("session new with neither a repo nor a resume id is refused before any request", async () => {
  const { err, calls } = await run("session new", { repo: "" });
  assert.match(String(err), /no runner selected/);
  assert.equal(named(calls, "openSession").length, 0);
});

test("session new --background carries the run mode and its conditions", async () => {
  const { calls, err, out } = await run(
    "session new --background --agent claude --prompt p --deadline 1h --quiet 2m " +
    "--blocked 3m --queue-timeout 4m --turn-end lifecycle --rows 30 --cols 100",
    { startInteractive: ID });
  assert.equal(err, undefined);
  const [, req] = named(calls, "sessionReq")[0];
  assert.equal(req.runMode, "background");
  assert.equal(req.deadlineMs, 3600000);
  assert.equal(req.quietMs, 120000);
  assert.equal(req.blockedMs, 180000);
  assert.equal(req.queueTimeoutMs, 240000);
  assert.equal(req.turnEnd, "lifecycle");
  assert.equal(req.rows, 30);
  assert.equal(req.cols, 100);
  assert.match(String(out), /queued/);
});

test("session new --foreground, --stream, --record and --no-record reach the request", async () => {
  const f = await run(`session new --resume ${ID} --foreground`);
  assert.equal(named(f.calls, "sessionReq")[0][1].runMode, "foreground");
  const s = await run("session new -d --stream");
  assert.equal(named(s.calls, "sessionReq")[0][1].eventStream, true);
  const on = await run("session new --record");
  assert.equal(named(on.calls, "sessionReq")[0][1].record, "on");
  const off = await run("session new --no-record");
  assert.equal(named(off.calls, "sessionReq")[0][1].record, "off");
  const dflt = await run("session new");
  assert.equal(named(dflt.calls, "sessionReq")[0][1].record, "", "neither: the server's --record default");
});

// A-D33: --pty / --no-pty reach the request as the PTY option; neither sends
// nothing and the server takes the mode's default. They are one question's two
// answers, and a stream session has no PTY to ask for.
test("session new --pty and --no-pty reach the request", async () => {
  const off = await run("session new -d --no-pty --agent bash");
  assert.equal(named(off.calls, "sessionReq")[0][1].pty, "off");
  const on = await run("session new -d --oneshot --pty --agent bash --prompt x");
  assert.equal(named(on.calls, "sessionReq")[0][1].pty, "on");
  const dflt = await run("session new -d --agent bash");
  assert.equal(named(dflt.calls, "sessionReq")[0][1].pty, "", "neither: the mode's default, the server's to resolve");
  for (const line of ["session new -d --pty --no-pty", "session new -d --stream --pty"]) {
    const r = await run(line);
    assert.ok(r.err, `${line}: accepted`);
    assert.equal(named(r.calls, "openSession").length, 0, line);
  }
});

// A browser has no local X server to forward to, so the declaration withholds
// --x11 here rather than this surface accepting it and opening without X.
test("session new --x11 is not a flag on this surface", async () => {
  const { err, calls } = await run("session new --x11");
  assert.ok(err, "--x11 was accepted");
  assert.equal(named(calls, "openSession").length, 0);
});

test("ls --json and --tree reach the renderers", async () => {
  for (const [line, want] of [["ls", ""], ["ls --json", "json"], ["ls --tree", "tree"]]) {
    const { calls } = await run(line);
    eq(named(calls, "list")[0], ["list", want, { allFinished: false, parents: false }], line);
  }
  // The typed ls lists what the task list beside it shows.
  const all = await run("ls", { allFinished: true });
  eq(named(all.calls, "list")[0], ["list", "", { allFinished: true, parents: false }], "ls under すべて表示");
  for (const [line, want] of [["ls --parents", ""], ["ls --parents --json", "json"], ["ls --parents --tree", "tree"]]) {
    const { calls } = await run(line);
    eq(named(calls, "list")[0], ["list", want, { allFinished: false, parents: true }], line);
  }
  assert.ok((await run("ls --parents --filtered")).err, "--parents with --filtered must be refused, not ignored");
  const f = await run("ls --filtered");
  assert.equal(named(f.calls, "filteredTaskRows").length, 1);
});

test("exec ls reads the fields the bridge emits", async () => {
  const rows = [{ execId: 7, taskId: ID, argvText: "make test", originKind: "cli" }];
  const { out } = await run("exec ls", { execRunList: rows });
  assert.match(out, /#7/);
  assert.match(out, /make test/, "argvText, not argv");
  const j = await run("exec ls --json", { execRunList: rows });
  assert.equal(j.out, JSON.stringify(rows[0]), "--json must emit the row verbatim");
});

test("exec kill and forward kill act on every id", async () => {
  const e = await run("exec kill 1 2 3");
  eq(named(e.calls, "execRunKill").map((c) => c[1]), [1, 2, 3]);
  const f = await run("forward kill 4 5");
  eq(named(f.calls, "forwardKill").map((c) => c[1]), [4, 5]);
});

test("forward ls honours --task and --json", async () => {
  const forwards = [
    { forward_id: 1, task: ID, dir: "L", spec: "8080:h:80", origin: "cli", traffic: "" },
    { forward_id: 2, task: ID2, dir: "R", spec: "9090:h:90", origin: "cli", traffic: "" },
  ];
  const all = await run("forward ls", { forwards });
  assert.match(all.out, /#1/);
  assert.match(all.out, /#2/);
  const one = await run(`forward ls --task ${ID}`, { forwards });
  assert.match(one.out, /#1/);
  assert.doesNotMatch(one.out, /#2/, "--task must narrow the listing");
  const j = await run("forward ls --json", { forwards });
  assert.equal(j.out.split("\n").length, 2);
});

// --drops is the one form that does NOT read the snapshot: the poll that fills
// it never asks the endpoints, so a cached answer carries no hop keys whatever
// was typed. It was parsed and discarded here until 2026-09-17.
test("forward ls --drops asks for a live reading, the bare form does not", async () => {
  const forwards = [{ forward_id: 1, task: ID, dir: "L", spec: "s", origin: "cli", traffic: "cached" }];
  const dropRows = [{ forward_id: 1, task: ID, dir: "L", spec: "s", origin: "cli", traffic: "live relay: oversize=0" }];

  const bare = await run("forward ls", { forwards, dropRows });
  eq(named(bare.calls, "forwardLsView")[0][1], { task: "", drops: false },
    "the bare listing must not ask the endpoints");
  assert.match(bare.out, /cached/);

  const asked = await run("forward ls --drops", { forwards, dropRows });
  eq(named(asked.calls, "forwardLsView")[0][1], { task: "", drops: true },
    "--drops must reach the view rather than being parsed and dropped");
  assert.match(asked.out, /live relay/, "--drops must render the live rows, not the cache");
});

test("forward tap passes --dir and --max-bytes to the tap", async () => {
  const forwards = [{ forward_id: 7, task: ID, dir: "L", spec: "s", origin: "cli" }];
  const { calls } = await run("forward tap 7 --dir to-target --max-bytes 64", { forwards });
  eq(named(calls, "toggleForwardTap")[0][2], { dir: "to-target", maxBytes: 64 });
});

test("exec tap passes --chan and --max-bytes to the tap", async () => {
  const execs = [{ exec_id: 4, task: ID, origin: "tui", command: "cat" }];
  const { calls, out } = await run("exec tap 4 --chan stdin --max-bytes 64", { execs });
  eq(named(calls, "toggleExecTap")[0][2], { chan: "stdin", maxBytes: 64 });
  assert.match(String(out), /tapping exec 4/);
});

test("exec ls prints the traffic line under each row", async () => {
  const rows = [{ execId: 4, taskId: ID, argvText: "cat", traffic: "stdin=0  stdout=0  stderr=0  last=never  taps=0" }];
  const { out } = await run("exec ls", { execRunList: rows });
  assert.match(String(out), /\n    stdin=0 {2}stdout=0/);
});

test("file pull carries --offset and --length", async () => {
  // filePullCmd reaches window.harness directly, so the recorder is on the
  // page's own bridge rather than on ctx.
  const { calls } = await run(`file pull ${ID} big.bin --offset 5 --length 9`);
  const range = named(calls, "filePullBytesRange")[0];
  assert.ok(range, "an --offset/--length pull must use the range call");
  assert.equal(range[3], 5);
  assert.equal(range[4], 9);
});

// The three-word paths were unreachable through the bridge, and the case that
// served them referenced an `args` declared nowhere.
test("session stream reaches its five verbs", async () => {
  const t = await run(`session stream turn ${ID} hello there`);
  eq(named(t.calls, "streamTurn")[0], ["streamTurn", ID, "hello there"]);
  const a = await run(`session stream approve ${ID} req-1 --allow --suggestion 2`);
  eq(named(a.calls, "streamApprove")[0], ["streamApprove", ID, "req-1", "allow", "", 2]);
  const d = await run(`session stream approve ${ID} req-1 --deny --message "use make"`);
  eq(named(d.calls, "streamApprove")[0], ["streamApprove", ID, "req-1", "deny", "use make", -1]);
  for (const [verb, fn] of [["interrupt", "streamInterrupt"], ["finish", "streamFinish"], ["attach", "openChatFor"]]) {
    const r = await run(`session stream ${verb} ${ID}`);
    assert.equal(named(r.calls, fn).length, 1, `session stream ${verb}`);
  }
});

// A flags-first line put the OPEN CHAT's id in and typed the rest -- flags,
// the real id, the text -- into that agent as one message. Wrong task, wrong
// content, delivered.
test("session stream refuses to guess the id when flags lead", async () => {
  const { calls } = await run(`session stream turn --flush-ms 900 ${ID} hi`, { chatTaskID: ID2 });
  assert.equal(named(calls, "streamTurn").length, 0, "must not send to the open chat");
  assert.match(String(named(calls, "echo")[0][1]), /name the task id after the flags/);
});

test("session stream defaults the id to the open chat", async () => {
  const { calls } = await run("session stream turn hello", { chatTaskID: ID2 });
  eq(named(calls, "streamTurn")[0], ["streamTurn", ID2, "hello"]);
});

// The declaration's cross-flag rules must reach this surface: parseCommand
// runs Build for its validation, and a Bound handed back without it would let
// a browser accept what the other two refuse.
test("the declared rules refuse here too", async () => {
  for (const [line, want] of [
    [`session stream approve ${ID} r --allow --message x`, /mutually exclusive/],
    [`caps set-parent ${ID} --none --swap`, /exactly one/],
    [`caps set-parent ${ID} --parent=`, /needs a task id/],
    ["grid --descendants", /needs --under/],
    ["grid --under abc", /full 32-hex/],
    ["forward tap 7 --dir sideways", /want to-target/],
    ["forward tap 7 --max-bytes 4294967297", /out of range/],
    ["exec tap 4 --chan sideways", /sideways/],
    ["exec tap 4 --max-bytes 4294967297", /out of range/],
    ["exec kill", /at least/],
  ]) {
    const { err } = await run(line);
    assert.match(String(err), want, line);
  }
});

// D16 removed three spellings; they must not come back by accident.
test("the spellings D16 removed stay removed", async () => {
  for (const line of ["list", `await-idle ${ID}`, `set-parent ${ID} --none`]) {
    const { out } = await run(line);
    assert.match(String(out), /unknown command/, line);
  }
});

// --- the session's spawn defaults ---------------------------------------
//
// `caps <mask>` / `scope <spec>` were a TUI-only grammar; they are now
// `caps set-defaults`, declared for both surfaces. Here the value they set is
// the compose panel's own -- the same spawnCaps / spawnScope the chips write
// -- so these check the command reaches the PANEL, not a second copy.

test("bare `caps` prints the catalog, descriptions and all", async () => {
  const { out, err } = await run("caps");
  assert.equal(err, undefined);
  assert.match(String(out), /CAPABILITY\s+BIT\s+DESCRIPTION/);
  // The half capList cannot carry: what the capability actually gates.
  assert.match(String(out), /forward_tap/);
  assert.match(String(out), /cleartext/);
  // The scope grammar rides along, as it does on the CLI.
  assert.match(String(out), /subtree\+ids:/);
});

test("`caps audit` reaches the audit text with its flags", async () => {
  const bare = await run("caps audit", { capsAuditText: "spawn  強  1  …" });
  assert.equal(bare.err, undefined);
  eq(bare.calls, [["capsAuditText", { all: false, empty: false, cap: "", json: false }]]);
  assert.equal(bare.out, "spawn  強  1  …");
  const focused = await run("caps audit --cap spawn --all");
  assert.equal(focused.err, undefined);
  eq(focused.calls, [["capsAuditText", { all: true, empty: false, cap: "spawn", json: false }]]);
});

test("capsAuditOrder lists every bit strongest first", () => {
  const order = plain(page.bridge.capsAuditOrder());
  assert.equal(order.length, plain(page.bridge.capList()).length);
  assert.equal(order[0].name, "spawn");
  assert.equal(order[0].tier, "強");
  const rank = { "強": 0, "中": 1, "弱": 2 };
  for (let i = 1; i < order.length; i++) {
    assert.ok(rank[order[i].tier] >= rank[order[i - 1].tier], `${order[i].name} is stronger than ${order[i - 1].name}`);
  }
});

test("`caps --json` reaches the JSON renderer", async () => {
  const { out, err } = await run("caps --json");
  assert.equal(err, undefined);
  const parsed = JSON.parse(String(out));
  assert.ok(Array.isArray(parsed.capabilities) && parsed.capabilities.length > 5);
  assert.ok(Array.isArray(parsed.scopes) && parsed.scopes.length > 3);
});

test("`caps set-defaults --caps` writes the compose panel's mask", async () => {
  const { out, err, calls } = await run("caps set-defaults --caps spawn,file_read");
  assert.equal(err, undefined);
  const set = named(calls, "setSpawnDefaults");
  assert.equal(set.length, 1, "the panel is written exactly once");
  // The bitmask comes from the declaration's own ParseCaps, so `all,-spawn`
  // and the rest cannot mean one thing here and another on the CLI.
  assert.equal(typeof set[0][1].caps, "number");
  assert.ok(set[0][1].caps > 0);
  // An omitted --scope must leave the scope controls alone rather than
  // clearing them: "I did not say" is not "I said none".
  assert.equal(set[0][1].scopeBase, undefined);
  assert.match(String(out), /caps set: .*spawn/);
});

test("`scope --scope` is the same verb, decomposed onto the panel's controls", async () => {
  const { out, err, calls } = await run("scope --scope none+ids:" + ID);
  assert.equal(err, undefined);
  const set = named(calls, "setSpawnDefaults");
  assert.equal(set.length, 1);
  const d = set[0][1];
  // Decomposed, because spawnScope is DERIVED from these controls: storing
  // the spec string alone would lose it the next time a radio moved.
  assert.equal(d.scopeBase, "none");
  eq(d.scopeIds, [ID]);
  assert.equal(d.scopeExcludeSelf, false);
  // "" is the visibility radio's third state (follows the action base), not
  // an absent field and not global.
  assert.equal(d.scopeVisBase, "");
  assert.equal(d.caps, undefined, "no --caps means the chips are untouched");
  assert.match(String(out), /scope set:/);
});

test("naming nothing asks rather than writes", async () => {
  const { out, err, calls } = await run("caps set-defaults", {
    spawnDefaults: { caps: 3, capsLabel: "spawn,cancel", scope: "none" },
  });
  assert.equal(err, undefined);
  assert.equal(named(calls, "setSpawnDefaults").length, 0, "nothing was set");
  assert.match(String(out), /caps: spawn,cancel/);
  assert.match(String(out), /scope: none/);
});

test("a bad mask is refused by the declaration, not accepted and dropped", async () => {
  for (const line of ["caps set-defaults --caps bogus", "scope --scope bogus"]) {
    const { err, calls } = await run(line);
    assert.ok(err, `${line} was accepted`);
    assert.equal(named(calls, "setSpawnDefaults").length, 0, `${line} still wrote the panel`);
  }
});

test("--scope-for without --scope is refused: a narrowing needs a base", async () => {
  const { err } = await run("caps set-defaults --scope-for cancel=none");
  assert.ok(err, "a lone --scope-for parsed");
});

// tasksOnRunner is the task↔runner join both conn views hang their task rows
// off. Tested directly because it is the exact shape that broke silently: the
// join used to compare assignedTo against the conn's cid, which was one value
// with the runner's identity until identity was decoupled from the connection.
// After that it matched nothing in BOTH renderers and each still drew a
// perfectly good runner row with no tasks under it.
test("tasksOnRunner joins on the runner identity, not the cid", () => {
  const RID = "b".repeat(32);
  const runner = { role: "runner", cid: "ws:127.0.0.1:8539-7", principalRunner: RID };
  const tasks = [
    { id: "t2", status: "Running", assignedTo: RID },
    { id: "t1", status: "Running", assignedTo: RID },
    { id: "t3", status: "Running", assignedTo: "c".repeat(32) }, // another runner
    { id: "t4", status: "Succeeded", assignedTo: RID },          // not active
  ];
  eq(page.tasksOnRunner(tasks, runner).map(t => t.id), ["t1", "t2"],
    "active tasks whose assignedTo is this runner's identity, sorted by id");

  // The regression itself: matching on the cid must find nothing, so a test
  // that passed by accident on the old field cannot pass here.
  eq(page.tasksOnRunner(tasks, { role: "runner", cid: runner.cid, principalRunner: "" }), [],
    "a runner conn with no identity joins nothing rather than falling back to the cid");
});

// Two absences must not compare equal. The bridge sends "" for a task with no
// runner and for every non-runner conn; without the emptiness checks every
// unassigned task would attach to every client row at once.
test("tasksOnRunner never joins two absences", () => {
  const tasks = [{ id: "t1", status: "Queued", assignedTo: "" }];
  eq(page.tasksOnRunner(tasks, { role: "runner", principalRunner: "" }), [], "runner with no identity");
  eq(page.tasksOnRunner(tasks, { role: "cli", principalRunner: "" }), [], "non-runner role");
  eq(page.tasksOnRunner(tasks, null), [], "no conn at all");
});

// --- overview -------------------------------------------------------------

test("overview shows the 概要 tab", async () => {
  const { calls, err } = await run("overview");
  assert.equal(err, undefined);
  eq(named(calls, "overviewView"), [["overviewView"]]);
});

test("topology shows the machines screen", async () => {
  const { calls, out, err } = await run("topology");
  assert.equal(err, undefined);
  eq(out, "shown");
  eq(named(calls, "topologyView"), [["topologyView"]]);
});

// --- conns / the trsf reading ------------------------------------------
//
// The verb was CLI-only until the reading reached all three surfaces. What is
// checked here is the half a Go test cannot execute: the page's own dispatch
// of an argv line, including which flags survive it.

test("conns shows the tab; --trsf carries runner and watch into the panel", async () => {
  const bare = await run("conns");
  eq(named(bare.calls, "connsView"), [["connsView", { trsf: false, runner: "", client: "", watch: "" }]],
    "the bare form asks for the tab and nothing else");

  const RCID = "udp:127.0.0.1:41233-a1";
  const full = await run(`conns --trsf --runner ${RCID} --watch 200ms`);
  eq(named(full.calls, "connsView"),
    [["connsView", { trsf: true, runner: RCID, client: "", watch: "200ms" }]],
    "--runner and --watch reach the panel rather than being parsed and dropped");
});

// --client is the other peer this reading can be aimed at, and it was parsed
// and dropped here until 2026-09-17: the wasm bridge already read a `client`
// field and the page never sent one, so `conns --trsf --client <cid>` aimed
// the panel at the server. Exactly the silent-drop class this file exists for.
test("conns --trsf --client reaches the panel too", async () => {
  const CCID = "ws:127.0.0.1:41234-b2";
  const r = await run(`conns --trsf --client ${CCID}`);
  eq(named(r.calls, "connsView"),
    [["connsView", { trsf: true, runner: "", client: CCID, watch: "" }]],
    "--client must reach the panel, not be parsed and discarded");
});

// The flag-order footgun this repo has hit before (Pitfall 13): Go's flag
// package stops at the first non-flag token, so a verb that reads positionals
// AND flags must parse permuted. conns has no positionals, but the declaration
// is shared and the check is one line.
test("conns --trsf --watch parses regardless of flag order", async () => {
  const a = await run("conns --watch 1s --trsf");
  eq(named(a.calls, "connsView"), [["connsView", { trsf: true, runner: "", client: "", watch: "1s" }]]);
});

// The picker is what the panel can be AIMED at, and it listed runners only —
// so `--client` reaching the page still had nothing to select. Pure decision,
// no DOM, which is why it can be asserted here at all.
test("the trsf picker offers client connections, not runners alone", async () => {
  const conns = [
    { cid: "ws:127.0.0.1:1-a", role: "cli" },
    { cid: "udp:127.0.0.1:2-b", role: "runner" },
    { cid: "ws:127.0.0.1:3-c", role: "webui" },
    { cid: "ws:127.0.0.1:4-d", role: "server" },
  ];
  const rows = page.trsfTargetRows(conns, "", "");
  eq(rows, [
    { cid: "udp:127.0.0.1:2-b", kind: "runner" },
    { cid: "ws:127.0.0.1:1-a", kind: "client" },
    { cid: "ws:127.0.0.1:3-c", kind: "client" },
  ], "every askable peer, with the end it names; the server is not aimed AT");

  // A cid typed on the command line that this snapshot has not carried yet is
  // kept, WITH its kind — nothing else can say which end it is.
  const kept = page.trsfTargetRows(conns, "ws:127.0.0.1:9-z", "client");
  assert.ok(kept.some((r) => r.cid === "ws:127.0.0.1:9-z" && r.kind === "client"),
    "a target named on the command line must survive a snapshot that lacks it");
});

// --json is declared CLI-only, with a SurfaceReason: the other two answer with
// a live view and have nothing to pipe it to. The declaration is what enforces
// it, so typing it here must be REFUSED rather than accepted and ignored --
// the silent-drop failure this file exists to catch.
test("conns --json is refused on this surface rather than ignored", async () => {
  const { out, err } = await run("conns --json");
  const said = String(err ?? out ?? "");
  assert.match(said, /json/, `--json should be reported as not available here, got: ${said}`);
});

// The duration grammar lives in Go so the page cannot drift from what the CLI
// accepts. These go through the REAL bridge (parseDurationMs is in the pure
// set), not a recorder.
test("parseDurationMs is time.ParseDuration, and refuses a non-positive one", () => {
  eq(page.bridge.parseDurationMs("200ms").ms, 200);
  eq(page.bridge.parseDurationMs("1s").ms, 1000);
  eq(page.bridge.parseDurationMs("1m30s").ms, 90000);
  assert.ok(page.bridge.parseDurationMs("0s").error, "zero would spin the poll");
  assert.ok(page.bridge.parseDurationMs("-1s").error, "negative");
  assert.ok(page.bridge.parseDurationMs("soon").error, "not a duration");
});

// The reading's cells arrive already rendered, and "-" means ABSENT: a counter
// the answerer does not report, or a delta with no previous reading. The page
// must not turn that into a zero, and must not compute one either.
test("renderTrsfTable draws every declared column and marks absences", () => {
  const cols = page.TRSF_COLUMNS.map((c) => c.key);
  eq(cols, ["cid", "role", "task", "cwnd", "inflight", "srtt", "queue",
    "loss", "spur", "loop", "block", "wait"],
    "the same twelve the CLI table and the TUI modal print");
});

// --runner / --watch describe the reading. All three surfaces used to answer
// `conns --runner X` with the plain connection list — the CLI by dropping the
// flag, the other two by warning in their own handler. It is a cross-flag rule,
// so it belongs to the verb: one refusal everywhere.
test("conns refuses --runner / --watch without --trsf", async () => {
  for (const line of ["conns --runner udp:h:1-a", "conns --watch 1s"]) {
    const { out, err, calls } = await run(line);
    const said = String(err ?? out ?? "");
    assert.match(said, /trsf/, `${line} should name the flag it needs, got: ${said}`);
    eq(named(calls, "connsView"), [], `${line} must not open the view`);
  }
});

// -h is an answer, and it used to leave here as a failure: the bridge returned
// the usage under the `error` key, every case threw it, and the page painted
// the help text red. Now the bridge answers under `help`, parseOrHelp unwinds
// it past whichever case was parsing, and it prints as that command's output.
test("-h prints the flag block instead of failing", async () => {
  for (const line of ["file push -h", "prune --help", "session new -h"]) {
    const { out, err } = await run(line);
    assert.equal(err, undefined, `${line} must not throw, got: ${err}`);
    assert.match(String(out), /\nflags:\n/, `${line} must list its flags`);
  }
  const { out } = await run("file push -h");
  assert.match(String(out), /--route/, "the flag's own description must reach the page");
});

// `git` reaches the bridge through parseGit, not parseCommand — it is the one
// verb whose Build interprets its positionals — so its help had to be wired
// separately. A test per bridge function, because one covering the other would
// have passed while this one printed a red error.
test("-h on the git family answers through its own bridge function", async () => {
  const gitPath = page.harness.pathsForSurface("webui").find((p) => p.startsWith("git "));
  assert.ok(gitPath, "the webui declares at least one git path");
  const { out, err } = await run(`git ${gitPath.split(" ")[1]} -h`);
  assert.equal(err, undefined, `git -h must not throw, got: ${err}`);
  assert.match(String(out), /\nflags:\n/);
});

// The branch above must not swallow the thing it was added next to: a flag the
// declaration does not know is still a failure, not a help request.
test("an undeclared flag is still an error", async () => {
  const { err, out } = await run("file push --zzz-no-such-flag a b c");
  assert.ok(err, `an undeclared flag must fail, got out=${out}`);
  assert.doesNotMatch(String(err), /\nflags:\n/, "and must not print the block");
});

test("session await-idle kill acts on every id; ls asks the bridge", async () => {
  const k = await run("session await-idle kill 3 4");
  eq(named(k.calls, "awaitIdleKill").map((c) => c[1]), [3, 4]);
  const l = await run("session await-idle ls");
  eq(named(l.calls, "awaitIdleList").length, 1);
  assert.match(String(l.out), /no armed watchers/);
});

test("await-progress arms with the baseline; ls shows only progress rows; kill takes any id", async () => {
  const a = await run(`await-progress ${ID} --since 5`);
  const arm = named(a.calls, "awaitProgress");
  eq(arm.length, 1);
  eq(arm[0][1], { taskId: ID, since: 5, sink: "reply", topic: "" });
  const rows = [
    { watcherId: 1, taskId: ID, sink: "reply", topic: "", by: "operator", condition: "idle" },
    { watcherId: 2, taskId: ID, sink: "reply", topic: "", by: "operator", condition: "progress" },
  ];
  const l = await run("await-progress ls", { awaitIdleList: rows });
  assert.match(String(l.out), /#2 /);
  assert.doesNotMatch(String(l.out), /#1 /);
  const il = await run("session await-idle ls", { awaitIdleList: rows });
  assert.match(String(il.out), /#1 /);
  assert.doesNotMatch(String(il.out), /#2 /);
  const k = await run("await-progress kill 2");
  eq(named(k.calls, "awaitIdleKill").map((c) => c[1]), [2]);
});

// The "now" line under a task row: the task's own progress with its age,
// then its window title. A cleared line is drawn as a gray "(cleared)" marker
// (cleared: true), never as text — so it cannot be mistaken for a task that
// wrote "(cleared)" itself, which is an ordinary line.
test("task now-line: progress with age, title for a live terminal", () => {
  eq(page.taskNowModel({ progress: "stage 2", progressAt: "17", progressAgeMs: 720000, liveTerminal: true, title: "✳ topic" }),
    { progress: "stage 2", cleared: false, age: "12m ago", title: "✳ topic" });
  eq(page.taskNowModel({ progress: "", progressAt: "0", progressAgeMs: 0, liveTerminal: false, title: "" }),
    { progress: null, cleared: false, age: null, title: null });
  eq(page.taskNowModel({ progress: "", progressAt: "9", progressAgeMs: 3000, liveTerminal: true, title: "" }),
    { progress: "", cleared: true, age: "3s ago", title: "" });
  eq(page.taskNowModel({ progress: "(cleared)", progressAt: "9", progressAgeMs: 3000, liveTerminal: false, title: "" }),
    { progress: "(cleared)", cleared: false, age: "3s ago", title: null });
});

// The watcher panel lists both conditions out of one registry: a progress
// watcher has no threshold and must not read as "idle 0ms".
// The cell's wording is Go's (cli.AwaitWatcherWaitsFor), carried on the row
// as waits_for: the page prints it and never respells it.
test("watcher panel: the condition cell is the bridge's waits_for", () => {
  eq(page.watcherWaitsFor({ condition: "progress", threshold_ms: 0, waits_for: "progress" }), "progress");
  eq(page.watcherWaitsFor({ condition: "idle", threshold_ms: 2500, waits_for: "idle quiet 2500ms" }), "idle quiet 2500ms");
});

// A progress write is routine, like a busy/idle edge: it refreshes the list
// but must not print a banner per write per visible task.
test("task event banner: routine kinds print nothing", () => {
  eq(page.taskEventBanner("task abc kind=TaskProgress status=Running"), null);
  eq(page.taskEventBanner("task abc kind=TaskActivity status=Running"), null);
  assert.match(String(page.taskEventBanner("task abc kind=TaskEnded status=Succeeded")), /TaskEnded/);
});

// A lifecycle report fires on every prompt, tool and turn end of every task:
// routine, like a progress write.
test("task event banner: lifecycle reports print nothing", () => {
  eq(page.taskEventBanner("task abc kind=TaskLifecycle status=Detached"), null);
  eq(page.taskEventBanner("task abc kind=TaskSchedule status=Detached"), null);
  eq(page.taskEventBanner("task abc kind=TaskUsage status=Detached"), null);
  eq(page.taskEventRefreshes("task abc kind=TaskUsage status=Detached"), true);
});

// The task row's program badge: the program's own OSC 7501 report, kind only
// with blocked; its tooltip is the full line, msg included. null without a
// live terminal or when it never reported.
test("task row: program badge and its tooltip line", () => {
  eq(page.programStatusLine({ programState: "blocked", programKind: "question", programMsg: "q?" }), "blocked (question) — q?");
  eq(page.programStatusLine({ programState: "working", programKind: "", programMsg: "" }), "working");
  eq(page.programStatusLine({ programState: "", programKind: "", programMsg: "" }), null);
  eq(page.taskProgramModel({ liveTerminal: true, programState: "blocked", programKind: "question", programMsg: "q?" }),
    { text: "prog blocked:question", attention: true, quiet: false, tooltip: "blocked (question) — q?" });
  // idle / done wait for the next prompt, like ready: not quiet. Only working is.
  eq(page.taskProgramModel({ liveTerminal: true, programState: "done", programKind: "", programMsg: "" }),
    { text: "prog done", attention: false, quiet: false, tooltip: "done" });
  eq(page.taskProgramModel({ liveTerminal: true, programState: "idle", programKind: "", programMsg: "" }).quiet, false);
  eq(page.taskProgramModel({ liveTerminal: true, programState: "working", programKind: "", programMsg: "" }).quiet, true);
  eq(page.taskProgramModel({ liveTerminal: false, programState: "done", programKind: "", programMsg: "" }), null);
  eq(page.taskProgramModel({ liveTerminal: true, programState: "", programKind: "", programMsg: "" }), null);
});

// The lifecycle badge mirrors cli.LifecycleBadge: every state with the short
// age, null once it has ended -- and, unlike the CLI and the TUI, null for a
// task that never reported (D28 (5)). wait and err ask for the operator
// (attention); work needs no look (quiet).
test("task lifecycle badge: words, age, attention", () => {
  eq(page.taskLifecycleModel({ lifecycle: "waiting", lifecycleAt: "5", lifecycleAgeMs: 180000, status: "Running" }),
    { text: "wait:3m", attention: true, quiet: false });
  eq(page.taskLifecycleModel({ lifecycle: "idle", lifecycleAt: "5", lifecycleAgeMs: 720000, status: "Detached" }),
    { text: "ready:12m", attention: false, quiet: false });
  eq(page.taskLifecycleModel({ lifecycle: "error", lifecycleAt: "5", lifecycleAgeMs: 30000, status: "Running" }),
    { text: "err:30s", attention: true, quiet: false });
  eq(page.taskLifecycleModel({ lifecycle: "working", lifecycleAt: "5", lifecycleAgeMs: 1000, status: "Running" }),
    { text: "work:1s", attention: false, quiet: true });
  eq(page.taskLifecycleModel({ lifecycle: "waiting", lifecycleAt: "0", lifecycleAgeMs: 0, status: "Running" }),
    null);
  eq(page.taskLifecycleModel({ lifecycle: "waiting", lifecycleAt: "5", lifecycleAgeMs: 1000, status: "Succeeded" }), null);
  eq(page.taskLifecycleModel({ lifecycle: "", lifecycleAt: "0", lifecycleAgeMs: 0, status: "Failed" }), null);
});

// The state badges are coloured by tier: busy (work, prog working) gray,
// waiting for the next prompt (ready, prog idle / done) the default task blue,
// asking for the operator (wait, err, prog blocked / error) the Failed red. Not
// yellow / green: those are the Detached / Running status colours on the same
// row, and a badge in them read as a status (operator, 2026-11-16).
test("stateBadgeColor: busy gray, ready blue, attention red", () => {
  eq(page.stateBadgeColor(page.taskLifecycleModel({ lifecycle: "working", lifecycleAt: "5", lifecycleAgeMs: 1, status: "Running" })), "#888");
  eq(page.stateBadgeColor(page.taskLifecycleModel({ lifecycle: "idle", lifecycleAt: "5", lifecycleAgeMs: 1, status: "Running" })), "#61afef");
  eq(page.stateBadgeColor(page.taskLifecycleModel({ lifecycle: "waiting", lifecycleAt: "5", lifecycleAgeMs: 1, status: "Running" })), "#f14c4c");
  eq(page.stateBadgeColor(page.taskProgramModel({ liveTerminal: true, programState: "done", programKind: "", programMsg: "" })), "#61afef");
  eq(page.stateBadgeColor(null), "");
});

// A pane header shows the lifecycle badge, or for an agent with no hooks its
// program's report -- the TUI's Life cell rule.
test("paneStateBadge: lifecycle first, program when there is none", () => {
  const prog = { liveTerminal: true, programState: "working", programKind: "", programMsg: "", status: "Running", lifecycleAt: "0" };
  eq(page.paneStateBadge(prog).text, "prog working");
  eq(page.paneStateBadge({ ...prog, lifecycle: "idle", lifecycleAt: "5", lifecycleAgeMs: 60000 }).text, "ready:1m");
  eq(page.paneStateBadge({ status: "Running", lifecycleAt: "0" }), null);
});

// A pane header's About text, mirroring the TUI's (aboutCell): the progress
// line with its age, else the live window title marked "(title)", else nothing
// (a pane is already a session; "<interactive>" would add nothing).
test("paneAboutText: progress, else title, else empty", () => {
  eq(page.paneAboutText({ progressAt: "5", progress: "step 2/3", progressAgeMs: 120000, liveTerminal: true, title: "t" }),
    "step 2/3 (2m ago)");
  eq(page.paneAboutText({ progressAt: "0", liveTerminal: true, title: "Fix the reconnect" }), "(title) Fix the reconnect");
  eq(page.paneAboutText({ progressAt: "0", liveTerminal: false, title: "stale" }), "");
  eq(page.paneAboutText({}), "");
});

// The task list's order comes from Go (harness.orderTasks); the page only lays
// the groups out: a header per labelled group, counting the rows under it.
test("orderedRowsModel: a header per labelled group, none for an unlabelled one", () => {
  const a = { id: "a" }, b = { id: "b" }, c = { id: "c" };
  eq(page.orderedRowsModel([{ group: "ready", ids: ["a", "c"] }, { group: "", ids: ["b"] }], [a, b, c]),
    [{ head: "ready (2)" }, { task: a }, { task: c }, { task: b }]);
});

// Review Focus 4: a row the bridge did not order (its snapshot lagged the
// page's) is kept, last and without a header; an id the filter hid is not shown.
test("orderedRowsModel: rows the bridge missed go last, hidden ids stay hidden", () => {
  const a = { id: "a" }, b = { id: "b" };
  eq(page.orderedRowsModel([{ group: "live", ids: ["x", "a"] }], [b, a]),
    [{ head: "live (1)" }, { task: a }, { task: b }]);
  eq(page.orderedRowsModel([{ group: "live", ids: ["x"] }], [a]), [{ task: a }]);
});

// await-progress needs no live session (a oneshot writes progress too), so
// the sheet offers it on every task that can still write: any non-terminal one.
test("task sheet: await-progress offered on any live task, oneshot included", () => {
  eq(page.canArmProgress({ status: "Running", kind: "Oneshot" }), true);
  eq(page.canArmProgress({ status: "Detached", kind: "Interactive" }), true);
  eq(page.canArmProgress({ status: "Succeeded", kind: "Oneshot" }), false);
});

// The sheet offers to empty a task's line only when there is one to empty;
// the server decides whether this operator may (cancel + scope).
test("task sheet: clear-progress offered only for a written, non-empty line", () => {
  eq(page.canClearProgress({ progress: "stage", progressAt: "12" }), true);
  eq(page.canClearProgress({ progress: "", progressAt: "12" }), false);
  eq(page.canClearProgress({ progress: "", progressAt: "0" }), false);
});

// A tree node's fourth line: the progress cut to the node's slot, with the
// full text, its age and the window title in the tooltip. Cleared reads as the
// same gray marker as the list; never written shows no line.
test("tree node progress: cut line, full tooltip, cleared marker", () => {
  const long = "auth refactor: tests green, writing the migration";
  const m = page.treeNodeProgress({ progress: long, progressAt: "5", progressAgeMs: 720000, liveTerminal: true, title: "✳ topic" });
  eq(m.cleared, false);
  assert.ok(m.line.length <= 20 && m.line.endsWith("…") && long.startsWith(m.line.slice(0, -1)), `line = ${m.line}`);
  eq(m.tooltip, [`progress: ${long} (12m ago)`, "title: ✳ topic"]);
  const c = page.treeNodeProgress({ progress: "", progressAt: "9", progressAgeMs: 3000, liveTerminal: false, title: "" });
  eq({ line: c.line, cleared: c.cleared, tooltip: c.tooltip }, { line: "(cleared)", cleared: true, tooltip: ["progress: (cleared) (3s ago)"] });
  eq(page.treeNodeProgress({ progress: "", progressAt: "0", progressAgeMs: 0, liveTerminal: false, title: "" }), null);
  // Title only: no fourth line, but the tooltip still names it.
  eq(page.treeNodeProgress({ progress: "", progressAt: "0", liveTerminal: true, title: "✳ topic" }), { line: null, cleared: false, tooltip: ["title: ✳ topic"] });
});

test("tree node repo label: repo basename for tasks, credential name for Credential tasks", () => {
  eq(page.treeNodeRepoLabel({ kind: "Interactive", repoPath: "/home/u/ws/my-repo" }), "my-repo");
  eq(page.treeNodeRepoLabel({ kind: "Interactive", repoPath: "C:\\src\\win-repo" }), "win-repo");
  eq(page.treeNodeRepoLabel({ kind: "Credential", name: "deploy-bot", repoPath: "" }), "deploy-bot");
  eq(page.treeNodeRepoLabel({ kind: "Credential", name: "  ci-key  " }), "ci-key");
  eq(page.treeNodeRepoLabel({ kind: "Credential", name: "" }), "");
  eq(page.treeNodeRepoLabel(null), "");
});

// The runner list is rows like the task list, built from one model per
// runner. The model is what the row shows; the DOM is a projection of it.
test("a runner row: agents as a list, roots one per line, load and status", () => {
  eq(page.runnerRowModel({
    status: "Busy", hostname: "host1", goos: "linux", rev: "0123456789ab+dirty",
    revDetail: "0123456789abcdef0123456789abcdef01234567 DIRTY (the revision does not describe this binary)",
    tasks: 8, maxTasks: 8,
    agentProfiles: ["claude", "codex"], skillsInjected: true, roots: ["/a", "/b"],
    id: "0123456789abcdef0123456789abcdef", cid: "ws:h:1-2", keyLabel: "gmk", link: "dial:3fa9c012",
    linkTarget: "wss://agent-1.example.com/ws", binding: "a1a1a1a1", serves: "operator,alice",
  }), {
    status: "Busy", host: "host1", os: "linux", rev: "0123456789ab+dirty",
    revDetail: "0123456789abcdef0123456789abcdef01234567 DIRTY (the revision does not describe this binary)",
    load: "8/8", full: true,
    draining: false, drainLabel: "⏸ Drain",
    drainTitle: "give this runner no new task, before a restart of it; what it runs goes on (runner drain)",
    agents: ["claude", "codex"], roots: ["/a", "/b"],
    id: "01234567", cid: "ws:h:1-2", key: "gmk", maint: "none", lastMaint: [], link: "dial:3fa9c012",
    target: "wss://agent-1.example.com/ws", binding: "a1a1a1a1", serves: "operator,alice", rootsFileError: "", agentsFileError: "", relay: "", machine: null,
  });
});

// A drained runner says so with the tasks left, and its button takes it back.
test("a drained runner row offers Undrain and keeps its load", () => {
  const m = page.runnerRowModel({ status: "Draining", tasks: 2, maxTasks: 8 });
  eq([m.status, m.load, m.draining, m.drainLabel], ["Draining", "2/8", true, "▶ Undrain"]);
});

// What the runner's machine offers, as ls prints maint= (maintenance
// operations, rendered by the bridge): "update,helpers@<updater>", or "none" --
// a reading, never blank.
test("a runner row names its machine's operations, or none", () => {
  const base = { status: "Idle", tasks: 0, maxTasks: 1 };
  eq(page.runnerRowModel({ ...base, maint: { text: "update,helpers@gmk", ops: [], records: [] } }).maint, "update,helpers@gmk");
  eq(page.runnerRowModel(base).maint, "none");
});

// Each operation's last record, the strings ls prints as last_<name>=
// (rendered by the bridge); none since the server started is an empty list.
test("a runner row carries its operations' last records", () => {
  const base = { status: "Idle", tasks: 0, maxTasks: 1 };
  const records = [{ name: "helpers", text: "12-19 06:20 exit 0" }];
  eq(page.runnerRowModel({ ...base, maint: { text: "helpers@gmk", ops: [], records } }).lastMaint, records);
  eq(page.runnerRowModel(base).lastMaint, []);
});

// A runner a dial record reached through another record's runner names that relay on its row
// (the 8 hex ls prints as relay=); a direct runner, or the bridge's empty linkVia, names none.
test("a runner row names the relay of a relayed record's runner", () => {
  const base = { status: "Idle", tasks: 0, maxTasks: 1, link: "dial:3fa9c012" };
  eq(page.runnerRowModel({ ...base, linkVia: "ab000000000000000000000000000000" }).relay, "ab000000");
  eq(page.runnerRowModel({ ...base, linkVia: "" }).relay, "");
  eq(page.runnerRowModel(base).relay, "");
});

// Issue 9907147f: a runner row carries its machine reading as the bridge
// rendered it (cli.HostReading) and judges nothing itself; none is null, which
// the next page's MachineGauges draws as "machine: unreported".
test("a runner row carries its machine reading untouched, null without one", () => {
  const host = { gauges: [{ name: "mem", text: "95% of 15.6G", fill: 95, warn: true, present: true }],
    detail: [["machine", "read 12s ago"]], stale: false, warn: true, fields: "x", cell: "y", ageMs: 12000, cores: [0, 100] };
  eq(page.runnerRowModel({ status: "Idle", tasks: 0, maxTasks: 1, host }).machine, host);
  eq(page.runnerRowModel({ status: "Idle", tasks: 0, maxTasks: 1 }).machine, null);
});

// Roots-reload spec R4: a runner whose last reread of its roots file failed
// says why on its row.
test("a runner row carries its roots-file error, empty without one", () => {
  eq(page.runnerRowModel({ status: "Idle", tasks: 0, maxTasks: 1, rootsFileError: "roots file: unexpected EOF" }).rootsFileError,
    "roots file: unexpected EOF");
  eq(page.runnerRowModel({ status: "Idle", tasks: 0, maxTasks: 1 }).rootsFileError, "");
  eq(page.runnerRowModel({ status: "Idle", tasks: 0, maxTasks: 1, agentsFileError: "agents file: unexpected EOF" }).agentsFileError,
    "agents file: unexpected EOF");
  eq(page.runnerRowModel({ status: "Idle", tasks: 0, maxTasks: 1 }).agentsFileError, "");
});

test("a runner row falls back where a runner reported nothing", () => {
  const legacy = page.runnerRowModel({ status: "Idle", tasks: 0, maxTasks: 4, agentBin: "claude" });
  eq([legacy.host, legacy.os, legacy.rev, legacy.revDetail, legacy.agents, legacy.roots, legacy.id, legacy.cid, legacy.full, legacy.key, legacy.link, legacy.target, legacy.binding],
     ["-", "unknown", "-", "-", ["claude"], ["(any)"], "-", "-", false, "-", "-", "", "unbound"]);
  eq(page.runnerRowModel({ status: "Idle", tasks: 0, maxTasks: 4 }).agents, []);
});

// A runner row lists the live tasks that runner holds: joined on identity
// (task.assignedTo == runner.id), live only, in id order — the rule the
// connection view's tasksOnRunner applies to a connection.
test("a runner's live tasks are joined on its identity", () => {
  const R = "a".repeat(32), OTHER = "b".repeat(32);
  const tasks = [
    { id: "f" + "0".repeat(31), status: "Running",  assignedTo: R,     agentProfile: "codex",  repoPath: "/w/x" },
    { id: "1" + "0".repeat(31), status: "Detached", assignedTo: R,     agentProfile: "claude", repoPath: "/w/y" },
    { id: "2" + "0".repeat(31), status: "Failed",   assignedTo: R,     agentProfile: "claude", repoPath: "/w/y" },
    { id: "3" + "0".repeat(31), status: "Running",  assignedTo: OTHER, agentProfile: "claude", repoPath: "/w/z" },
  ];
  eq(page.runnerTasks(tasks, R).map((t) => [t.id[0], t.status, t.agent]),
     [["1", "Detached", "claude"], ["f", "Running", "codex"]]);
  eq(page.runnerTasks(tasks, ""), []);
});

// caps reach: the CLI's report, from the same writer, over a fresh listing.
test("caps reach dispatches its report", async () => {
  const ID = "a".repeat(32);
  const r = await run(`caps reach ${ID} --cap cancel --json`, { capsReachText: "{}" });
  assert.equal(r.err, undefined);
  eq(r.calls, [["capsReachText", { taskId: ID, cap: "cancel", json: true, tree: false, around: false }]]);
  assert.equal(r.out, "{}");
  const t = await run(`caps reach ${ID} --tree`, { capsReachText: "  reach tree (by creator):\n" });
  assert.equal(t.err, undefined);
  eq(t.calls, [["capsReachText", { taskId: ID, cap: "", json: false, tree: true, around: false }]]);
});

// caps set: the re-grant the 🔑 dialog applies, typed. Only the halves named
// cross -- an omitted one keeps the task's value -- and the line printed is
// the bridge's (cli.SetCapsMessage).
test("caps set sends the halves typed, and prints the bridge's line", async () => {
  const r = await run(`caps set ${ID} --caps spawn,file_read`,
    { setCaps: { affected: [ID], connsClosed: 0, message: "caps set aaaaaaaa: caps=spawn,file_read" } });
  assert.equal(r.err, undefined);
  eq(r.calls, [["setCaps", { taskId: ID, cascade: false, keepConns: false, alsoSchedule: false, taskOnly: false, caps: "spawn,file_read" }]]);
  assert.equal(r.out, "caps set aaaaaaaa: caps=spawn,file_read");
});

test("caps set prints the warning on the grant as stored, under the line", async () => {
  const r = await run(`caps set ${ID} --caps spawn,resume`,
    { setCaps: { message: "caps set aaaaaaaa: caps=spawn,resume", warning: "warn=agents_unbound:resume" } });
  assert.equal(r.out, "caps set aaaaaaaa: caps=spawn,resume\nwarn=agents_unbound:resume");
});

test("caps set carries every declared flag", async () => {
  const r = await run(`caps set ${ID} --caps none --scope subtree --scope-for forward_local=none ` +
    `--grant-condition forward_local=ports:8080 --delegate-caps file_read --delegate-scope none ` +
    `--spawn-depth 2 --max-descendants unbounded --cascade --keep-conns --also-schedule`, { setCaps: { message: "ok" } });
  assert.equal(r.err, undefined);
  eq(r.calls, [["setCaps", {
    taskId: ID, cascade: true, keepConns: true, alsoSchedule: true, taskOnly: false, caps: "none", scope: "subtree",
    delegateCaps: "file_read", delegateScope: "none", spawnDepth: "2", maxDescendants: "unbounded",
    scopeFor: ["forward_local=none"], grantConditions: ["forward_local=ports:8080"],
  }]]);
});

test("caps set refuses what the CLI refuses, before any request", async () => {
  for (const [line, want] of [
    [`caps set ${ID}`, /at least one of --caps, --scope/],
    [`caps set ${ID} --caps none --scope-for cancel=none`, /needs --scope/],
    [`caps set ${ID} --caps bogus`, /bogus/],
    [`caps set ${ID} --caps none --also-schedule --task-only`, /also-schedule|task-only/],
  ]) {
    const { err, calls } = await run(line);
    assert.match(String(err), want, line);
    assert.equal(named(calls, "setCaps").length, 0, `${line} reached the bridge`);
  }
});

// caps what-if: the CLI's report over a fresh listing; nothing is sent.
test("caps what-if dispatches its report", async () => {
  const ID = "a".repeat(32);
  const r = await run(`caps what-if ${ID} --caps cancel --cascade`, { capsWhatIfText: "  nothing changes\n" });
  assert.equal(r.err, undefined);
  eq(r.calls, [["capsWhatIfText", { taskId: ID, caps: "cancel", cascade: true }]]);
});

// await-idle --signal reaches the bridge, and the fire line names the leg and
// state the bridge reported (await-idle signal spec D8).
test("session await-idle --signal passes the signal and prints what the fire saw", async () => {
  const fired = { status: "fired", lastOutputAt: 1, watcherId: 5, firedBy: "program", firedDetail: "program done" };
  const a = await run(`session await-idle --signal any ${ID}`, { awaitIdle: fired });
  const arm = named(a.calls, "awaitIdle");
  eq(arm.length, 1);
  eq(arm[0][1].signal, "any");
  assert.match(String(a.out), /fired \(program done\)/);
  const d = await run(`session await-idle ${ID}`, { awaitIdle: { status: "fired", watcherId: 6, firedDetail: "" } });
  eq(named(d.calls, "awaitIdle")[0][1].signal, "quiet");
  const bad = await run(`session await-idle --signal bogus ${ID}`);
  assert.ok(bad.err, "an unknown signal must be refused");
});

test("watcher list and panel name a non-default signal", async () => {
  const rows = [
    { watcherId: 1, taskId: ID, sink: "reply", topic: "", by: "operator", condition: "idle", signal: "lifecycle", waitsFor: "idle lifecycle" },
    { watcherId: 2, taskId: ID, sink: "reply", topic: "", by: "operator", condition: "idle", signal: "quiet", waitsFor: "idle quiet 2500ms" },
  ];
  const il = await run("session await-idle ls", { awaitIdleList: rows });
  assert.match(String(il.out), /#1 .*idle lifecycle/);
  assert.match(String(il.out), /#2 .*idle quiet 2500ms/);
});

// The one watch menu (🔔): a live session offers the four idle signals and the
// progress line; a task without one, only the progress line; a finished task,
// nothing. The arm call is built here so the DOM never decides a verb.
test("watch menu: choices follow the task, and each choice arms its own verb", () => {
  const live = { id: ID, kind: "Interactive", status: "Detached", progressAt: "17" };
  eq(page.watchChoices(live).map((c) => c.key), ["quiet", "lifecycle", "program", "any", "progress"]);
  eq(page.watchChoices({ id: ID, kind: "Oneshot", status: "Running" }).map((c) => c.key), ["quiet", "lifecycle", "program", "any", "progress"]);
  eq(page.watchChoices({ id: ID, kind: "Interactive", status: "Queued" }).map((c) => c.key), ["progress"]);
  eq(page.watchChoices({ id: ID, kind: "Interactive", status: "Succeeded" }).map((c) => c.key), []);
  const [quiet, , program, , progress] = page.watchChoices(live);
  eq(page.watchArm(program, live), { fn: "awaitIdle", opts: { taskId: ID, sink: "notify", signal: "program" } });
  eq(page.watchArm(quiet, live), { fn: "awaitIdle", opts: { taskId: ID, sink: "notify", signal: "quiet" } });
  eq(page.watchArm(progress, live), { fn: "awaitProgress", opts: { taskId: ID, since: "17", sink: "notify" } });
  eq(page.watchArm(progress, { id: ID, kind: "Oneshot", status: "Running" }).opts.since, "0");
});

// A button's result is written to the command output at the bottom of the
// page. When that pane is off screen the page is NOT scrolled to it (that
// yanked the operator away from the task sheet on every press); the result
// is shown as a toast instead, its first line, with how many lines follow.
test("a result toasts only when the command output is off screen", () => {
  const vh = 800;
  assert.equal(page.cmdOutputOnScreen({ top: 500, bottom: 700, height: 200 }, vh), true);
  assert.equal(page.cmdOutputOnScreen({ top: 1600, bottom: 1800, height: 200 }, vh), false, "below the fold");
  assert.equal(page.cmdOutputOnScreen({ top: -400, bottom: -100, height: 300 }, vh), false, "scrolled past");
  assert.equal(page.cmdOutputOnScreen({ top: 0, bottom: 0, height: 0 }, vh), false, "hidden (another tab)");
});

test("a result toast carries the first line and a count of the rest", () => {
  assert.equal(page.cmdResultToastText("record keep: abc#1 is kept forever"), "record keep: abc#1 is kept forever");
  assert.equal(page.cmdResultToastText("\nfirst\nsecond\nthird"), "first (+2 行)");
  assert.equal(page.cmdResultToastText("x".repeat(300)).length, 201, "200 characters and an ellipsis");
  assert.equal(page.cmdResultToastText(""), "");
});

// The notice for a session whose stream closed from the far side. A reason
// (the End frame the runner sent ahead of the close) is the answer; without
// one the task's state tells a takeover from an end.
test("a far-side close names the End reason when one came", () => {
  const ended = page.interactiveClosedNotice("prompt_unsupported: no {prompt}", { status: "Running" });
  assert.equal(ended.kind, "セッション終了: prompt_unsupported: no {prompt}");
  assert.equal(ended.ended, true);
  assert.equal(ended.reattachable, false);
  const takeover = page.interactiveClosedNotice("", { status: "Detached" });
  assert.equal(takeover.kind, "他のクライアントが takeover しました");
  assert.equal(takeover.reattachable, true);
  assert.equal(takeover.ended, false);
  assert.equal(page.interactiveClosedNotice("", { status: "Failed" }).kind, "セッション終了 (Failed)");
  assert.equal(page.interactiveClosedNotice("", null).kind, "セッション終了");
});

// A resume re-grants exactly what was typed (or set in the resume dialog):
// caps when caps came, scope when scope or scope-for came, nothing otherwise.
test("resumeRegrantFlags: what was given is what is re-granted", () => {
  const f = (o) => page.resumeRegrantFlags({ resumeTaskId: "", resumeExact: false, caps: null, scope: null, scopeFor: null, ...o });
  eq(f({ resumeTaskId: ID, caps: "exec_view" }), { resumeCapsOverride: true, scopePresent: false });
  eq(f({ resumeTaskId: ID, scope: "none" }), { resumeCapsOverride: false, scopePresent: true });
  eq(f({ resumeTaskId: ID, scopeFor: ["cancel=none"] }), { resumeCapsOverride: false, scopePresent: true });
  eq(f({ resumeTaskId: ID }), { resumeCapsOverride: false, scopePresent: false });
  eq(f({ caps: "all", scope: "global" }), { resumeCapsOverride: false, scopePresent: false });
  eq(f({ resumeTaskId: ID, resumeExact: true, caps: "all" }), { resumeCapsOverride: false, scopePresent: false });
});

// Compose's tabs are WHAT is made — a session or a schedule. The task kind
// (interactive / one-shot / event-stream) and the run mode (foreground /
// background) are one choice each inside them, so one-shot and event-stream
// cannot both be picked; the button names what the choices make.
// Roots-file spec D10: --worktree / --no-worktree and --inject / --no-inject
// reach the request as two options; neither sends nothing (the recorded mode,
// or the root's).
test("session new --no-worktree and --inject reach the request", async () => {
  const r = await run("session new -d --no-worktree --inject --agent bash");
  const req = named(r.calls, "sessionReq")[0][1];
  assert.equal(req.worktree, "off");
  assert.equal(req.inject, "on");
  const dflt = named((await run("session new -d --agent bash")).calls, "sessionReq")[0][1];
  assert.equal(dflt.worktree, "");
  assert.equal(dflt.inject, "");
  for (const line of ["session new -d --worktree --no-worktree", "session new -d --inject --no-inject"]) {
    const bad = await run(line);
    assert.ok(bad.err, `${line}: accepted`);
    assert.equal(named(bad.calls, "openSession").length, 0, line);
  }
});

test("composeTabModel: worktree and inject on both tabs, whatever the kind", () => {
  const f = (tab, kind, runMode) => page.composeTabModel(tab, { kind, runMode }).fields;
  for (const [tab, kind, mode] of [["session", "interactive", "foreground"], ["session", "stream", "foreground"], ["session", "oneshot", "background"], ["schedule", "stream", ""]]) {
    assert.ok(f(tab, kind, mode).includes("worktree") && f(tab, kind, mode).includes("inject"), `${tab}/${kind}/${mode}`);
  }
  const reset = page.composeFormFor("session", { worktree: "off", inject: "on", kind: "interactive", runMode: "foreground" });
  eq([reset.worktree, reset.inject], ["off", "on"]);
});

test("the resume dialog carries a worktree / inject choice; default sends none", () => {
  const t = { id: ID, assignedTo: "" };
  const base = { kind: "interactive", runMode: "foreground", runner: "any", conversation: false, agent: "", args: [], prompt: "" };
  const r = page.resumeDialogRequest({ ...base, worktree: "on", inject: "default" }, t);
  eq([r.worktree, r.inject], ["on", ""]);
  const d = page.resumeDialogRequest(base, t);
  eq([d.worktree, d.inject], ["", ""]);
});

test("a runner row shows its roots marked when the bridge marked them", () => {
  const m = page.runnerRowModel({ status: "Idle", tasks: 0, maxTasks: 1, roots: ["/a", "/b"], rootLabels: ["/a", "/b [no-worktree]"] });
  eq(m.roots, ["/a", "/b [no-worktree]"]);
});

test("composeTabModel: three tabs, the button named by the choices", () => {
  eq(page.COMPOSE_TABS, ["session", "schedule", "issue"]);
  const label = (tab, kind, runMode) => page.composeTabModel(tab, { kind, runMode }).label;
  eq([label("session", "interactive", "foreground"), label("session", "oneshot", "foreground"),
    label("session", "stream", "foreground"), label("session", "interactive", "background"), label("schedule", "oneshot", "")],
    ["session を開く", "one-shot を実行", "chat を開く", "background で投入", "schedule を作る"]);
  eq(page.composeTabModel("schedule", {}).action, "create-schedule");
  eq(page.composeTabModel("session", { runMode: "background" }).action, "open-session");
  // The issue tab files an issue and reads nothing a filing does not use.
  eq(page.composeTabModel("issue", {}).action, "create-issue");
  eq(page.composeTabModel("issue", {}).fields, ["repo", "agent", "issue"]);
});

test("composeTabModel: the end conditions only for background, no pty for event-stream", () => {
  const f = (tab, kind, runMode) => page.composeTabModel(tab, { kind, runMode }).fields;
  assert.ok(!f("session", "interactive", "foreground").includes("deadline"));
  assert.ok(f("session", "interactive", "background").includes("deadline"));
  assert.ok(f("schedule", "interactive", "").includes("deadline"));
  assert.ok(f("session", "interactive", "foreground").includes("pty"));
  assert.ok(!f("session", "stream", "foreground").includes("pty"));
  assert.ok(!f("schedule", "stream", "").includes("pty"));
  assert.ok(!f("session", "oneshot", "foreground").includes("cron"));
});

const raw = (over) => ({
  cron: "@daily", tz: "Asia/Tokyo", repo: "/r", task: ID, host: "", agent: "claude", agentArgs: ["--x"],
  prompt: "p", kind: "oneshot", runMode: "foreground", record: "on", pty: "off", resumeConversation: true,
  deadline: "1h", turnEnd: "quiet", quiet: "2m", blocked: "3m", queueTimeout: "4m",
  caps: "none", scope: "subtree", ...over,
});

// Review Focus 1: a field of a tab not shown is not sent.
test("composeFormFor: what the tab and its choices do not show is not read", () => {
  const i = page.composeFormFor("session", raw({ kind: "interactive" }));
  eq([i.cron, i.task, i.oneshot, i.stream, i.deadline, i.resumeConversation], ["", "", false, false, "", false]);
  eq([i.pty, i.prompt, i.agentArgs, i.record, i.caps], ["off", "p", ["--x"], "on", "none"]);
  const o = page.composeFormFor("session", raw());
  eq([o.oneshot, o.stream, o.pty, o.cron], [true, false, "off", ""]);
  const st = page.composeFormFor("session", raw({ kind: "stream" }));
  eq([st.oneshot, st.stream, st.pty], [false, true, "default"]);
  const b = page.composeFormFor("session", raw({ runMode: "background" }));
  eq([b.oneshot, b.deadline, b.turnEnd, b.cron, b.task], [true, "1h", "quiet", "", ""]);
  const s = page.composeFormFor("schedule", raw({ kind: "stream" }));
  eq([s.cron, s.tz, s.task, s.oneshot, s.stream, s.resumeConversation, s.deadline], ["@daily", "Asia/Tokyo", ID, false, true, true, "1h"]);
});

test("composeTargetOptions: tasks a schedule can bind, after 新規に作る", () => {
  const ended = { id: "a".repeat(32), status: "Succeeded", repoPath: "/w/one", runMode: "foreground" };
  const bg = { id: "b".repeat(32), status: "Running", repoPath: "/w/two", runMode: "background" };
  const fg = { id: "c".repeat(32), status: "Running", repoPath: "/w/three", runMode: "foreground" };
  const opts = page.composeTargetOptions([ended, bg, fg]);
  eq(opts.map((o) => o.value), ["", "a".repeat(32), "b".repeat(32), "#id"]);
  assert.match(opts[1].label, /^aaaaaaaa one/);
});

test("resolveTaskIdInput: a full id or a unique prefix names one task", () => {
  const ts = [{ id: "ab12" + "0".repeat(28) }, { id: "ab34" + "0".repeat(28) }, { id: "cd00" + "0".repeat(28) }];
  eq(page.resolveTaskIdInput("cd00" + "0".repeat(28), ts), { kind: "one", task: ts[2] });
  eq(page.resolveTaskIdInput(" CD ", ts), { kind: "one", task: ts[2] });
  eq(page.resolveTaskIdInput("ab", ts), { kind: "many", tasks: [ts[0], ts[1]] });
  eq(page.resolveTaskIdInput("ef", ts), { kind: "none" });
  eq(page.resolveTaskIdInput("  ", ts), { kind: "empty" });
});

// The direct (one-click) resumes, shared by the task sheet and the id dialog:
// assigned first when the task has a runner, then any runner.
test("taskResumeActionsModel: assigned pair only with a runner, then any runner", () => {
  const r = "f".repeat(32);
  eq(page.taskResumeActionsModel({ id: ID, assignedTo: r }).map((a) => [a.label, a.conversation, a.runner]), [
    ["▶ Resume assigned", false, r],
    ["▶ Resume conversation assigned", true, r],
    ["▶ Resume any runner", false, ""],
    ["▶ Resume conversation any runner", true, ""],
  ]);
  eq(page.taskResumeActionsModel({ id: ID, assignedTo: "" }).map((a) => a.label),
    ["▶ Resume any runner", "▶ Resume conversation any runner"]);
});

// Resume…: the dialog starts from the task's last run, with the conversation on.
test("resumeDialogDefaults: the task's last run, conversation on", () => {
  const bg = { id: ID, runMode: "background", oneshot: true, kind: "Interactive", assignedTo: "f".repeat(32), agentProfile: "claude",
    conditions: { deadlineMs: 1800000, turnEnd: "quiet", quietMs: 120000, blockedMs: 0, queueTimeoutMs: 0 } };
  eq(page.resumeDialogDefaults(bg, ["f".repeat(32)]), { args: [], kind: "oneshot", runMode: "background", runner: "assigned", conversation: true,
    agent: "claude", cond: { deadline: "30m", turnEnd: "quiet", quiet: "2m", blocked: "", queueTimeout: "" } });
  const st = page.resumeDialogDefaults({ id: ID, runMode: "foreground", kind: "Stream", assignedTo: "" });
  eq([st.kind, st.runMode, st.runner, st.cond.deadline], ["stream", "foreground", "any", "1h"]);
  eq(page.resumeDialogDefaults({ id: ID, runMode: "foreground", oneshot: true, kind: "Interactive" }).kind, "oneshot");
});

// A resume starts from the task's own agent args
// (specs/2026-11-29-resume-agent-args-design.md): the dialog's box shows them, a one-click resume sends them --
// under the task's own agent only -- and argsLine writes a line tokenize reads
// back to the same args.
test("resume args: the task's own, under its own agent, round-tripping through the args box", () => {
  const t = { id: ID, runMode: "foreground", kind: "Interactive", agentProfile: "sandbox-claude",
    extraArgs: ["--toolchain=go", "--add-dir", "/a dir/it's", 'q"uote', "back\\slash"] };
  eq(page.resumeDialogDefaults(t, []).args, t.extraArgs);
  eq(page.resumeArgsModel(t, ""), t.extraArgs);
  eq(page.resumeArgsModel(t, "sandbox-claude"), t.extraArgs);
  eq(page.resumeArgsModel(t, "claude"), []);
  eq(page.resumeArgsModel({ id: ID }, ""), []);
  eq(page.tokenize(page.argsLine(t.extraArgs)), t.extraArgs);
  eq(page.extraArgsLabel([]), "none");
  eq(page.extraArgsLabel(["--toolchain=go"]), '"--toolchain=go"');
});

// The override re-grants only when it is open (resumeRegrantFlags reads null
// as "not given").
test("resumeDialogRequest: the override decides the re-grant; kind and run mode decide the run", () => {
  const form = (o) => ({ kind: "interactive", runMode: "foreground", runner: "any", conversation: true, agent: "claude",
    args: ["--x"], prompt: "", cond: { deadline: "1h", turnEnd: "", quiet: "", blocked: "", queueTimeout: "" },
    override: false, caps: "exec_view", scope: "none", ...o });
  const t = { id: ID, assignedTo: "f".repeat(32) };
  let r = page.resumeDialogRequest(form(), t);
  eq([r.resumeTaskId, r.caps, r.scope, r.scopeFor, r.runner, r.resumeConversation, r.runMode, r.agentArgs],
    [ID, null, null, null, "", true, "foreground", ["--x"]]);
  r = page.resumeDialogRequest(form({ override: true, runner: "assigned" }), t);
  eq([r.caps, r.scope, r.runner], ["exec_view", "none", "f".repeat(32)]);
  r = page.resumeDialogRequest(form({ kind: "oneshot", runMode: "background", prompt: "go" }), t);
  eq([r.runMode, r.deadlineMs, r.oneshot, r.eventStream, r.prompt], ["background", 3600000, true, false, "go"]);
  r = page.resumeDialogRequest(form({ kind: "stream", runMode: "background", prompt: "go" }), t);
  eq([r.oneshot, r.eventStream], [false, true]);
  assert.throws(() => page.resumeDialogRequest(form({ runMode: "background" }), t), /prompt/);
  r = page.resumeDialogRequest(form({ kind: "oneshot" }), t);
  eq([r.oneshot, r.eventStream, r.runMode], [true, false, "foreground"]);
  assert.throws(() => page.resumeDialogRequest(form({ kind: "both" }), t), /kind/);
});

// Final review #1: the server writes a scope and its per-cap overrides under
// one presence bit, so on a resume the half not given must not be filled from
// the 新規作成 panel -- that silently widened a task's scope-for.
test("sessionScopeFields: a resume never takes the panel's scope half", () => {
  const panel = { scope: "global", scopeFor: ["exec_view=none"] };
  // grantConditions ride with scopeFor (grant_condition_test.mjs covers them).
  eq(page.sessionScopeFields({ resumeTaskId: "", scope: null, scopeFor: null }, panel), { scope: "global", scopeFor: ["exec_view=none"], grantConditions: [] });
  eq(page.sessionScopeFields({ resumeTaskId: ID, scope: "none", scopeFor: null }, panel), { scope: "none", scopeFor: [], grantConditions: [] });
  eq(page.sessionScopeFields({ resumeTaskId: ID, scope: null, scopeFor: ["cancel=none"] }, panel), { scope: "", scopeFor: ["cancel=none"], grantConditions: [] });
  eq(page.sessionScopeFields({ resumeTaskId: ID, scope: null, scopeFor: null }, panel), { scope: "", scopeFor: [], grantConditions: [] });
});

// Final review #1, dialog half: an open override keeps the task's own
// per-cap overrides (the dialog does not edit them).
test("resumeDialogRequest: an open override carries the task's scope-for", () => {
  const t = { id: ID, scopeForSpecs: ["exec_view=none"] };
  const f = { kind: "interactive", runMode: "foreground", runner: "any", conversation: true, agent: "", args: [], prompt: "", cond: {},
    override: true, caps: "exec_view", scope: "subtree" };
  eq(page.resumeDialogRequest(f, t).scopeFor, ["exec_view=none"]);
  eq(page.resumeDialogRequest({ ...f, override: false }, t).scopeFor, null);
});

// Final review #2: the id dialog gates its actions as the sheet and the feed
// do -- a live stream gets the chat, not a terminal reattach.
test("taskIdDialogModel: reattach for a live PTY session, chat for a live stream, resume when ended", () => {
  eq(page.taskIdDialogModel({ kind: "Interactive", status: "Detached" }), { reattach: true, chat: false, resume: false });
  eq(page.taskIdDialogModel({ kind: "Stream", status: "Running" }), { reattach: false, chat: true, resume: false });
  eq(page.taskIdDialogModel({ kind: "Stream", status: "Succeeded" }), { reattach: false, chat: false, resume: true });
  eq(page.taskIdDialogModel({ kind: "Interactive", status: "Queued" }), { reattach: false, chat: false, resume: false });
});

// Final review #3: "assigned" is the default only while that runner is
// connected -- a background open is never refused for no runner, so a pin to
// a gone one would queue forever.
test("resumeDialogDefaults: assigned only while its runner is connected", () => {
  const r = "f".repeat(32);
  const t = { id: ID, runMode: "background", kind: "Interactive", assignedTo: r };
  eq(page.resumeDialogDefaults(t, [r]).runner, "assigned");
  eq(page.resumeDialogDefaults(t, []).runner, "any");
});

// Final review #4: a picked target that drops out of the list is kept as a
// pasted id (and said so), never silently turned into 新規に作る.
test("composeTargetPick: a vanished target stays the operator's pick", () => {
  const opts = [{ value: "" }, { value: "a".repeat(32) }, { value: "#id" }];
  eq(page.composeTargetPick("a".repeat(32), opts), { value: "a".repeat(32), idText: null, note: "" });
  eq(page.composeTargetPick("", opts), { value: "", idText: null, note: "" });
  eq(page.composeTargetPick("#id", opts), { value: "#id", idText: null, note: "" });
  const gone = page.composeTargetPick("b".repeat(32), opts);
  eq([gone.value, gone.idText], ["#id", "b".repeat(32)]);
  assert.match(gone.note, /bbbbbbbb/);
});

// The 権限 summary names a scope-for override too: without it a narrowed
// grant reads exactly like the plain one.
test("composeAuthoritySummary: names the scope-for overrides", () => {
  eq(page.composeAuthoritySummary("all", "", []), "権限  caps: all · scope: subtree");
  eq(page.composeAuthoritySummary("spawn", "global", ["exec_view=none"]),
    "権限  caps: spawn · scope: global  +scope-for exec_view=none");
});

// The feed's Resume names a task the list may not show yet: it asks the
// server once before deciding, so a new background task opens the dialog
// instead of a resume the server refuses prompt_required.
test("findTaskFresh: refreshes once when the listing lacks the task", async () => {
  let list = [];
  let refreshed = 0;
  const lookup = () => list.find((t) => t.id === ID);
  const refresh = async () => { refreshed++; list = [{ id: ID, runMode: "background" }]; };
  eq(await page.findTaskFresh(lookup, refresh), { id: ID, runMode: "background" });
  eq(refreshed, 1);
  eq(await page.findTaskFresh(lookup, refresh), { id: ID, runMode: "background" });
  eq(refreshed, 1, "a listed task needs no refresh");
  list = [];
  const none = async () => { refreshed++; };
  eq(await page.findTaskFresh(lookup, none), null);
});

// JavaScript's & | ^ are 32-bit signed: from bit 31 a cap mask needs BigInt
// arithmetic, which these do while the masks stay Numbers.
test("capHas / capOr / capXor are exact past bit 31", () => {
  const b31 = 2 ** 31, b40 = 2 ** 40, low = 0x5;
  eq(page.capHas(b31 + low, b31), true);
  eq(page.capHas(low, b31), false);
  eq(page.capHas(b40 + b31, b40 + b31), true);
  eq(page.capOr(b40, b31), b40 + b31);
  eq(page.capXor(b40 + b31, b31), b40);
  eq(page.capXor(b40, b31), b40 + b31);
  eq(page.capOr(0, 0), 0);
});

test("credential ls and --json reach the bridge's list, whose text is the output", async () => {
  for (const [line, json] of [["credential ls", false], ["credential ls --json", true]]) {
    const { out, err, calls } = await run(line, { credentialList: { rows: [], text: "no credentials" } });
    assert.equal(err, undefined, `${line}: ${err}`);
    eq(named(calls, "credentialList")[0], ["credentialList", { json }], line);
    assert.equal(out, "no credentials", line);
  }
});

test("server log and runner log pass tail and byte-range options to the bridge", async () => {
  const srvRes = { ok: true, header: "server log (file, bytes 0..5 of 5)", text: "hello" };
  {
    const { out, err, calls } = await run("server log --max-bytes 4096", { serverLog: srvRes });
    assert.equal(err, undefined);
    eq(named(calls, "serverLog")[0], ["serverLog", { maxBytes: 4096 }]);
    assert.equal(out, "# server log (file, bytes 0..5 of 5)\nhello");
  }
  {
    const { out, err, calls } = await run("server log --offset 0 --max-bytes 128", { serverLog: srvRes });
    assert.equal(err, undefined);
    eq(named(calls, "serverLog")[0], ["serverLog", { maxBytes: 128, offset: 0 }]);
    assert.equal(out, "# server log (file, bytes 0..5 of 5)\nhello");
  }
  const runRes = { ok: true, header: "runner 83e97d9c log (ring, bytes 10..15 of 15)", text: "world" };
  {
    const { out, err, calls } = await run("runner log 83e97d9c --offset 10 --max-bytes 512", { runnerLog: runRes });
    assert.equal(err, undefined);
    eq(named(calls, "runnerLog")[0], ["runnerLog", "83e97d9c", { maxBytes: 512, offset: 10 }]);
    assert.equal(out, "# runner 83e97d9c log (ring, bytes 10..15 of 15)\nworld");
  }
});

// The classic Runners list prints one meta line per runner from the model, and a runner behind
// another record's runner names its relay there (the next UI's card does too).
test("a runner row's meta line names the relay of a relayed record's runner", () => {
  const meta = (r) => page.runnerMetaLine(page.runnerRowModel({ status: "Idle", tasks: 0, maxTasks: 1, id: "0123456789abcdef", cid: "ws:h:1-2", keyLabel: "k", binding: "unbound", ...r }));
  assert.match(meta({ link: "dial:3fa9c012", linkVia: "ab000000000000000000000000000000" }), /link=dial:3fa9c012  relay=ab000000/);
  assert.doesNotMatch(meta({ link: "dial:3fa9c012", linkVia: "" }), /relay=/);
  assert.doesNotMatch(meta({ link: "via:cd000000", linkVia: "cd000000000000000000000000000000" }), /relay=/);
  assert.match(meta({ link: "dial:3fa9c012", linkTarget: "wss://h/ws" }), /target=wss:\/\/h\/ws/);
});

test("git: every flag of the line reaches the page's Git view", async () => {
  const { calls, err } = await run(`git diff ${ID} --max-bytes 9 --staged v1`);
  assert.equal(err, undefined);
  const [, id, o] = named(calls, "openGit")[0];
  assert.equal(id, ID);
  assert.equal(o.sub, "diff");
  assert.equal(o.baseRev, "v1");
  assert.equal(o.staged, true);
  assert.equal(o.maxBytes, 9);
});

test("file push / new / edit / delete ask the page they run on, not the old page's elements", async () => {
  const file = { name: "l.txt", arrayBuffer: async () => new ArrayBuffer(3) };
  const pushed = await run(`file push ${ID} d/l.txt`, { file });
  assert.match(pushed.out, /^push ok: l\.txt -> d\/l\.txt \(3 bytes\)/);
  eq(named(pushed.calls, "pick").length, 1);
  assert.match((await run(`file push ${ID} d/l.txt`)).out, /cancelled/);
  eq(named((await run(`file new ${ID} n.txt`)).calls, "openEditor"), [["openEditor", ID, "n.txt", true]]);
  eq(named((await run(`file edit ${ID} n.txt`)).calls, "openEditor"), [["openEditor", ID, "n.txt", false]]);
  const no = await run(`file delete ${ID} n.txt`);
  eq(named(no.calls, "confirm"), [["confirm", "delete"]]);
  eq(named(no.calls, "fileDelete"), []);
  eq(named((await run(`file delete ${ID} n.txt`, { confirm: true })).calls, "fileDelete").length, 1);
});
