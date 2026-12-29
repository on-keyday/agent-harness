"use strict";

// Models of the admin screens: actions (define, edit, run), the action
// checklist of a grant condition, and runner keys. Plain functions over plain
// objects, so `node --test` reaches them (admin_test.mjs). Every rule the
// server enforces is asked of Go through the bridge (harness.actionFormCheck,
// harness.actionTokenValid) rather than restated here: a copy of a rule has no
// way to fail loudly when the rule changes.

// actionFormModel is the editable state of the Actions form: a copy of view
// (an edit at view's revision), or an empty new action whose command is one
// literal word. An argument refers to its param by POSITION (ix, -1 for a
// literal), so renaming a param — even through another one's name — keeps
// every reference where it was; names are written at actionFormToObject.
function actionFormModel(view) {
  if (!view) {
    return { ref: "", revision: 0, name: "", description: "", params: [], template: [{ literal: "", ix: -1 }] };
  }
  const params = (view.params || []).map((p) => ({ name: p.name, type: p.type, choices: [...(p.choices || [])] }));
  return {
    ref: view.id,
    revision: view.revision,
    name: view.name,
    description: view.description || "",
    params,
    template: (view.template || []).map((e) => ({
      literal: e.isParam ? "" : (e.literal || ""),
      ix: e.isParam ? params.findIndex((p) => p.name === e.param) : -1,
    })),
  };
}

// actionFormToObject is what harness.actionPutForm takes (cli.ActionForm).
function actionFormToObject(form) {
  return {
    ref: form.ref,
    revision: form.revision,
    name: form.name,
    description: form.description,
    params: form.params.map((p) => ({ name: p.name, type: p.type, choices: p.type === "choice" ? [...p.choices] : [] })),
    template: form.template.map((e) => (e.ix >= 0 && e.ix < form.params.length
      ? { literal: "", param: form.params[e.ix].name, isParam: true }
      : { literal: e.literal, param: "", isParam: false })),
  };
}

// actionFormRenameParam renames param i; its references follow it.
function actionFormRenameParam(form, i, name) {
  if (i >= 0 && i < form.params.length) form.params[i].name = name;
}

// actionFormRemoveParam drops param i: its references become empty literals
// and the ones after it shift down with it.
function actionFormRemoveParam(form, i) {
  form.params.splice(i, 1);
  for (const e of form.template) {
    if (e.ix === i) { e.ix = -1; e.literal = ""; } else if (e.ix > i) e.ix -= 1;
  }
}

// actionFormErrors is why the form cannot be sent yet, by the server's own
// check: [] when it can. Go reports the first rule broken, as the server does.
function actionFormErrors(form) {
  const msg = window.harness.actionFormCheck(actionFormToObject(form));
  return msg ? [msg] : [];
}

// actionFormSetElementIx makes word i a reference to param ix, or a literal
// when ix is -1. Word 0 is the program and is always literal (C17), so the
// form cannot build the definition the server refuses: false, unchanged.
function actionFormSetElementIx(form, i, ix) {
  if (i < 0 || i >= form.template.length) return false;
  if (ix >= 0 && i === 0) return false;
  form.template[i] = ix >= 0 ? { literal: "", ix } : { literal: form.template[i].literal || "", ix: -1 };
  return true;
}

// actionFormSetElement is actionFormSetElementIx by param name ("" = literal).
function actionFormSetElement(form, i, name) {
  return actionFormSetElementIx(form, i, name ? form.params.findIndex((p) => p.name === name) : -1);
}

// actionRunModel is the run form's choices: per action, a select for a choice
// param and a text box for a token. empty says there is nothing to run, which
// the form shows in words rather than as an empty select.
function actionRunModel(views) {
  const actions = (views || []).map((v) => ({
    id: v.id,
    name: v.name,
    templateText: v.templateText,
    params: (v.params || []).map((p) => (p.type === "choice"
      ? { name: p.name, kind: "select", choices: [...(p.choices || [])] }
      : { name: p.name, kind: "text", choices: [] })),
  }));
  return { empty: actions.length === 0, actions };
}

// actionRunValueSpecs turns the run form's values into exec's NAME=VALUE
// specs, refusing a missing value and a token Go's rule refuses, naming the
// param. error is "" when specs can be sent.
function actionRunValueSpecs(action, values) {
  const specs = [];
  for (const p of action.params) {
    const v = values[p.name];
    if (v === undefined || v === "") return { specs: [], error: `param ${p.name}: no value` };
    if (p.kind === "text" && !window.harness.actionTokenValid(v)) {
      return { specs: [], error: `param ${p.name}: ${JSON.stringify(v)} is not a token (1-128 bytes of [0-9A-Za-z._-], not starting with -)` };
    }
    specs.push(`${p.name}=${v}`);
  }
  return { specs, error: "" };
}

// conditionChecklistModel is an exec_run row's condition as a checklist of
// actions: the condition's ids first, checked, in its order (so serializing an
// untouched checklist returns the condition unchanged), then the other actions
// unchecked. An id the list no longer has is a deleted action: shown as such
// and kept checked until unchecked, so opening a dialog never drops it. cond
// is the row's --grant-condition spelling after the '=' ("actions:<id>,…").
// loadError, when set, is why the list could not be read: an id is then of
// unknown fate, not deleted, and the checklist is not "empty".
function conditionChecklistModel(views, cond, loadError) {
  const ids = (cond || "").startsWith("actions:")
    ? cond.slice("actions:".length).split(",").map((s) => s.trim()).filter(Boolean)
    : [];
  const byId = new Map((views || []).map((v) => [v.id, v]));
  const label = (v) => `${v.name} (${v.id.slice(0, 8)})`;
  const rows = ids.map((id) => (byId.has(id)
    ? { id, label: label(byId.get(id)), checked: true, deleted: false }
    : loadError
      ? { id, label: `${id.slice(0, 8)} (action list unavailable)`, checked: true, deleted: false }
      : { id, label: `deleted ${id.slice(0, 8)}`, checked: true, deleted: true }));
  if (loadError) return { empty: false, failed: true, rows };
  for (const v of views || []) {
    if (!ids.includes(v.id)) rows.push({ id: v.id, label: label(v), checked: false, deleted: false });
  }
  return { empty: rows.length === 0, rows };
}

// conditionFromChecklist is the checked rows in --grant-condition's spelling,
// or "" — no condition — when none is checked.
function conditionFromChecklist(rows) {
  const ids = rows.filter((r) => r.checked).map((r) => r.id);
  return ids.length ? `actions:${ids.join(",")}` : "";
}

// A host and port condition (the forward place bits, runner_admin) is
// edited as a list of HOST:PORT items, never typed whole (grant conditions
// C14, amended 2026-12-22). A form is handed the condition in its one full
// spelling, "to:ITEM,ITEM,…" (cli.GrantConditionSpecs), where an item is one
// host and one port or range and holds no ',' : toConditionModel splits it,
// conditionFromTo joins it back, "" (no condition) when no item is left. Go
// (the wasm bridge) parses the result, so a bad host or port is refused there
// with the rule it broke. `other` is a condition in any other spelling: kept
// as it is until the first edit replaces it.
function toConditionModel(cond) {
  const c = (cond || "").trim();
  if (!c) return { items: [], other: "" };
  if (!c.startsWith("to:")) return { items: [], other: c };
  const items = c.slice("to:".length).split(",").map((s) => s.trim()).filter(Boolean);
  // "to:" with no item is a condition that admits nothing (a clamp left it
  // empty), not the absence of one: shown, so an edit replaces it knowingly.
  return items.length ? { items, other: "" } : { items: [], other: c };
}

function conditionFromTo(items) {
  const list = (items || []).map((s) => s.trim()).filter(Boolean);
  return list.length ? "to:" + list.join(",") : "";
}

// runnerConditionModel is a runner_maint override's condition as a checklist
// (runner-maint-bit spec §7): one group per machine (the slots of one machine
// share a key), its offered operations and every one of them (*), then the
// same for any runner the scope reaches (*). An item no connected runner
// accounts for keeps its row, so opening a dialog never drops it. cond is the
// one full spelling, "runners:KEY:OP,…" (cli.GrantConditionSpecs), `other` a
// condition in any other one, kept until the first edit replaces it. runners
// are the snapshot's rows.
function runnerConditionModel(runners, cond) {
  const c = (cond || "").trim();
  const checked = c.startsWith("runners:")
    ? c.slice("runners:".length).split(",").map((s) => s.trim()).filter(Boolean) : [];
  const groups = new Map();
  const group = (id, label) => {
    if (!groups.has(id)) groups.set(id, { id, label, rows: [] });
    return groups.get(id);
  };
  const add = (g, op) => {
    const item = `${g.id}:${op}`;
    if (g.rows.some((r) => r.item === item)) return;
    g.rows.push({ item, label: op === "*" ? "すべての操作" : op, checked: checked.includes(item) });
  };
  const names = [];
  for (const r of runners || []) {
    if (!r.key || /^0*$/.test(r.key)) continue;
    const named = r.keyLabel && !r.key.startsWith(r.keyLabel) ? r.keyLabel : (r.hostname || "-");
    const g = group(r.key, `${named} (${r.key.slice(0, 8)})`);
    add(g, "*");
    for (const o of (r.maint && r.maint.ops) || []) {
      add(g, o.name);
      if (!names.includes(o.name)) names.push(o.name);
    }
  }
  const any = group("*", "scope が届くどの runner も");
  for (const op of ["*", ...names]) add(any, op);
  for (const item of checked) {
    const at = item.lastIndexOf(":");
    const id = item.slice(0, at);
    add(group(id, `接続していない runner (${id.slice(0, 8)})`), item.slice(at + 1));
  }
  return { groups: [...groups.values()], checked, other: c && !checked.length ? c : "" };
}

// toggleRunnerItem is the condition after item is checked or unchecked: every
// operation (*) of a runner and a single one of the same runner replace each
// other, since * covers the rest. "" (no condition) when none is left.
function toggleRunnerItem(checked, item) {
  const runner = item.slice(0, item.lastIndexOf(":") + 1);
  const all = `${runner}*`;
  const left = checked.filter((x) => x !== item
    && !(x.startsWith(runner) && (item === all || x === all)));
  if (!checked.includes(item)) left.push(item);
  return left.length ? "runners:" + left.join(",") : "";
}

// shownRunnersModel is a runner_view override's condition as a checklist
// (runner-view condition spec §6): one row per connected machine by key, then
// the checked keys no connected runner accounts for. cond is the one full
// spelling, "runners:KEY,…"; `other` as in runnerConditionModel.
function shownRunnersModel(runners, cond) {
  const c = (cond || "").trim();
  const checked = c.startsWith("runners:")
    ? c.slice("runners:".length).split(",").map((s) => s.trim()).filter(Boolean) : [];
  const rows = [];
  const add = (item, label) => {
    if (!rows.some((r) => r.item === item)) rows.push({ item, label, checked: checked.includes(item) });
  };
  for (const r of runners || []) {
    if (!r.key || /^0*$/.test(r.key)) continue;
    const named = r.keyLabel && !r.key.startsWith(r.keyLabel) ? r.keyLabel : (r.hostname || "-");
    add(r.key, `${named} (${r.key.slice(0, 8)})`);
  }
  for (const item of checked) add(item, `接続していない runner (${item.slice(0, 8)})`);
  return { rows, checked, other: c && !checked.length ? c : "" };
}

// toggleShownRunner is the condition after item is checked or unchecked, ""
// (no condition: every runner) when none is left.
function toggleShownRunner(checked, item) {
  const left = checked.includes(item) ? checked.filter((x) => x !== item) : [...checked, item];
  return left.length ? "runners:" + left.join(",") : "";
}

// agentConditionModel is an agents (spawn, resume, resume_exact) or a stores
// (transcript_read) condition as a checklist by name: a row per offered
// {item, label}, then the checked items nothing offers now, and args, what
// follows "+args:". An item is a name as the text form writes it
// (harness.condNameText). cond is the one full spelling, "agents:NAME,…" for
// both; `other` as in runnerConditionModel.
function agentConditionModel(offered, cond) {
  const c = (cond || "").trim();
  const [names, ...rest] = c.startsWith("agents:") ? c.slice("agents:".length).split("+args:") : [""];
  const checked = names.split(",").map((s) => s.trim()).filter(Boolean);
  const rows = [];
  const add = (item, label) => {
    if (!rows.some((r) => r.item === item)) rows.push({ item, label, checked: checked.includes(item) });
  };
  for (const o of offered || []) add(o.item, o.label);
  for (const item of checked) add(item, `${item} (接続中の runner にない)`);
  const args = rest.join("+args:");
  return { rows, checked, args, other: c && !checked.length && !args ? c : "" };
}

// agentCondition is the condition of the checked items and the args text, ""
// (no condition) when both are empty. Args with nothing checked are kept as
// typed; the parser refuses them, so they are never dropped unseen.
function agentCondition(checked, args) {
  const a = (args || "").trim();
  if (!checked.length && !a) return "";
  return "agents:" + checked.join(",") + (a ? "+args:" + a : "");
}

// toggleAgentItem is the checked items after item is checked or unchecked.
function toggleAgentItem(checked, item) {
  return checked.includes(item) ? checked.filter((x) => x !== item) : [...checked, item];
}

// toItemsToAdd is the items one host field and one port field add: an item
// per port or range, "*" for an empty field (every host / every port), an
// address holding ':' put in brackets. [] when both are empty, or a field is
// not one host or a port list (a space, a piece of the grammar).
function toItemsToAdd(host, ports) {
  let h = (host || "").trim();
  const spans = (ports || "").split(",").map((s) => s.trim()).filter(Boolean);
  if (!h && !spans.length) return [];
  if (!h) h = "*";
  if (/[\s,+=;]/.test(h) || /^(to|hosts|ports):/i.test(h)) return [];
  if (h.includes(":") && !h.startsWith("[")) h = "[" + h + "]";
  if (!spans.length) spans.push("*");
  if (spans.some((p) => !/^(\*|\d+(-\d+)?)$/.test(p))) return [];
  return spans.map((p) => h + ":" + p);
}

// conditionFieldValue / conditionFromField are a one-field editor's value for
// a typed condition kind: what follows the kind word ("*:8000-8100,db:5432"
// for to), the word added back when sent; an empty field is no condition.
// The kind shown is written with the word runners, as runner_maint's is, and
// stores with the word agents.
function conditionWord(kind) {
  if (kind === "shown") return "runners:";
  if (kind === "stores") return "agents:";
  return kind + ":";
}

function conditionFieldValue(kind, cond) {
  const word = conditionWord(kind);
  return (cond || "").startsWith(word) ? cond.slice(word.length) : "";
}

// conditionFieldNote is what a one-field editor says in place of the field's
// example when the field cannot show the condition: another spelling, or one
// that admits nothing ("to:" with no item, "(condition unknown)"). The field
// is then empty and typing in it replaces that condition. "" otherwise.
function conditionFieldNote(kind, cond) {
  const c = (cond || "").trim();
  if (!c || conditionFieldValue(kind, c).trim()) return "";
  return "今の条件: " + c + " — 入力すると置き換わる";
}

function conditionFromField(kind, text) {
  const t = (text || "").trim();
  return t ? conditionWord(kind) + t : "";
}

// forceStep is what a screen does with a destructive answer (cli.ForceOffer):
// done, or — only on in_use — the second confirmation offering force, which
// lists what the refusal named. The first request is never forced.
function forceStep(offer) {
  if (!offer.needsForce) return { done: true, confirmForce: null };
  const way = (offer.inTheWay || []).map((x) => `  ${x}`).join("\n");
  return { done: false, confirmForce: `${offer.text}\n\nForce it anyway? In the way:\n${way}` };
}

// enrollFormErrors: the key is an Ed25519 public key, 64 hex, as
// `agent-runner --print-pubkey` prints it. The server checks the key itself.
function enrollFormErrors(f) {
  return /^[0-9a-fA-F]{64}$/.test((f.pubkey || "").trim()) ? [] : ["public key: 64 hex characters (agent-runner --print-pubkey)"];
}

// dialFormErrors: a dial record needs at least one candidate and an enrolled
// key — the server refuses a record whose key does not resolve.
function dialFormErrors(f) {
  const errs = [];
  if (!(f.candidates || "").split(",").some((c) => c.trim())) errs.push("at least one candidate address");
  if (!(f.keyPrefix || "").trim()) errs.push("an enrolled key: a runner answering under another key is refused");
  return errs;
}

// relayChoices are the dial records the dial form may name as its relay, as {value: id,
// label}: all of them. A record that itself goes through another record's runner can relay
// too (a chain), and its label says which record that is.
function relayChoices(dialViews) {
  return (dialViews || []).filter((d) => d).map((d) => ({
    value: d.id,
    label: `${d.id}${d.label ? ` (${d.label})` : ""} · ${d.state}${d.viaRecord ? ` · itself via ${d.viaRecord}` : ""}`,
  }));
}

// formatUtcMinute formats a unix-ms timestamp as "YYYY-MM-DD HH:MM UTC" for
// compact metadata lines, or "" when absent/invalid.
function formatUtcMinute(ms) {
  if (!ms || !Number.isFinite(ms) || ms <= 0) return "";
  const d = new Date(ms);
  if (Number.isNaN(d.getTime())) return "";
  return `${d.toISOString().slice(0, 16).replace("T", " ")} UTC`;
}

// runnerKeyRowModel shapes a cli.RunnerKeyView for the Runner keys modal:
// human-readable label first, key prefix + full key for copy/tooltip, bound
// tasks and active runners separated for scanning.
function runnerKeyRowModel(k) {
  const key = (k && k.key) || "";
  const prefix = (k && k.prefix) || key.slice(0, 16);
  const label = ((k && k.label) || "").trim();
  const bound = ((k && k.bound) || []).map((id) => ({ id: String(id), short: String(id).slice(0, 8) }));
  const runners = ((k && k.runners) || []).map((r) => String(r));
  const ms = k && k.enrolledAtMs;
  const enrolledAt = formatUtcMinute(ms);
  const enrolledAtFull = enrolledAt ? new Date(ms).toISOString() : "";
  return {
    key,
    prefix,
    label,
    hasLabel: label.length > 0,
    enrolledBy: (k && k.enrolledBy) || "-",
    enrolledAt,
    enrolledAtFull,
    bound,
    unbound: bound.length === 0,
    serves: ((k && k.serves) || []).map(String),
    runners,
    active: runners.length > 0,
  };
}

// runnerDialRowModel shapes a cli.RunnerDialView for the Runner keys modal,
// resolving the dial record's keyPrefix against the loaded enrolled keys so
// the operator sees the key's label rather than matching 16-hex prefixes by eye.
function runnerDialRowModel(d, keys) {
  const keyPrefix = (d && d.keyPrefix) || "";
  const match = (keys || []).find((k) => k && k.prefix === keyPrefix);
  const keyLabel = ((match && match.label) || "").trim();
  const state = (d && d.state) || "unknown";
  let stateKind = "muted";
  if (state === "connected") stateKind = "ok";
  else if (state === "dialing" || state === "waiting") stateKind = "warn";
  return {
    id: (d && d.id) || "",
    label: ((d && d.label) || "").trim(),
    keyPrefix,
    keyLabel,
    keyDisplay: keyLabel ? `${keyLabel} (${keyPrefix})` : keyPrefix,
    state,
    stateKind,
    candidates: ((d && d.candidates) || []).map((c) => String(c)),
    lastError: (d && d.lastError) || "",
    // The record whose runner relays for this one ("" for a direct record).
    viaRecord: (d && d.viaRecord) || "",
  };
}
