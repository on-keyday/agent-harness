import "./testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { parseRoute, buildHash } from "./router.js";
import { pskOf } from "./connection.js";

test("parseRoute: v= picks the view and its parameter; anything else is the default view", () => {
  assert.deepEqual(parseRoute("#psk=s&v=task/0123abcd"), { view: "task", param: "0123abcd" });
  assert.deepEqual(parseRoute("#v=terminal&psk=s"), { view: "terminal", param: "" });
  assert.deepEqual(parseRoute("#psk=s"), { view: "tasks", param: "" });
  assert.deepEqual(parseRoute("#psk=s&v=nosuchview"), { view: "tasks", param: "" });
  assert.deepEqual(parseRoute(""), { view: "tasks", param: "" });
});

test("buildHash keeps psk= byte for byte — the wasm re-reads it on every reconnect", () => {
  for (const psk of ["dummy-not-a-secret", "a+b", "a%2Bb", "x/y=z", "%E3%81%82"]) {
    const h = buildHash(`#psk=${psk}`, "task", "0123abcd");
    assert.equal(h, `#psk=${psk}&v=task/0123abcd`);
    assert.equal(h.split("&")[0], `#psk=${psk}`);
  }
});

test("buildHash replaces the route, and the default view drops v=", () => {
  assert.equal(buildHash("#psk=s&v=task/1", "terminal", ""), "#psk=s&v=terminal");
  assert.equal(buildHash("#psk=s&v=task/1", "tasks", ""), "#psk=s");
  assert.equal(buildHash("", "hub", ""), "#v=hub");
});

test("a route change leaves psk unchanged, so the psk reload never fires for navigation", () => {
  const before = "#psk=abc";
  const after = buildHash(before, "board", "");
  assert.equal(pskOf(after), pskOf(before));
});
