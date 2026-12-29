import { test } from "node:test";
import assert from "node:assert/strict";
import { createLogin } from "./login_model.js";

const USER = "a1".repeat(16);
const KEY = "5e".repeat(32);

function slot(v = null) {
  return { v, get() { return this.v; }, set(x) { this.v = x; return true; }, clear() { this.v = null; } };
}

function fixture(hash, { stored = null, pending = null, answer } = {}) {
  const f = { stored: slot(stored), pending: slot(pending), states: [], sent: [], went: [], reloads: 0, urls: [], ended: 0 };
  const loc = { hash, pathname: "/static/next/index.html", search: "", assign: (u) => f.went.push(u), reload: () => { f.reloads++; } };
  const hist = { state: null, replaceState: (_s, _t, u) => { f.urls.push(u); loc.hash = u.includes("#") ? u.slice(u.indexOf("#")) : ""; } };
  f.login = createLogin({
    loc, hist, stored: f.stored, pending: f.pending, now: () => Date.UTC(2026, 11, 29),
    bridge: { loginKey: () => ({ cred: KEY, pubkey: "0b".repeat(32) }), loginSign: (k, c) => `sig(${k === KEY},${c})`, logout: async () => { f.ended++; } },
    fetch: async (url, o) => { f.sent.push([url, o && JSON.parse(o.body)]); return answer || { ok: true, json: async () => ({ url: "https://id.example/auth", providers: ["home"] }) }; },
    onState: (s) => f.states.push(s),
  });
  f.state = () => f.states.at(-1);
  return f;
}

test("an invitation leaves the address bar, goes with the start, and the key does not", async () => {
  const f = fixture("#invite=zz&v=tasks");
  f.login.open();
  assert.deepEqual(f.urls, ["/static/next/index.html#v=tasks"]);
  assert.equal(f.state().invited, true);
  await f.login.start("home");
  assert.deepEqual(f.sent, [["/oidc/start", { provider: "home", pubkey: "0b".repeat(32), mode: "page", invite: "zz" }]]);
  assert.ok(!JSON.stringify(f.sent).includes(KEY));
  assert.deepEqual(f.went, ["https://id.example/auth"]);
  assert.deepEqual(f.pending.v, { cred: KEY, invite: "zz" });
});

test("the code that comes back is signed with this tab's key and becomes the login", async () => {
  const f = fixture("#login=c0de", { pending: { cred: KEY, invite: "" },
    answer: { ok: true, json: async () => ({ user_id: USER, expires_at: "2027-01-05T00:00:00Z" }) } });
  f.login.open();
  assert.deepEqual(f.urls, ["/static/next/index.html"]);
  assert.equal(f.stored.v, null);
  await f.login.finish();
  assert.deepEqual(f.sent, [["/oidc/finish", { code: "c0de", sig: "sig(true,c0de)" }]]);
  assert.deepEqual(f.stored.v, { cred: `${USER}:${KEY}`, expires: Date.UTC(2027, 0, 5) });
  assert.equal(f.pending.v, null);
  assert.deepEqual(f.state(), { invited: false, stored: true, linked: false, expires: Date.UTC(2027, 0, 5), problem: "" });
  await f.login.finish();
  assert.equal(f.sent.length, 1, "a code is brought once");
});

test("a login link this tab did not start sends nothing, stores nothing and says so", async () => {
  const f = fixture("#login=c0de");
  f.login.open();
  await f.login.finish();
  assert.deepEqual(f.sent, []);
  assert.equal(f.stored.v, null);
  assert.match(f.state().problem, /このタブ/);
});

test("a refused code keeps the login there was", async () => {
  const stored = { cred: `${USER}:${KEY}`, expires: Date.UTC(2027, 0, 5) };
  const f = fixture("#login=c0de", { stored, pending: { cred: KEY }, answer: { ok: false, json: async () => ({ error: "used" }) } });
  f.login.open();
  await f.login.finish();
  assert.deepEqual(f.stored.v, stored);
  assert.match(f.state().problem, /used/);
});

test("an expired login is dropped before the page connects", () => {
  const f = fixture("", { stored: { cred: `${USER}:${KEY}`, expires: Date.UTC(2026, 11, 28) } });
  f.login.open();
  assert.equal(f.stored.v, null);
  assert.equal(f.state().stored, false);
});

test("a link that names a login or the operator is not the stored login", () => {
  const stored = { cred: `${USER}:${KEY}`, expires: Date.UTC(2027, 0, 5) };
  for (const h of ["#psk=x", `#cred=${USER}:${KEY}`]) {
    const f = fixture(h, { stored });
    f.login.open();
    assert.equal(f.state().stored, false, h);
    assert.deepEqual(f.stored.v, stored, h);
  }
});

test("a refused start says why and goes nowhere", async () => {
  const f = fixture("", { answer: { ok: false, json: async () => ({ error: "too many" }) } });
  f.login.open();
  await assert.rejects(f.login.start("home"), /too many/);
  assert.deepEqual(f.went, []);
});

test("logout ends the key on the server, then forgets it; a failed end keeps it", async () => {
  const stored = { cred: `${USER}:${KEY}`, expires: Date.UTC(2027, 0, 5) };
  const f = fixture("", { stored });
  await f.login.logout();
  assert.deepEqual([f.ended, f.stored.v, f.reloads], [1, null, 1]);
  const g = fixture("", { stored });
  g.login = createLogin({ loc: {}, stored: g.stored, pending: g.pending, bridge: { logout: async () => { throw new Error("down"); } }, onState() {} });
  await assert.rejects(g.login.logout(), /down/);
  assert.deepEqual(g.stored.v, stored);
});
