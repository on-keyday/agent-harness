// node --test webui/static/next/manage/credentials_test.mjs
// Architecture spec §8 item 8: a generated credential key is shown once and
// kept nowhere — not in the store, prefs, the command output or the console.
import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { getState } from "../kernel/store.js";
import { commandOutput } from "../kernel/command.js";

const VALUE = "hcred1-S3CR3T-0123456789abcdef";
const ID = "0123456789abcdef0123456789abcdef";

// Count every web-storage write and every console line while the flow runs.
const writes = [];
const fakeStorage = { getItem: () => null, setItem: (k, v) => writes.push([k, v]), removeItem: () => {} };
Object.defineProperty(globalThis, "localStorage", { value: fakeStorage, configurable: true });
const logged = [];
for (const k of ["log", "info", "warn", "error", "debug"]) {
  const orig = console[k];
  console[k] = (...a) => { logged.push(a.map(String).join(" ")); if (k === "error") orig(...a); };
}

globalThis.harness = {
  credentialNew: async (tokens) => ({ id: ID, text: `credential new ${ID.slice(0, 8)}: issued (ttl ${tokens[1]})`, secret: VALUE }),
  credentialRekey: async () => ({ id: ID, text: `credential rekey ${ID.slice(0, 8)}: re-keyed`, secret: VALUE }),
};

const { issueCredential, issueUser, handOff, receive, registerCredentialIntents } = await import("./credentials.js");
const { invoke } = await import("../kernel/intents.js");

test("issuing: the screen gets the value; the store, prefs, command output and console do not", async () => {
  const model = await issueCredential({ mode: "new", ttl: "30d", name: "ci", key: "generate", caps: "file_read", scope: "" });
  assert.equal(model.kind, "once");
  assert.equal(model.value, VALUE, "the one-time view has it");
  assert.equal(model.filename, `credential-${ID.slice(0, 8)}.cred`);
  assert.ok(!JSON.stringify(getState()).includes(VALUE), "not in the store");
  assert.ok(!commandOutput.get().join("\n").includes(VALUE), "not in the command output");
  assert.ok(commandOutput.get().some((l) => l.includes("shown once")), "the output says where it went");
  assert.equal(writes.length, 0, "no storage write");
  assert.ok(!logged.join("\n").includes(VALUE), "not on the console");
});

test("re-key goes through the same path", async () => {
  const model = await issueCredential({ mode: "rekey", id: ID, ttl: "1d", key: "generate" });
  assert.equal(model.kind, "once");
  assert.ok(!JSON.stringify(getState()).includes(VALUE));
});

test("a typed `credential new` reaches the screen in memory only (intent showCredentialSecret)", async () => {
  registerCredentialIntents();
  // navigate is the kernel's; stand in for it so the intent can finish.
  const intents = await import("../kernel/intents.js");
  intents.provide("kernel", "navigate", () => {});
  const before = commandOutput.get().length;
  await invoke("showCredentialSecret", { id: ID, text: "credential new: issued", secret: VALUE });
  let got = null;
  const off = receive((m) => { got = m; });
  assert.equal(got && got.value, VALUE, "the screen, mounting, takes what waited");
  off();
  assert.equal(commandOutput.get().length, before, "the intent prints nothing (cmdline.js printed its own line)");
  assert.ok(!JSON.stringify(getState()).includes(VALUE));
  assert.equal(writes.length, 0);
});

test("a hand-off with the screen mounted goes straight to it, and nothing waits after", () => {
  let got = null;
  const off = receive((m) => { got = m; });
  handOff({ kind: "once", value: "x" });
  assert.equal(got.value, "x");
  off();
  let late = null;
  receive((m) => { late = m; })();
  assert.equal(late, null, "nothing was left waiting");
});

test("a pubkey issue carries no value and says so plainly", async () => {
  globalThis.harness.credentialNew = async () => ({ id: ID, text: "credential new: issued; run credential bind …" });
  const model = await issueCredential({ mode: "new", ttl: "30d", key: "pubkey", pubkey: "ab".repeat(32) });
  assert.equal(model.kind, "issued");
  assert.equal(model.text, "credential new: issued; run credential bind …");
});

test("issueUser: an expiry is sent only when typed", async () => {
  const sent = [];
  const deps = { bridge: { userAdd: async (t) => { sent.push(t); return { id: ID, name: "a", text: "x" }; } }, echo: () => {} };
  await issueUser({ mode: "add", user: "a", pubkey: "", ttl: " 30d " }, deps);
  await issueUser({ mode: "add", user: "a", pubkey: "", ttl: "" }, deps);
  assert.deepEqual(sent, [["a", "--ttl", "30d"], ["a"]]);
});

test("issueUser: add and re-key use the user verbs, and the login goes to the view only", async () => {
  const asked = [], said = [];
  const bridge = {
    userAdd: async (t) => { asked.push(["add", ...t]); return { id: ID, name: "alice", text: "user alice: added", secret: VALUE, login: "#cred=" + VALUE }; },
    userRekey: async (t) => { asked.push(["rekey", ...t]); return { id: ID, name: "alice", text: "user alice: re-keyed" }; },
  };
  const deps = { bridge, echo: (s) => said.push(s) };
  const m = await issueUser({ mode: "add", user: " alice ", pubkey: "" }, deps);
  assert.equal(m.kind, "once");
  assert.ok(m.login.endsWith("#cred=" + VALUE));
  assert.equal(m.filename, "alice.cred");
  const k = await issueUser({ mode: "rekey", user: ID, pubkey: "0a" }, deps);
  assert.equal(k.kind, "issued");
  assert.equal(k.title, "user alice: issued");
  assert.deepEqual(asked, [["add", "alice"], ["rekey", ID, "--pubkey", "0a"]]);
  assert.ok(!said.join("\n").includes(VALUE));
});
