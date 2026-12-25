import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import {
  createAttachGate, createResizeGate, keySequence, typedWithMods, closedNotice, TOUCH_KEYS,
  liveSessions, emptyOffer,
} from "./terminal_model.js";

const DIR = path.dirname(fileURLToPath(import.meta.url));

test("runAttach advances the epoch before the attach starts", async () => {
  const g = createAttachGate();
  const before = g.epoch();
  let seen = null;
  await g.runAttach(async (e) => { seen = { e, now: g.epoch() }; });
  assert.equal(seen.e, before + 1);
  assert.equal(seen.now, before + 1);
});

test("a close handler that captured an older epoch is stale after any attach", async () => {
  const g = createAttachGate();
  const captured = g.epoch();
  await g.runAttach(() => {});
  assert.equal(g.current(captured), false);
});

// Architecture spec §8 item 1 (c): no path starts an attach on the shared
// terminal without advancing the epoch. Every bridge call that attaches the
// shared xterm (attachSession, startInteractive) lives in session/terminal.js
// and sits inside a runAttach(...) callback.
test("every shared-terminal attach in session/ goes through runAttach", () => {
  const files = fs.readdirSync(DIR).filter((f) => f.endsWith(".js"));
  assert.ok(files.includes("terminal.js"), "session/terminal.js exists");
  const ATTACH = /harness\.(attachSession|startInteractive)\(/g;
  for (const f of files) {
    const src = fs.readFileSync(path.join(DIR, f), "utf8");
    const n = (src.match(ATTACH) || []).length;
    if (f !== "terminal.js") { assert.equal(n, 0, `${f} attaches the shared terminal outside terminal.js`); continue; }
    assert.ok(n > 0, "terminal.js attaches");
    // Each attach call is preceded, within its statement block, by runAttach.
    for (const m of src.matchAll(ATTACH)) {
      const before = src.slice(Math.max(0, m.index - 400), m.index);
      assert.match(before, /runAttach\(/, `terminal.js: ${m[0]} at ${m.index} is not inside runAttach`);
    }
  }
});

test("resize goes out only when the grid changes, and never at 0 / NaN", () => {
  const r = createResizeGate();
  assert.equal(r.send(80, 24), true);
  assert.equal(r.send(80, 24), false);
  assert.equal(r.send(100, 24), true);
  assert.equal(r.send(0, 24), false);
  assert.equal(r.send(NaN, NaN), false);
  r.forget();
  assert.equal(r.send(100, 24), true);
});

test("touch key sequences follow xterm's modifier encoding", () => {
  const none = { ctrl: false, shift: false };
  assert.equal(keySequence("up", none), "\x1b[A");
  assert.equal(keySequence("up", { ctrl: true, shift: false }), "\x1b[1;5A");
  assert.equal(keySequence("left", { ctrl: false, shift: true }), "\x1b[1;2D");
  assert.equal(keySequence("right", { ctrl: true, shift: true }), "\x1b[1;6C");
  assert.equal(keySequence("tab", { ctrl: false, shift: true }), "\x1b[Z");
  assert.equal(keySequence("tab", { ctrl: true, shift: false }), "\t");
  assert.equal(keySequence("esc", { ctrl: true, shift: true }), "\x1b");
  assert.equal(keySequence("enter", none), "\r");
  assert.equal(keySequence("nope", none), null);
});

test("an armed Ctrl turns the next typed letter into its control code", () => {
  assert.deepEqual(typedWithMods("c", { ctrl: true }), { data: "\x03", usedCtrl: true });
  assert.deepEqual(typedWithMods("C", { ctrl: true }), { data: "\x03", usedCtrl: true });
  assert.deepEqual(typedWithMods("ab", { ctrl: true }), { data: "ab", usedCtrl: false });
  assert.deepEqual(typedWithMods("c", { ctrl: false }), { data: "c", usedCtrl: false });
});

test("the touch-key row has the old page's twelve keys", () => {
  assert.deepEqual(TOUCH_KEYS.map((k) => k.label), ["Ctrl", "Shift", "Esc", "Tab", "⏎", "↑", "↓", "←", "→", "⇞", "⇟", "⤓"]);
});

test("a close with no snapshot offers reattach; a far-side end does not", () => {
  assert.equal(closedNotice("", undefined).reattachable, true);
  assert.equal(closedNotice("", { status: "Detached" }).reattachable, true);
  const ended = closedNotice("", { status: "Failed" });
  assert.equal(ended.reattachable, false);
  assert.equal(ended.ended, true);
  assert.equal(closedNotice("refused", null).reattachable, false);
});

const sess = (id, kind = "Interactive", status = "Running") => ({ id, kind, status });

test("liveSessions keeps running and detached terminals and chats only", () => {
  const got = liveSessions([
    sess("a"), sess("b", "Oneshot", "Detached"), sess("c", "Stream"),
    sess("d", "Interactive", "Succeeded"), sess("e", "Interactive", "Queued"), sess("f", "Credential"),
  ]);
  assert.deepEqual(got.map((t) => t.id), ["a", "b", "c"]);
  assert.deepEqual(liveSessions(undefined), []);
});

test("emptyOffer: rows are the first three terminals in order; all keeps every session, chats too", () => {
  const live = [sess("a"), sess("b"), sess("c", "Stream"), sess("d"), sess("e")];
  const { rows, all } = emptyOffer(live, ["c", "e", "d", "b"]);
  assert.deepEqual(all.map((t) => t.id), ["c", "e", "d", "b", "a"]);
  assert.deepEqual(rows.map((t) => t.id), ["e", "d", "b"]);
  assert.deepEqual(emptyOffer([], []), { rows: [], all: [] });
});
