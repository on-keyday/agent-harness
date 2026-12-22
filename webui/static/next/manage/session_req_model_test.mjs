// node --test webui/static/next/manage/session_req_model_test.mjs
import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { sessionRequest, openKind, retryRequest } from "./session_req_model.js";
import { repoOptions, repoPick, hostOptions, agentOptions, runnersInOrder, runnersEmptyText, runnersLimitedText } from "./runners_model.js";

const panel = {
  capsMask: 2 ** 35, scope: "global", scopeFor: ["exec_run=none"], grantConditions: ["exec_run=actions:a"],
  delegateCapsMask: 4, delegateScope: "subtree", spawnDepth: "2", maxDescendants: "",
};

test("a fresh spawn takes every half from the panel", () => {
  const r = sessionRequest({ repo: "/r" }, panel);
  assert.equal(r.caps, 2 ** 35);
  assert.equal(r.scope, "global");
  assert.deepEqual(r.scopeFor, ["exec_run=none"]);
  assert.deepEqual(r.grantConditions, ["exec_run=actions:a"]);
  assert.equal(r.delegateCaps, 4);
  assert.equal(r.spawnDepth, "2");
  assert.equal(r.resumeCapsOverride, false);
  assert.equal(r.scopePresent, false);
  assert.equal(r.delegateCapsPresent, false);
});

test("a resume re-grants only what the caller gave, never the panel's scope", () => {
  const r = sessionRequest({ resumeTaskId: "t1" }, panel);
  assert.equal(r.scope, "", "the half not given is the default, not the panel's");
  assert.deepEqual(r.scopeFor, []);
  assert.equal(r.resumeCapsOverride, false);
  assert.equal(r.scopePresent, false);
  const o = sessionRequest({ resumeTaskId: "t1", caps: 1, scope: "none" }, panel);
  assert.equal(o.resumeCapsOverride, true);
  assert.equal(o.scopePresent, true);
});

test("an exact resume drops agent, args, prompt and oneshot", () => {
  const r = sessionRequest({ resumeTaskId: "t1", resumeExact: true, agent: "a", agentArgs: ["x"], prompt: "p", oneshot: true }, panel);
  assert.deepEqual([r.agent, r.agentArgs, r.prompt, r.oneshot], ["", [], "", false]);
});

test("runner and ip appear only when given", () => {
  assert.ok(!("runner" in sessionRequest({}, panel)));
  assert.equal(sessionRequest({ runner: "abc" }, panel).runner, "abc");
});

test("openKind and the picker's retry", () => {
  assert.equal(openKind({ runMode: "background" }), "detached");
  assert.equal(openKind({ detached: true }), "detached");
  assert.equal(openKind({ detached: true, eventStream: true }), "chat");
  assert.equal(openKind({}), "terminal");
  assert.deepEqual(retryRequest({ host: "h", ip: "1", repo: "/r" }, { pin: "P" }, "claude"),
    { host: "", ip: "", repo: "/r", runner: "P", agent: "claude" });
});

test("runner selects: stable order, idle-only repos, hosts with OS, agents with an extra", () => {
  const rs = [
    { hostname: "b", connectedAt: 1, roots: ["/x"], status: "Busy", agentProfiles: ["codex"] },
    { hostname: "a", connectedAt: 2, roots: ["/y", "/x"], status: "Idle", goos: "linux", agentProfiles: ["claude", "codex"] },
  ];
  assert.deepEqual(runnersInOrder(rs).map((r) => r.hostname), ["a", "b"]);
  const opts = repoOptions(rs);
  assert.deepEqual(opts.map((o) => [o.value, o.disabled]), [["/y", false], ["/x", false]]);
  assert.equal(repoPick("/x", opts), "/x");
  assert.equal(repoPick("/gone", opts), "/y");
  assert.deepEqual(hostOptions(rs).map((o) => o.label), ["(any host)", "a  [Idle]  linux", "b  [Busy]  unknown"]);
  assert.deepEqual(agentOptions(rs, "gemini").map((o) => o.value), ["", "claude", "codex", "gemini"]);
  assert.deepEqual(repoOptions([]), [{ value: "", label: "(no runners)", disabled: false }]);
});

test("a runner list withheld for want of runner_view says so, an empty one says none", () => {
  const withheld = { runners: [], runnersWithheld: true, runnersWithheldNote: "not shown: needs runner_view" };
  assert.equal(runnersEmptyText(withheld), "(not shown: needs runner_view)");
  assert.equal(runnersEmptyText({ runners: [], runnersWithheld: false }), "(none)");
  assert.equal(runnersEmptyText(null), "(none)");
  assert.equal(runnersEmptyText({ runners: [] }, "(no runners)"), "(no runners)");
  // A list limited to named runners says so beside its rows.
  assert.equal(runnersLimitedText({ runners: [{}], runnersLimited: true, runnersLimitedNote: "only named" }), "(only named)");
  assert.equal(runnersLimitedText({ runners: [{}], runnersLimited: false, runnersLimitedNote: "only named" }), "");
  assert.equal(runnersLimitedText(null), "");
  assert.deepEqual(repoOptions([], runnersEmptyText(withheld, "(no runners)")),
    [{ value: "", label: "(not shown: needs runner_view)", disabled: false }]);
});
