// Who the page connects as (#psk= / #cred=), under `node --test` with the real
// wasm bridge. That a credential's handshake authenticates is tested in Go; here:
// the fragment decides the principal, and a broken #cred= stops the connect
// instead of falling back to the operator's secret beside it.
import { test, after } from "node:test";
import assert from "node:assert/strict";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { loadPage } from "./harness_env.mjs";

const DIR = path.dirname(fileURLToPath(import.meta.url));
const ID = "c1".repeat(16);
const SEED = "ab".repeat(32);

// A connect starts the endpoint's sweepers, which keep the process alive.
after(() => { setTimeout(() => process.exit(), 200); });

async function principalOf(hash) {
  const page = await loadPage(DIR, { hash });
  const p = page.bridge.principal();
  return { page, p: { kind: p.kind, taskId: p.taskId } };
}

test("the fragment decides who the page is; cred wins over psk", async () => {
  assert.deepEqual((await principalOf("#psk=s")).p, { kind: "operator", taskId: "" });
  assert.deepEqual((await principalOf(`#cred=${ID}:${SEED}&v=tasks`)).p, { kind: "credential", taskId: ID });
  assert.deepEqual((await principalOf(`#psk=s&cred=${ID}%3A${SEED}`)).p, { kind: "credential", taskId: ID });
});

test("a broken #cred= beside a #psk= ends the connect, and the error has no secret", async () => {
  for (const bad of ["", `${ID}`, `${ID}:zz${SEED.slice(2)}`, `${ID}:${SEED}%zz`]) {
    const { page } = await principalOf(`#psk=s&cred=${bad}`);
    const state = await new Promise((resolve) => {
      page.bridge.onConnectionChange((s) => { if (s.error) resolve(s); });
      page.bridge.connect("ws:127.0.0.1:1-*", { persist: true }).catch(() => {});
    });
    assert.equal(state.phase, "closed", `${bad}: ${state.error}`);
    assert.match(state.error, /#cred=/);
    assert.ok(!state.error.includes(SEED.slice(2)), state.error);
  }
});

test("the login stored in the browser is used when the link names nobody", async () => {
  const cred = `${ID}:${SEED}`;
  const as = async (hash, value) => {
    const page = await loadPage(DIR, { hash });
    page.localStorage = { getItem: (k) => (k === "harness.login" ? value : null), setItem() {}, removeItem() {} };
    const p = page.bridge.principal();
    return `${p.kind} ${p.taskId}`;
  };
  const login = JSON.stringify({ cred, expires: 1 });
  assert.equal(await as("", login), `credential ${ID}`);
  assert.equal(await as("#v=tasks", login), `credential ${ID}`);
  assert.equal(await as("#psk=s", login), "operator ");
  assert.equal(await as("#psk=a%zz", login), "operator ");
  const other = "d2".repeat(16);
  assert.equal(await as(`#cred=${other}:${SEED}`, login), `credential ${other}`);
  assert.equal(await as("", null), "operator ");
});

test("a login key is a pair, new each time", async () => {
  const { page } = await principalOf("");
  const a = page.bridge.loginKey(), b = page.bridge.loginKey();
  assert.match(a.cred, /^[0-9a-f]{64}$/);
  assert.match(a.pubkey, /^[0-9a-f]{64}$/);
  assert.notEqual(a.cred, b.cred);
  assert.notEqual(a.cred, a.pubkey);
  assert.match(page.bridge.loginSign(a.cred, "code"), /^[0-9a-f]{128}$/);
  assert.equal(page.bridge.loginSign("zz", "code"), "");
});
