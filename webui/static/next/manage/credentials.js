// Credentials: the one file in next/ that names a generated credential's
// secret (architecture spec §8 item 8, kernel/structure_test.mjs C4).
//
// A generated secret has exactly one place: the Credentials screen's one-time
// view, with copy and download. It never goes to the store, prefs, the command
// output or the console. This file turns the bridge's answer into a display
// model and hands it to the screen in memory (handOff); the screen keeps it in
// its component state only, so leaving the screen drops it — the old dialog's
// close handler did the same (main.js:1482-1485, 1734-1737).
//
// No Preact here, so credentials_test.mjs drives it under node.
import { provide, invoke } from "../kernel/intents.js";
import { echo } from "../kernel/command.js";
import { credentialIssueTokens, credentialSecretModel } from "../kernel/classic.js";
import { harness } from "./bridge.js";

// shownOnce: the display model of an answer carrying a generated secret; the
// field the screen draws is `value`.
function shownOnce(r) {
  const m = credentialSecretModel(r);
  return { kind: "once", id: String(r.id), title: m.title, head: m.head, value: m.secret, login: m.login ? pageAddress() + m.login : "", filename: m.filename, once: m.once, hint: m.hint };
}

// pageAddress: this page without its fragment, which is this browser's login.
function pageAddress() {
  const l = globalThis.location;
  return l ? `${l.origin}${l.pathname}${l.search}` : "";
}

// resultModel: what the screen shows after an issue / re-key.
function resultModel(r) {
  if (r && (r.secret || r.invite)) return shownOnce(r);
  return { kind: "issued", id: String((r && r.id) || ""), title: r && r.name ? `user ${r.name}: issued` : `credential ${String((r && r.id) || "").slice(0, 8)}: issued`, text: (r && r.text) || "" };
}

// The answer's line for the command output: the bridge's text, and where the
// secret went — never the secret.
function outputLine(r) {
  return r && r.secret
    ? `${r.text}\nsecret: shown once in the Credentials screen (copy or download it there); it is not printed here`
    : (r && r.text) || "";
}

// issueCredential: credential new / rekey from the form ({mode, id, ttl, name,
// key, pubkey, caps, scope}). Answers the screen's display model.
export async function issueCredential(form, deps = {}) {
  const bridge = deps.bridge || harness;
  const say = deps.echo || echo;
  const tokens = credentialIssueTokens(form);
  const r = form.mode === "rekey" ? await bridge.credentialRekey(tokens) : await bridge.credentialNew(tokens);
  say(outputLine(r));
  return resultModel(r);
}

// inviteUser: user invite; the link is shown once, as a generated secret is.
export async function inviteUser(user, deps = {}) {
  const r = await (deps.bridge || harness).userInvite(user);
  (deps.echo || echo)(`${r.text}\ninvitation: shown once in the Users view; it is not printed here`);
  return resultModel(r);
}

// saveProvider: oidc provider set from the form ({name, issuer, clientId,
// key, dropKey, scopes, check}, force). The client secret goes to
// the server and nowhere else: it is no word of the verb, and no answer ever
// carries it back. Answers {text} or {affected}: who would lose their login.
export async function saveProvider(f, force, deps = {}) {
  const tokens = [f.name.trim()];
  for (const [flag, v] of [["--issuer", f.issuer], ["--client-id", f.clientId], ["--scopes", f.scopes]]) {
    if (v.trim()) tokens.push(flag, v.trim());
  }
  if (f.dropKey) tokens.push("--no-client-secret");
  if (!f.check) tokens.push("--no-check");
  if (force) tokens.push("--force");
  const r = await (deps.bridge || harness).oidcProviderSet(tokens, f.dropKey ? "" : f.key);
  if (!r.affected) (deps.echo || echo)(r.text);
  return r;
}

// issueUser: user add / rekey from the form ({mode, user, pubkey, invite, ttl}).
export async function issueUser(form, deps = {}) {
  const bridge = deps.bridge || harness;
  const say = deps.echo || echo;
  const tokens = [form.user.trim(), ...(form.pubkey ? ["--pubkey", form.pubkey.trim()] : []), ...(form.invite ? ["--invite"] : []), ...(form.ttl ? ["--ttl", form.ttl.trim()] : [])];
  const r = form.mode === "rekey" ? await bridge.userRekey(tokens) : await bridge.userAdd(tokens);
  say(r.secret || r.invite ? `${r.text}\n${r.invite ? "invitation" : "login"}: shown once in the Users view; it is not printed here` : r.text);
  return resultModel(r);
}

// The hand-off to the screen: a typed `credential new` (the command line's
// ctx.credentialSecret → intent showCredentialSecret) opens the Credentials
// screen and shows it there once.
let waiting = null;
let receiver = null;
export function handOff(model) {
  if (receiver) receiver(model);
  else waiting = model;
}
// receive(fn): the mounted screen takes what is waiting and what comes later;
// the answer removes the receiver.
export function receive(fn) {
  receiver = fn;
  if (waiting) { const w = waiting; waiting = null; fn(w); }
  return () => { if (receiver === fn) receiver = null; };
}

export function registerCredentialIntents() {
  provide("manage", "showCredentialSecret", (r) => {
    handOff(resultModel(r));
    return invoke("navigate", "credentials", "");
  });
}
