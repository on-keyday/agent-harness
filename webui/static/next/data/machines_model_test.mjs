import { test } from "node:test";
import assert from "node:assert/strict";
import { machineTree, transportText, addrText, dialedText, relayText, agentsText, sameNameText, foldTasks, TASK_ROWS } from "./machines_model.js";

test("machineTree nests by parent and keeps the order", () => {
  const m = (key, parent) => ({ key, parent });
  const t = machineTree({ machines: [m("relay", ""), m("g1", "relay"), m("in", "g1"), m("g2", "relay"), m("laptop", "")] });
  const shape = (ns) => ns.map((n) => [n.machine.key, shape(n.children)]);
  assert.deepEqual(shape(t), [["relay", [["g1", [["in", []]]], ["g2", []]]], ["laptop", []]]);
});

test("a line says what is unknown", () => {
  const l = (o) => ({ dialed: "server", transport: "ws", relay: "none", relay_id: "", relay_name: "", ...o });
  assert.equal(transportText(l({ transport: "" })), "transport 不明");
  assert.equal(addrText(l({ addr: "" })), "アドレス不明");
  assert.equal(addrText(l({ addr: "192.0.2.1" })), "192.0.2.1");
  assert.match(dialedText(l({ dialed: "runner" })), /^←/);
  assert.match(dialedText(l({})), /^→/);
  assert.deepEqual(relayText(l({})), { text: "直接", warn: false });
  assert.deepEqual(relayText(l({ relay: "runner", relay_name: "relay" })), { text: "relay が中継", warn: false });
  for (const relay of ["withheld", "maybe", "absent", "loop"]) assert.equal(relayText(l({ relay, relay_id: "0900000000" })).warn, true, relay);
  assert.match(relayText(l({ relay: "absent", relay_id: "0900000000" })).text, /^09000000 /);
  for (const v of ["runner", "server"]) assert.match(agentsText({ agents_via_inferred: v }), /推定/);
  assert.equal(sameNameText({ keys: 1 }), "");
  assert.match(sameNameText({ keys: 2 }), /2 個/);
});

test("foldTasks counts what it leaves out", () => {
  const ts = Array.from({ length: TASK_ROWS + 3 }, (_, i) => i);
  assert.deepEqual(foldTasks(ts, false), { shown: ts.slice(0, TASK_ROWS), more: 3 });
  assert.deepEqual(foldTasks(ts, true), { shown: ts, more: 0 });
  assert.deepEqual(foldTasks([], false), { shown: [], more: 0 });
});
