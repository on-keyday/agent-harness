// kernel/layers.js: one layer per feature unit, listed in a fixed order.
import { test } from "node:test";
import assert from "node:assert/strict";
import { registerLayer, getLayers, subscribeLayers, LAYER_UNITS } from "./layers.js";

test("layers: only the four feature units, once each, listed in LAYER_UNITS order", () => {
  assert.deepEqual(LAYER_UNITS, ["tasks", "session", "manage", "data"]);
  assert.throws(() => registerLayer("kernel", () => null), /not a unit that draws a layer/);
  assert.throws(() => registerLayer("kit", () => null), /not a unit that draws a layer/);
  assert.throws(() => registerLayer("manage", null), /not a component/);
  let changes = 0;
  const off = subscribeLayers(() => changes++);
  const M = () => null, S = () => null;
  registerLayer("manage", M);
  registerLayer("session", S);
  assert.throws(() => registerLayer("manage", () => null), /already has its layer/);
  assert.deepEqual(getLayers().map((l) => l.unit), ["session", "manage"], "LAYER_UNITS order, not registration order");
  assert.equal(getLayers()[1].Component, M);
  assert.equal(changes, 2);
  off();
});
