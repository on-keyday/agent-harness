// connection.js against a fake bridge (architecture spec §8 item 2 (b)).
import "./testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { createConnection, serverUrl, principalText, userNameOf } from "./connection.js";

function fakes({ hash = "#psk=one" } = {}) {
  const calls = [];
  const listeners = {};
  const bridge = {
    connect: (cid, opts) => { calls.push(["connect", cid, opts]); return new Promise(() => {}); }, // never settles
    onConnectionChange: (fn) => { bridge.change = fn; },
    reconnectNow: () => calls.push(["reconnectNow"]),
    setPageVisible: (v) => calls.push(["setPageVisible", v]),
    probeConnection: async () => true,
    principal: () => ({ kind: "credential", taskId: "c1c1c1c1ffff" }),
    setLowBandwidth: (v) => calls.push(["setLowBandwidth", v]),
  };
  const win = { addEventListener: (ev, fn) => { (listeners[ev] ||= []).push(fn); } };
  const doc = { hidden: false, addEventListener: () => {} };
  const loc = { protocol: "http:", host: "127.0.0.1:8539", hash, reloads: 0, reload() { this.reloads++; } };
  let conn = { bridge: "loading", phase: "connecting", attempt: 0, nextRetryMs: 0, error: "" };
  const write = (k, v) => { assert.equal(k, "conn"); conn = v; };
  const read = () => ({ conn });
  const storage = { getItem: () => null, setItem: () => {} };
  const c = createConnection({ bridge, storage, write, read });
  return { c, bridge, calls, win, doc, loc, listeners, conn: () => conn };
}

test("serverUrl follows the page's own origin", () => {
  assert.equal(serverUrl({ protocol: "http:", host: "h:1" }), "ws://h:1/ws");
  assert.equal(serverUrl({ protocol: "https:", host: "harness.example" }), "wss://harness.example/ws");
  assert.equal(serverUrl({ protocol: "http:", host: "[::1]:8539" }), "ws://[::1]:8539/ws");
});

test("start does not wait for the connect: it returns while connect is still pending", () => {
  const f = fakes();
  f.c.start({ win: f.win, doc: f.doc, loc: f.loc });
  assert.deepEqual(f.calls.find((c) => c[0] === "connect"), ["connect", "ws://127.0.0.1:8539/ws", { persist: true }]);
  assert.equal(f.conn().bridge, "ready");
});

test("registerOnConnected after 'connected' runs the handler at once; before, on the event", () => {
  const f = fakes();
  f.c.start({ win: f.win, doc: f.doc, loc: f.loc });
  let early = 0, late = 0;
  f.c.registerOnConnected(() => early++);
  assert.equal(early, 0);
  f.bridge.change({ phase: "connected", attempt: 1 });
  assert.equal(early, 1);
  f.c.registerOnConnected(() => late++);
  assert.equal(late, 1, "a late registration runs immediately when already up");
  f.bridge.change({ phase: "reconnecting", attempt: 2, nextRetryMs: 2000 });
  assert.equal(f.c.isUp(), false);
  assert.deepEqual([f.conn().phase, f.conn().attempt, f.conn().nextRetryMs], ["reconnecting", 2, 2000]);
  f.bridge.change({ phase: "connected", attempt: 3 });
  assert.deepEqual([early, late], [2, 2]);
});

test("#psk reload: only a psk change, only while not connected", () => {
  const f = fakes({ hash: "#psk=one" });
  f.c.start({ win: f.win, doc: f.doc, loc: f.loc });
  const fire = (hash) => { f.loc.hash = hash; for (const fn of f.listeners.hashchange) fn(); };
  fire("#psk=one&v=terminal");          // a route change
  assert.equal(f.loc.reloads, 0);
  f.bridge.change({ phase: "connected" });
  fire("#psk=two&v=terminal");          // psk changed while connected: keep the live session
  assert.equal(f.loc.reloads, 0);
  f.bridge.change({ phase: "closed", error: "BadPsk" });
  fire("#psk=three");                   // psk changed while down: reload to re-read it
  assert.equal(f.loc.reloads, 1);
  fire("#psk=three&cred=a:b");          // so is a credential's
  assert.equal(f.loc.reloads, 2);
});

test("the store says who the page connects as", () => {
  const f = fakes();
  f.c.start({ win: f.win, doc: f.doc, loc: f.loc });
  assert.equal(principalText(f.conn().principal), "credential c1c1c1c1");
  assert.equal(principalText({ kind: "operator", taskId: "" }), "operator");
});

test("the low-bandwidth state reaches the bridge at start", () => {
  const f = fakes();
  f.c.start({ win: f.win, doc: f.doc, loc: f.loc });
  assert.ok(f.calls.some((c) => c[0] === "setLowBandwidth" && c[1] === false));
  assert.ok(f.calls.some((c) => c[0] === "setPageVisible" && c[1] === true));
});

test("userNameOf: the login's own row says it is a user's", () => {
  const me = { kind: "credential", taskId: "a".repeat(32) };
  assert.equal(userNameOf(me, [{ id: me.taskId, isUser: true, name: "alice" }]), "alice");
  assert.equal(userNameOf(me, [{ id: me.taskId, name: "ci" }]), "");
  assert.equal(userNameOf({ kind: "operator" }, [{ id: me.taskId, isUser: true, name: "alice" }]), "");
  assert.equal(userNameOf(null, null), "");
});
