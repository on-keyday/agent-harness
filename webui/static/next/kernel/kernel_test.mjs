// hooks, intents, store and prefs.
import "./testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { HOOKS, onHook, claimHook, claimKeyed } from "./hooks.js";
import { INTENTS, provide, invoke, isProvided } from "./intents.js";
import { getState, kernelWrite, defineSlice, subscribe } from "./store.js";
import { prefFor, storageFor } from "./prefs.js";
import { getNotices } from "../kit/notice.js";
import { echo, commandOutput, contribute, MAX_OUTPUT_LINES } from "./command.js";

test("hooks: all 17 are defined on the global object at import", () => {
  assert.equal(Object.keys(HOOKS).length, 17);
  for (const name of Object.keys(HOOKS)) assert.equal(typeof globalThis[name], "function", name);
});

test("hooks: an exclusive hook takes one listener — the shared terminal's single writer", () => {
  const got = [];
  const release = claimHook("harness_xtermWrite", (u8) => got.push(u8));
  assert.throws(() => claimHook("harness_xtermWrite", () => {}), /already has its one listener/);
  globalThis.harness_xtermWrite("x");
  assert.deepEqual(got, ["x"]);
  release();
  claimHook("harness_xtermWrite", () => {})(); // free again after release
});

test("hooks: keyed hooks route by key; broadcast hooks reach every listener", () => {
  const a = [], b = [];
  claimKeyed("harness_previewWrite", "p1", (k, d) => a.push(d));
  claimKeyed("harness_previewWrite", "p2", (k, d) => b.push(d));
  globalThis.harness_previewWrite("p2", "y");
  assert.deepEqual([a, b], [[], ["y"]]);
  assert.throws(() => claimKeyed("harness_previewWrite", "p1", () => {}));
  let n = 0;
  onHook("harness_onNotifyEvent", () => n++);
  onHook("harness_onNotifyEvent", () => n++);
  globalThis.harness_onNotifyEvent("{}");
  assert.equal(n, 2);
  assert.throws(() => onHook("harness_xtermWrite", () => {}), /use claimHook/);
});

test("intents: only the declared unit provides, once; an unprovided intent rejects with a notice", async () => {
  assert.throws(() => provide("tasks", "showTerminal", () => {}), /provided by session/);
  assert.throws(() => provide("session", "noSuch", () => {}), /not declared/);
  provide("session", "showTerminal", (id) => `shown ${id}`);
  assert.throws(() => provide("session", "showTerminal", () => {}), /already provided/);
  assert.equal(await invoke("showTerminal", "t1"), "shown t1");
  assert.ok(isProvided("showTerminal"));
  const before = getNotices().length;
  await assert.rejects(invoke("openGit", "t1"), /未実装: openGit/);
  assert.equal(getNotices().length, before + 1);
  for (const d of Object.values(INTENTS)) assert.ok(["kernel", "tasks", "session", "manage", "data"].includes(d.unit));
});

test("intents: the run-mode switch and the one runner picker are session's (A25, A28)", async () => {
  assert.equal(INTENTS.switchRunMode.unit, "session");
  assert.equal(INTENTS.pickRunner.unit, "session");
  assert.throws(() => provide("manage", "pickRunner", () => null), /provided by session/, "manage uses the picker, it does not provide one");
  provide("session", "pickRunner", async (candidates) => ({ pin: candidates[0].pin, agent: "" }));
  assert.deepEqual(await invoke("pickRunner", [{ pin: "r1" }]), { pin: "r1", agent: "" });
});

test("store: kernel keys only through kernelWrite; a slice name is owned once", () => {
  assert.throws(() => kernelWrite("slices", {}), /not a kernel key/);
  let seen = null;
  const off = subscribe((s) => { seen = s; });
  kernelWrite("allFinished", true);
  assert.equal(getState().allFinished, true);
  assert.equal(seen.allFinished, true);
  off();
  const s = defineSlice("tasks", "probe", 1);
  assert.equal(s.get(), 1);
  s.set(2);
  assert.equal(getState().slices["tasks.probe"], 2);
  assert.throws(() => defineSlice("tasks", "probe", 0), /already defined/);
});

test("prefs: a unit's keys live under harness.next.<unit>; a throwing storage is not fatal", () => {
  const m = new Map();
  globalThis.localStorage = { getItem: (k) => (m.has(k) ? m.get(k) : null), setItem: (k, v) => m.set(k, v) };
  prefFor("tasks").set("order", "state");
  assert.equal(m.get("harness.next.tasks.order"), "state");
  assert.equal(prefFor("tasks").get("order", "x"), "state");
  storageFor("kernel").setItem("harness.lowBandwidth", "on");
  assert.equal(m.get("harness.next.kernel.harness.lowBandwidth"), "on", "the old page's key stays untouched");
  globalThis.localStorage = { getItem() { throw new Error("blocked"); }, setItem() { throw new Error("blocked"); } };
  assert.equal(prefFor("tasks").get("order", "dflt"), "dflt");
  prefFor("tasks").set("order", "y"); // no throw
  delete globalThis.localStorage;
});

test("command: output is bounded; ctx keys are contributed by their unit only", () => {
  for (let i = 0; i < MAX_OUTPUT_LINES + 10; i++) echo(`line ${i}`);
  const out = commandOutput.get();
  assert.equal(out.length, MAX_OUTPUT_LINES);
  assert.equal(out.at(-1), `line ${MAX_OUTPUT_LINES + 9}`);
  assert.throws(() => contribute("tasks", { chatTaskID: () => "" }), /belongs to session/);
  contribute("session", { chatTaskID: () => "abc" });
  assert.throws(() => contribute("session", { chatTaskID: () => "" }), /already contributed/);
});
