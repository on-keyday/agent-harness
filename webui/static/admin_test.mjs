// The admin screens' models (actions, grant-condition checklist, runner keys)
// under `node --test` with the real wasm bridge (harness_env.mjs). `make
// js-test` runs this. The rules are Go's (actiondef), reached through the
// bridge; what is tested here is that the page asks them and routes the
// answers, and the form state the dialogs edit.
import { test } from "node:test";
import assert from "node:assert/strict";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { loadPage } from "./harness_env.mjs";

const dir = path.dirname(fileURLToPath(import.meta.url));
const plain = (v) => JSON.parse(JSON.stringify(v ?? null));
const eq = (a, b, m) => assert.deepEqual(plain(a), plain(b), m);
const page = await loadPage(dir);

const VIEW = {
  id: "a1".repeat(16), name: "deploy", description: "ship it", revision: 3,
  params: [{ name: "env", type: "choice", choices: ["staging", "prod"] }, { name: "ref", type: "token", choices: [] }],
  template: [
    { literal: "./deploy.sh", param: "", isParam: false },
    { literal: "{env}", param: "", isParam: false },
    { literal: "", param: "env", isParam: true },
    { literal: "", param: "ref", isParam: true },
  ],
  templateText: "./deploy.sh \\{env} {env} {ref}", editedBy: "operator", editedAtMs: 0,
};

test("a view opened in the form and submitted unchanged is the same action, as an edit", () => {
  const f = page.actionFormModel(VIEW);
  eq(page.actionFormToObject(f), {
    ref: VIEW.id, revision: 3, name: "deploy", description: "ship it",
    params: VIEW.params, template: VIEW.template,
  });
  eq(page.actionFormErrors(f), []);
});

test("a new form starts with one literal word and no params", () => {
  const f = page.actionFormModel(null);
  eq(page.actionFormToObject(f), { ref: "", revision: 0, name: "", description: "", params: [], template: [{ literal: "", param: "", isParam: false }] });
});

test("the form is refused by Go's rules, each naming what is wrong", () => {
  const cases = [
    ["unused param", (f) => { f.template = [f.template[0]]; }, "env"],
    ["no choices", (f) => { f.params[0].choices = []; }, "choice"],
    ["comma in a choice", (f) => { f.params[0].choices = ["a,b"]; }, "','"],
    ["empty name", (f) => { f.name = ""; }, "name"],
  ];
  for (const [what, mutate, want] of cases) {
    const f = page.actionFormModel(VIEW);
    mutate(f);
    const errs = page.actionFormErrors(f);
    assert.ok(errs.length > 0 && errs.join(" ").includes(want), `${what}: ${errs}`);
  }
});

test("the program word cannot be made a param", () => {
  const f = page.actionFormModel(VIEW);
  assert.equal(page.actionFormSetElement(f, 0, "env"), false);
  assert.equal(page.actionFormToObject(f).template[0].isParam, false);
  assert.equal(page.actionFormSetElement(f, 1, "ref"), true);
  eq(page.actionFormToObject(f).template[1], { literal: "", param: "ref", isParam: true });
  assert.equal(page.actionFormSetElement(f, 1, ""), true); // back to a literal
  assert.equal(page.actionFormToObject(f).template[1].isParam, false);
});

test("the run form: a select per choice, a text box per token, and no actions said plainly", () => {
  eq(page.actionRunModel([]), { empty: true, actions: [] });
  const m = page.actionRunModel([VIEW]);
  assert.equal(m.empty, false);
  eq(m.actions[0].params, [
    { name: "env", kind: "select", choices: ["staging", "prod"] },
    { name: "ref", kind: "text", choices: [] },
  ]);
});

test("run values: a token Go refuses is refused before sending", () => {
  const a = page.actionRunModel([VIEW]).actions[0];
  eq(page.actionRunValueSpecs(a, { env: "prod", ref: "v1.2" }), { specs: ["env=prod", "ref=v1.2"], error: "" });
  const bad = page.actionRunValueSpecs(a, { env: "prod", ref: "-x" });
  assert.ok(bad.error.includes("ref"), bad.error);
  const missing = page.actionRunValueSpecs(a, { env: "prod" });
  assert.ok(missing.error.includes("ref"), missing.error);
});

const A = "a1".repeat(16), B = "b2".repeat(16), GONE = "dd".repeat(16);
const VIEWS = [{ id: A, name: "deploy" }, { id: B, name: "build" }];

test("condition checklist: the action names, the condition's ids checked, in its order", () => {
  const m = page.conditionChecklistModel(VIEWS, `actions:${B},${A}`);
  assert.equal(m.empty, false);
  eq(m.rows.map((r) => [r.id, r.checked, r.deleted]), [[B, true, false], [A, true, false]]);
  assert.ok(m.rows[0].label.includes("build") && m.rows[0].label.includes(B.slice(0, 8)));
  assert.equal(page.conditionFromChecklist(m.rows), `actions:${B},${A}`);
});

test("condition checklist: a deleted action stays checked as deleted until unchecked", () => {
  const m = page.conditionChecklistModel(VIEWS, `actions:${GONE}`);
  const gone = m.rows.find((r) => r.id === GONE);
  eq([gone.checked, gone.deleted, gone.label], [true, true, `deleted ${GONE.slice(0, 8)}`]);
  assert.equal(page.conditionFromChecklist(m.rows), `actions:${GONE}`);
  gone.checked = false;
  assert.equal(page.conditionFromChecklist(m.rows), "");
});

test("condition checklist: no actions and no condition says so", () => {
  eq(page.conditionChecklistModel([], ""), { empty: true, rows: [] });
  assert.equal(page.conditionChecklistModel([], "").empty, true);
  // unchecked rows only: no condition, not "actions:" with nothing after it
  assert.equal(page.conditionFromChecklist(page.conditionChecklistModel(VIEWS, "").rows), "");
});

test("force is offered only after in_use, naming what is in the way", () => {
  eq(page.forceStep({ text: "unenrolled …", ok: true, needsForce: false, inTheWay: [] }), { done: true, confirmForce: null });
  eq(page.forceStep({ text: "no such key", ok: false, needsForce: false, inTheWay: [] }), { done: true, confirmForce: null });
  const s = page.forceStep({ text: "in use", ok: false, needsForce: true, inTheWay: ["aa000000 h1", "bb000000 h2"] });
  assert.equal(s.done, false);
  assert.ok(s.confirmForce.includes("aa000000 h1") && s.confirmForce.includes("bb000000 h2"), s.confirmForce);
});

test("enroll and dial forms refuse what the server would", () => {
  assert.ok(page.enrollFormErrors({ pubkey: "ab".repeat(31) + "a" }).length > 0);
  assert.ok(page.enrollFormErrors({ pubkey: "zz".repeat(32) }).length > 0);
  eq(page.enrollFormErrors({ pubkey: "AB".repeat(32) }), []);
  assert.ok(page.dialFormErrors({ candidates: "h:7001", keyPrefix: "" }).join(" ").includes("key"));
  assert.ok(page.dialFormErrors({ candidates: " ", keyPrefix: "abcd1234" }).join(" ").includes("candidate"));
  eq(page.dialFormErrors({ candidates: "h:7001", keyPrefix: "abcd1234" }), []);
});

test("a failed action list is said as such, not as deleted actions", () => {
  const m = page.conditionChecklistModel(null, `actions:${A}`, "boom");
  assert.equal(m.empty, false);
  assert.ok(!m.rows[0].label.includes("deleted") && m.rows[0].label.includes("unavailable"), m.rows[0].label);
  assert.equal(page.conditionFromChecklist(m.rows), `actions:${A}`);
});

test("renaming a param through another's name keeps each reference on its own param", () => {
  const f = page.actionFormModel({ id: "", name: "a", revision: 1,
    params: [{ name: "ref", type: "token", choices: [] }, { name: "refs", type: "token", choices: [] }],
    template: [{ literal: "run", param: "", isParam: false }, { literal: "", param: "ref", isParam: true }, { literal: "", param: "refs", isParam: true }] });
  page.actionFormRenameParam(f, 1, "ref");
  page.actionFormRenameParam(f, 1, "refx");
  eq(page.actionFormToObject(f).template.map((e) => e.param), ["", "ref", "refx"]);
});

test("runnerKeyRowModel shapes label, timestamp, bound tasks, and active runners", () => {
  const fullKey = "ab".repeat(32);
  const ts = Date.UTC(2026, 11, 2, 11, 30, 0);
  const m = page.runnerKeyRowModel({
    key: fullKey,
    prefix: fullKey.slice(0, 16),
    label: "  aws-prod  ",
    enrolledAtMs: ts,
    enrolledBy: "operator",
    bound: [A, B],
    serves: ["operator", "alice"],
    runners: ["11223344 host-a"],
  });
  eq(m, {
    key: fullKey,
    prefix: "abababababababab",
    label: "aws-prod",
    hasLabel: true,
    enrolledBy: "operator",
    enrolledAt: "2026-12-02 11:30 UTC",
    enrolledAtFull: "2026-12-02T11:30:00.000Z",
    bound: [
      { id: A, short: A.slice(0, 8) },
      { id: B, short: B.slice(0, 8) },
    ],
    unbound: false,
    serves: ["operator", "alice"],
    runners: ["11223344 host-a"],
    active: true,
  });

  const bare = page.runnerKeyRowModel({ key: fullKey, prefix: fullKey.slice(0, 16) });
  assert.equal(bare.hasLabel, false);
  assert.equal(bare.unbound, true);
  assert.equal(bare.active, false);
  assert.equal(bare.enrolledBy, "-");
  assert.equal(bare.enrolledAt, "");
});

test("runnerDialRowModel resolves key label from enrolled keys and maps state kinds", () => {
  const keys = [
    { prefix: "1111222233334444", label: "macbook" },
    { prefix: "5555666677778888", label: "" },
  ];
  const connected = page.runnerDialRowModel({
    id: "00000001",
    label: "home",
    keyPrefix: "1111222233334444",
    state: "connected",
    lastError: "",
    candidates: ["ws:a:7001", "ws:b:7001"],
  }, keys);
  eq(connected, {
    id: "00000001",
    label: "home",
    keyPrefix: "1111222233334444",
    keyLabel: "macbook",
    keyDisplay: "macbook (1111222233334444)",
    state: "connected",
    stateKind: "ok",
    candidates: ["ws:a:7001", "ws:b:7001"],
    lastError: "",
    viaRecord: "",
  });

  const waiting = page.runnerDialRowModel({
    id: "00000002",
    label: "",
    keyPrefix: "5555666677778888",
    state: "waiting",
    lastError: "dial tcp: connection refused",
    candidates: ["ws:c:7001"],
  }, keys);
  assert.equal(waiting.keyDisplay, "5555666677778888");
  assert.equal(waiting.stateKind, "warn");
  assert.equal(waiting.lastError, "dial tcp: connection refused");

  const dup = page.runnerDialRowModel({
    id: "00000003",
    keyPrefix: "deadbeef00000000",
    state: "duplicate",
    candidates: [],
  }, keys);
  assert.equal(dup.keyDisplay, "deadbeef00000000");
  assert.equal(dup.stateKind, "muted");

  // A record that reaches its runner through another record names that record; a direct one
  // names none.
  const relayed = page.runnerDialRowModel({
    id: "0000000b", keyPrefix: "5555666677778888", state: "waiting", viaRecord: "0000000a",
    lastError: "waiting for relay record 0000000a", candidates: ["ws:c:7001-*"],
  }, keys);
  assert.equal(relayed.viaRecord, "0000000a");
  assert.equal(dup.viaRecord, "");
});

// The dial form's relay select offers every record: one through another record's runner can
// be a relay too (a chain), and its label names the record it goes through.
test("relayChoices offers every dial record, a relayed one too", () => {
  const choices = page.relayChoices([
    { id: "0000000a", label: "lab-host", state: "connected", viaRecord: "" },
    { id: "0000000b", label: "", state: "waiting", viaRecord: "0000000a" },
    { id: "0000000c", label: "", state: "dialing" },
    null,
  ]);
  eq(choices.map((c) => c.value), ["0000000a", "0000000b", "0000000c"]);
  assert.match(choices[0].label, /0000000a/);
  assert.match(choices[0].label, /lab-host/);
  assert.doesNotMatch(choices[0].label, /itself via/);
  assert.match(choices[1].label, /itself via 0000000a/);
  eq(page.relayChoices([]), []);
  eq(page.relayChoices(null), []);
});

// A host and port condition is edited as a list of HOST:PORT items, never
// typed whole: the model splits the one full spelling and joins it back.
test("toConditionModel splits to:ITEM,… and keeps another spelling aside", () => {
  eq(page.toConditionModel("to:*:8000-8100,db.internal:5432,[2001:db8::/32]:22"),
    { items: ["*:8000-8100", "db.internal:5432", "[2001:db8::/32]:22"], other: "" });
  eq(page.toConditionModel(" to: a:80 , b:5432 "), { items: ["a:80", "b:5432"], other: "" });
  eq(page.toConditionModel(""), { items: [], other: "" });
  // "to:" with no item admits nothing; it is not "no condition".
  eq(page.toConditionModel("to:"), { items: [], other: "to:" });
  // A spelling the form does not edit is shown, not dropped.
  eq(page.toConditionModel("ports:22"), { items: [], other: "ports:22" });
  eq(page.toConditionModel("(condition unknown)"), { items: [], other: "(condition unknown)" });
});

test("conditionFromTo joins items; no items is no condition", () => {
  assert.equal(page.conditionFromTo(["*:8000-8100", " db.internal:5432 "]), "to:*:8000-8100,db.internal:5432");
  assert.equal(page.conditionFromTo([]), "");
  assert.equal(page.conditionFromTo(["", " "]), "");
  const spec = "to:.a.example:1-2,.a.example:5,[::1]:*";
  assert.equal(page.conditionFromTo(page.toConditionModel(spec).items), spec);
});

test("toItemsToAdd builds one item per port; an empty field is every host or every port", () => {
  eq(page.toItemsToAdd(" db.internal ", " 5432 "), ["db.internal:5432"]);
  eq(page.toItemsToAdd("a.example", "80, 443,8000-8100"), ["a.example:80", "a.example:443", "a.example:8000-8100"]);
  eq(page.toItemsToAdd("", "8000-8100"), ["*:8000-8100"]);
  eq(page.toItemsToAdd("*", "22"), ["*:22"]);
  eq(page.toItemsToAdd(".example.com", ""), [".example.com:*"]);
  eq(page.toItemsToAdd("10.0.0.0/24", "*"), ["10.0.0.0/24:*"]);
  // An address holding ':' goes in brackets, as the grammar wants it.
  eq(page.toItemsToAdd("2001:db8::1", "22"), ["[2001:db8::1]:22"]);
  eq(page.toItemsToAdd("2001:db8::/32", "22"), ["[2001:db8::/32]:22"]);
  eq(page.toItemsToAdd("[::1]", "22"), ["[::1]:22"]);
  // Neither field filled adds nothing: "*:*" is not offered by default.
  eq(page.toItemsToAdd("", ""), []);
  eq(page.toItemsToAdd(" ", " , "), []);
  for (const [h, p] of [["a b", "1"], ["a,b", "1"], ["a+ports:1", "1"], ["to:a", "1"], ["hosts:a", "1"], ["a;b", "1"], ["a=b", "1"],
    ["a", "x"], ["a", "1-"], ["a", "1 2"], ["a", "-1"], ["a", "1-2-3"]]) {
    eq(page.toItemsToAdd(h, p), [], `${h} | ${p}`);
  }
});

test("conditionFieldValue / conditionFromField drop and add the kind word", () => {
  assert.equal(page.conditionFieldValue("to", "to:*:22"), "*:22");
  assert.equal(page.conditionFieldValue("to", "to:.a.example:1,[::1]:2"), ".a.example:1,[::1]:2");
  assert.equal(page.conditionFieldValue("to", "ports:22"), "");
  assert.equal(page.conditionFromField("to", " .a.example:1 "), "to:.a.example:1");
  assert.equal(page.conditionFromField("to", ""), "");
  // What the field cannot show is named, never passed off as no condition.
  assert.equal(page.conditionFieldNote("to", "to:*:22"), "");
  assert.equal(page.conditionFieldNote("to", ""), "");
  assert.ok(page.conditionFieldNote("to", "to:").includes("今の条件: to:"));
  assert.ok(page.conditionFieldNote("to", "(condition unknown)").includes("(condition unknown)"));
});

// A runner_maint condition is a checklist of what the connected machines
// offer (runner-maint-bit spec §7).
test("runnerConditionModel: a group per machine, any runner, and what no runner accounts for", () => {
  const K = "ab".repeat(32), GONE = "cd".repeat(32);
  const row = { key: K, keyLabel: "gate-1", hostname: "h", maint: { ops: [{ name: "update" }, { name: "probe" }] } };
  const m = page.runnerConditionModel([row, row, { key: "0".repeat(64), hostname: "old" }], `runners:${K}:update,${GONE}:*`);
  eq(m.groups.map((g) => [g.id, g.label]), [[K, "gate-1 (abababab)"], ["*", "scope が届くどの runner も"], [GONE, "接続していない runner (cdcdcdcd)"]]);
  eq(m.groups[0].rows.map((r) => [r.item, r.checked]), [[`${K}:*`, false], [`${K}:update`, true], [`${K}:probe`, false]]);
  eq(m.groups[2].rows.map((r) => [r.item, r.checked]), [[`${GONE}:*`, true]]);
  eq(m.other, "");
  eq(page.runnerConditionModel([row], "").checked, []);
  // A condition the form does not edit, one that admits nothing included, is shown.
  eq(page.runnerConditionModel([row], "runners:").other, "runners:");
  eq(page.runnerConditionModel([], "(condition unknown)").other, "(condition unknown)");
});

test("toggleRunnerItem: * and a single operation of one runner replace each other", () => {
  eq(page.toggleRunnerItem([], "K:update"), "runners:K:update");
  eq(page.toggleRunnerItem(["K:update", "L:probe"], "K:*"), "runners:L:probe,K:*");
  eq(page.toggleRunnerItem(["K:*"], "K:probe"), "runners:K:probe");
  eq(page.toggleRunnerItem(["K:update"], "*:update"), "runners:K:update,*:update");
  eq(page.toggleRunnerItem(["K:update"], "K:update"), "");
});

// A runner_view condition is a checklist of runners (runner-view condition
// spec §6), written with the word runners and no operation.
test("shownRunnersModel / toggleShownRunner: a row per machine, and what no runner accounts for", () => {
  const K = "ab".repeat(32), GONE = "cd".repeat(32);
  const row = { key: K, keyLabel: "gate-1", hostname: "h" };
  const m = page.shownRunnersModel([row, row, { key: "0".repeat(64), hostname: "old" }], `runners:${GONE}`);
  eq(m.rows.map((r) => [r.item, r.label, r.checked]),
    [[K, "gate-1 (abababab)", false], [GONE, "接続していない runner (cdcdcdcd)", true]]);
  eq(m.other, "");
  eq(page.shownRunnersModel([row], "runners:").other, "runners:");
  eq(page.shownRunnersModel([row], "").other, "");
  eq(page.toggleShownRunner(m.checked, K), `runners:${GONE},${K}`);
  eq(page.toggleShownRunner([K], K), "");
  assert.equal(page.conditionFieldValue("shown", "runners:gate-1,gate-2"), "gate-1,gate-2");
  assert.equal(page.conditionFromField("shown", " gate-1 "), "runners:gate-1");
  assert.equal(page.conditionFromField("shown", ""), "");
  assert.ok(page.conditionInputHint("shown").title.includes("最大 8"));
});
