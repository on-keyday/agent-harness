import "./testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { createSnapshotPoll } from "./snapshot.js";

function setup() {
  let state = { allFinished: false, snap: null };
  const asked = [];
  const bridge = {
    snapshot: async (opts) => { asked.push(opts); return { tasks: [{ id: "a" }], runners: [] }; },
    watch: async () => {},
  };
  let onConnected = null, onEvent = null;
  const connection = { registerOnConnected: (fn) => { onConnected = fn; } };
  const write = (k, v) => { state = { ...state, [k]: v }; };
  const poll = createSnapshotPoll({ bridge, connection, onTaskEvent: (fn) => { onEvent = fn; }, write, read: () => state });
  const doc = { hidden: true, addEventListener: () => {} }; // hidden: no timer in the test
  poll.start({ doc });
  return { poll, asked, state: () => state, connected: () => onConnected(), event: (line) => onEvent(JSON.stringify({ line })) };
}

const tick = () => new Promise((r) => setTimeout(r, 10));

test("refresh writes the snapshot with an increasing seq", async () => {
  const s = setup();
  await s.poll.refresh();
  assert.deepEqual(s.state().snap.tasks, [{ id: "a" }]);
  assert.equal(s.state().snap.seq, 1);
  await s.poll.refresh();
  assert.equal(s.state().snap.seq, 2);
});

test("every snapshot is taken with the one allFinished bound", async () => {
  const s = setup();
  await s.poll.setAllFinished(true);
  assert.deepEqual(s.asked.at(-1), { allFinished: true });
});

test("a task event refreshes, except TaskActivity", async () => {
  const s = setup();
  s.event("kind=TaskActivity id=x busy");
  await tick();
  assert.equal(s.asked.length, 0);
  s.event("kind=TaskLifecycle id=x");
  await tick();
  assert.equal(s.asked.length, 1);
});

test("'connected' refreshes", async () => {
  const s = setup();
  s.connected();
  await tick();
  assert.equal(s.asked.length, 1);
});

test("the poll period is 5s, 60s in mobile mode", () => {
  const s = setup();
  const doc = { hidden: true, addEventListener: () => {} };
  assert.equal(s.poll.intervalMs(), 5000);
  s.poll.setMobile(true, doc);
  assert.equal(s.poll.intervalMs(), 60000);
});
