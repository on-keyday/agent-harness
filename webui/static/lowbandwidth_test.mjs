// Low-bandwidth mode on the page: the toggle's persisted state, what it tells
// the bridge, and the command line's --no-scrollback reaching the chat.
import { test } from "node:test";
import assert from "node:assert/strict";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { loadPage, recordingCtx, named } from "./harness_env.mjs";

const dir = path.dirname(fileURLToPath(import.meta.url));
const page = await loadPage(dir);
const ID = "a".repeat(32);

function memStorage() {
  const m = new Map();
  return { getItem: (k) => (m.has(k) ? m.get(k) : null), setItem: (k, v) => m.set(k, String(v)) };
}

test("the toggle persists and tells the bridge, now and on every change", () => {
  const storage = memStorage();
  const told = [];
  const bridge = { setLowBandwidth: (on) => told.push(on) };

  const s = page.lowBandwidthSetting(storage);
  assert.equal(s.isOn(), false);
  s.attach(bridge);
  assert.deepEqual(told, [false], "attach reports the current state");
  assert.equal(s.toggle(), true);
  assert.equal(storage.getItem("harness.lowBandwidth"), "on");
  assert.deepEqual(told, [false, true]);

  // A reload over the same storage starts on and says so once attached.
  const again = page.lowBandwidthSetting(storage);
  assert.equal(again.isOn(), true);
  const told2 = [];
  again.attach({ setLowBandwidth: (on) => told2.push(on) });
  assert.deepEqual(told2, [true]);
});

test("a toggle before the bridge exists is remembered, not lost", () => {
  const s = page.lowBandwidthSetting(memStorage());
  s.toggle();
  const told = [];
  s.attach({ setLowBandwidth: (on) => told.push(on) });
  assert.deepEqual(told, [true]);
});

test("storage that throws (private window) leaves a working, unpersisted toggle", () => {
  const s = page.lowBandwidthSetting({ getItem() { throw new Error("blocked"); }, setItem() { throw new Error("blocked"); } });
  assert.equal(s.isOn(), false);
  assert.equal(s.toggle(), true);
  assert.equal(s.isOn(), true);
});

test("session stream attach --no-scrollback reaches the chat", async () => {
  for (const [line, want] of [[`session stream attach ${ID} --no-scrollback`, true], [`session stream attach ${ID}`, false]]) {
    const ctx = recordingCtx(page);
    await page.runVerbCommand(page.tokenize(line), ctx);
    const c = named(ctx.calls, "openChatFor");
    assert.equal(c.length, 1, line);
    assert.equal(c[0][1], ID, line);
    assert.equal(!!(c[0][2] && c[0][2].noScrollback), want, line);
  }
});
