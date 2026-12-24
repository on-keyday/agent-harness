// Grant conditions on the WebUI (docs/superpowers/specs/2026-11-26-grant-conditions-and-bound-enrollment-design.md),
// under `node --test` with the real wasm bridge (harness_env.mjs). `make
// js-test` runs this.
import { test } from "node:test";
import assert from "node:assert/strict";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { loadPage, recordingCtx, named } from "./harness_env.mjs";

const dir = path.dirname(fileURLToPath(import.meta.url));
const plain = (v) => JSON.parse(JSON.stringify(v ?? null));
const eq = (a, b, m) => assert.deepEqual(plain(a), plain(b), m);
const page = await loadPage(dir);
const ID = "a".repeat(32);

const run = async (line, overrides) => {
  const ctx = recordingCtx(page, overrides);
  let out, err;
  try {
    out = await page.runVerbCommand(page.tokenize(line), ctx);
  } catch (e) {
    err = e.message;
  }
  return { out, err, calls: ctx.calls };
};

test("a typed --grant-condition rides session new beside its --scope-for", async () => {
  const { calls, err } = await run("session new --scope-for forward_local=global --grant-condition forward_local=ports:8000-8100");
  assert.equal(err, undefined);
  const [, req] = named(calls, "sessionReq")[0];
  eq(req.scopeFor, ["forward_local=global"]);
  eq(req.grantConditions, ["forward_local=ports:8000-8100"]);
});

test("--grant-condition without --scope-for is refused by the declaration", async () => {
  const { err } = await run("session new --grant-condition forward_local=ports:22");
  assert.match(err || "", /scope-for/);
});

// The conditions belong to the overrides, so they follow scopeFor's ladder:
// typed beats the panel, and a resume never takes the panel's.
test("sessionScopeFields carries the conditions with the overrides", () => {
  const panel = { scope: "global", scopeFor: ["forward_local=global"], grantConditions: ["forward_local=ports:22"] };
  eq(page.sessionScopeFields({ resumeTaskId: "", scope: null, scopeFor: null, grantConditions: null }, panel),
    { scope: "global", scopeFor: ["forward_local=global"], grantConditions: ["forward_local=ports:22"] });
  eq(page.sessionScopeFields({ resumeTaskId: "", scope: null, scopeFor: ["cancel=none"], grantConditions: null }, panel),
    { scope: "global", scopeFor: ["cancel=none"], grantConditions: [] }, "typed overrides do not take the panel's conditions");
  eq(page.sessionScopeFields({ resumeTaskId: ID, scope: null, scopeFor: null, grantConditions: null }, panel),
    { scope: "", scopeFor: [], grantConditions: [] });
});

// An open override sends the task's overrides back; it must send their
// conditions too, or the re-grant widens the task.
test("resumeDialogRequest keeps the task's conditions with its overrides", () => {
  const form = { kind: "interactive", runMode: "foreground", runner: "any", override: true, caps: "forward_local", scope: "none", cond: {} };
  const t = { id: ID, scopeForSpecs: ["forward_local=global"], grantConditionSpecs: ["forward_local=ports:22"] };
  const r = page.resumeDialogRequest(form, t);
  eq([r.scopeFor, r.grantConditions], [["forward_local=global"], ["forward_local=ports:22"]]);
  eq(page.resumeDialogRequest({ ...form, override: false }, t).grantConditions, null);
});

test("a schedule's tokens carry its conditions", () => {
  const t = page.composeScheduleTokens({ cron: "@daily", repo: "/r", agent: "claude", deadline: "1h", prompt: "p",
    scope: "subtree", scopeFor: ["forward_local=global"], grantConditions: ["forward_local=ports:22"] });
  const i = t.indexOf("--grant-condition");
  assert.ok(i > 0 && t[i + 1] === "forward_local=ports:22", t.join(" "));
});

// The row offers a condition only where one kind applies to every bit, so an
// inapplicable condition cannot be built (item 34a).
test("conditionKindForCaps", () => {
  // One host and port kind for the forward bits and runner_admin, in any
  // combination (grant conditions C14, amended 2026-12-22).
  eq(page.conditionKindForCaps(["forward_local"]), "to");
  eq(page.conditionKindForCaps(["forward_local", "forward_remote"]), "to");
  // The host bits take the same kind (forward-place spec F10); a link does not.
  eq(page.conditionKindForCaps(["forward_local_host"]), "to");
  eq(page.conditionKindForCaps(["forward_remote_host", "forward_local", "runner_admin"]), "to");
  eq(page.conditionKindForCaps(["forward_link"]), "");
  eq(page.conditionKindForCaps(["runner_admin"]), "to");
  eq(page.conditionKindForCaps(["runner_admin", "forward_local"]), "to");
  eq(page.conditionKindForCaps(["exec_run"]), "actions");
  // exec_host takes the same kind (exec-place spec P5), alone or with exec_run.
  eq(page.conditionKindForCaps(["exec_host"]), "actions");
  eq(page.conditionKindForCaps(["exec_run", "exec_host"]), "actions");
  eq(page.conditionKindForCaps(["exec_host", "forward_local"]), "");
  eq(page.conditionKindForCaps(["exec_run", "forward_local"]), "");
  eq(page.conditionKindForCaps(["runner_admin", "exec_run"]), "");
  eq(page.conditionKindForCaps(["runner_maint"]), "runners");
  eq(page.conditionKindForCaps(["runner_maint", "runner_admin"]), "");
  eq(page.conditionKindForCaps(["runner_view"]), "shown");
  eq(page.conditionKindForCaps(["runner_view", "runner_maint"]), "");
  eq(page.conditionKindForCaps(["runner_enroll"]), "");
  assert.ok(page.conditionInputHint("runners").label);
  eq(page.conditionKindForCaps(["forward_link"]), "");
  eq(page.conditionKindForCaps(["forward_local", "forward_link"]), "");
  eq(page.conditionKindForCaps(["cancel"]), "");
  eq(page.conditionKindForCaps([]), "");
  eq(page.conditionInputHint("actions"), null);
  assert.ok(page.conditionInputHint("to").placeholder.includes(":"));
});

// A condition the new bits cannot carry is never dropped silently: the edit is
// refused. One case per kind, each beside the edits that stay allowed.
test("conditionEditRefusal: an edit that would lose the row's condition", () => {
  const R = page.conditionEditRefusal;
  for (const [before, after, cond] of [
    [["forward_local"], ["forward_local", "forward_link"], "to:db:5432"],
    [["exec_run"], ["exec_run", "file_read"], "actions:" + "0a".repeat(16)],
    [["runner_view"], ["runner_view", "runner_maint"], "runners:gate-1"],
    [["runner_maint"], ["runner_maint", "runner_admin"], "runners:gate-1:update"],
    [["resume"], ["resume", "cancel"], "agents:claude"],
    [["transcript_read"], ["transcript_read", "file_read"], "agents:codex"],
    // a condition the row's own bits do not explain is kept too
    [["cancel", "forward_local"], ["forward_local"], "to:db:5432"],
  ]) {
    const got = R(before, after, cond);
    assert.ok(got.includes(cond) && got.includes("別の行に足すか、先に条件を外す"), `${before} -> ${after}: ${got}`);
    eq(R(before, after, ""), "", "a row with no condition");
    eq(R(before, after, "  "), "", "a blank condition");
    eq(R(before, [], cond), "", "emptying the row");
  }
  eq(R(["forward_local"], ["forward_local", "runner_admin"], "to:db:5432"), "", "a bit of the same kind");
  eq(R(["exec_run", "exec_host"], ["exec_run"], "actions:" + "0a".repeat(16)), "", "taking one of the same kind out");
});

test("conditionForOverride finds a re-grant row's condition by its exact capability list", () => {
  const specs = ["forward_local,forward_remote=ports:22", "exec_run=actions:" + "0a".repeat(16)];
  eq(page.conditionForOverride("forward_local,forward_remote", specs), "ports:22");
  eq(page.conditionForOverride("forward_local", specs), "");
  eq(page.conditionForOverride("exec_run", specs), "actions:" + "0a".repeat(16));
});

test("composeAuthoritySummary names the conditions beside the overrides", () => {
  eq(page.composeAuthoritySummary("forward_local", "", ["forward_local=global"], ["forward_local=ports:22"]),
    "権限  caps: forward_local · scope: subtree  +scope-for forward_local=global  +grant-condition forward_local=ports:22");
  eq(page.composeAuthoritySummary("all", "", []), "権限  caps: all · scope: subtree");
});

test("a start bit takes agents, transcript_read takes stores, and they do not mix", () => {
  eq(page.conditionKindForCaps(["spawn"]), "agents");
  eq(page.conditionKindForCaps(["resume", "resume_exact"]), "agents");
  eq(page.conditionKindForCaps(["transcript_read"]), "stores");
  eq(page.conditionKindForCaps(["spawn", "transcript_read"]), "");
  eq(page.conditionKindForCaps(["resume", "cancel"]), "");
  assert.ok(page.conditionInputHint("agents").placeholder.includes("+args:"));
  assert.ok(page.conditionInputHint("stores").label);
});

test("agentConditionModel: what is offered, the checked names nothing offers, and the args", () => {
  const offered = [{ item: "bash", label: "bash" }, { item: "sandbox-claude", label: "sandbox-claude" }];
  const m = page.agentConditionModel(offered, "agents:bash,gone+args:--model:opus,-v");
  eq(m.rows.map((r) => [r.item, r.checked]), [["bash", true], ["sandbox-claude", false], ["gone", true]]);
  eq([m.checked, m.args, m.other], [["bash", "gone"], "--model:opus,-v", ""]);
  eq(page.agentConditionModel(offered, "").checked, []);
  eq(page.agentConditionModel([], "(condition unknown)").other, "(condition unknown)");
  eq(page.agentCondition(page.toggleAgentItem(m.checked, "gone"), m.args), "agents:bash+args:--model:opus,-v");
  eq(page.agentCondition([], ""), "", "nothing checked is no condition");
  eq(page.agentCondition([], "-v"), "agents:+args:-v", "args with no agent reach the parser, which refuses them");
});

// The same function ls uses, over the bridge: the grant forms' warning.
test("agentsUnbound warns of a start bit left open beside a conditioned one", () => {
  const h = page.bridge;
  const spawn = { scopeFor: ["spawn=none"], grantConditions: ["spawn=agents:bash"] };
  eq(h.agentsUnbound({ caps: "spawn,resume", scope: "subtree", ...spawn }), "warn=agents_unbound:resume");
  eq(h.agentsUnbound({ caps: "spawn", scope: "subtree", ...spawn }), "");
  eq(h.agentsUnbound({ caps: "spawn,resume", scope: "subtree", scopeFor: [...spawn.scopeFor, "resume=subtree"],
    grantConditions: [...spawn.grantConditions, "resume=agents:bash"] }), "");
  eq(h.condNameText("my agent"), "my%20agent");
  assert.ok(plain(h.storeKinds()).includes("claude"));
});
