import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  resumeTarget, resumeLabel, resumeRequest, oneTapAvailable, explicitResumes, isRunnerBusy, isAmbiguous,
} from "./resume_model.js";

const A = "a".repeat(32);
const task = (o = {}) => ({ id: "f".repeat(32), status: "Failed", kind: "Interactive", assignedTo: A, agentProfile: "claude", extraArgs: ["--x"], ...o });
const runner = (status) => ({ id: A, hostname: "host-a", status });

// IA §12-16: the destination of the two one-tap buttons.
test("an Idle assigned runner is the destination, named by host", () => {
  const t = resumeTarget(task(), [runner("Idle")]);
  assert.deepEqual(t, { runner: A, host: "host-a", any: false, why: "" });
  assert.equal(resumeLabel(true, t), "▶ 会話を継いで再開 → host-a");
});

test("a Busy assigned runner falls to any runner, and the label says why", () => {
  const t = resumeTarget(task(), [runner("Busy")]);
  assert.equal(t.runner, "");
  assert.equal(t.any, true);
  assert.equal(resumeLabel(false, t), "▶ 新しく再開 → any runner(host-a は満杯)");
});

test("a drained assigned runner falls to any runner, and the label says why", () => {
  const t = resumeTarget(task(), [runner("Draining")]);
  assert.equal(t.any, true);
  assert.equal(resumeLabel(false, t), "▶ 新しく再開 → any runner(host-a は割り当て停止中)");
});

test("an assigned runner not in the snapshot falls to any runner", () => {
  const t = resumeTarget(task(), []);
  assert.equal(t.any, true);
  assert.match(resumeLabel(true, t), /any runner\(a{8} は未接続\)$/);
});

test("a task with no assigned runner goes to any runner with no reason", () => {
  const t = resumeTarget(task({ assignedTo: "" }), [runner("Idle")]);
  assert.equal(t.any, true);
  assert.equal(resumeLabel(true, t), "▶ 会話を継いで再開 → any runner");
});

test("the request pins the runner only when assigned, re-grants nothing, and keeps the task's args", () => {
  const pinned = resumeRequest(task(), { conversation: true, runner: A });
  assert.equal(pinned.runner, A);
  assert.equal(pinned.resumeConversation, true);
  assert.equal(pinned.resumeTaskId, "f".repeat(32));
  assert.equal(pinned.agent, "");
  assert.deepEqual(pinned.agentArgs, ["--x"]);
  for (const k of ["resumeCapsOverride", "scopePresent", "delegateCapsPresent", "delegateScopePresent", "spawnDepthPresent", "maxDescendantsPresent"]) {
    assert.equal(pinned[k], false, k);
  }
  assert.equal("caps" in pinned, false, "no caps: the task keeps its persisted mask");
  const any = resumeRequest(task(), { conversation: false, runner: "" });
  assert.equal("runner" in any, false);
  assert.equal(any.resumeConversation, false);
});

test("an event stream is resumed as one, everything else on the terminal", () => {
  const of = (kind) => resumeRequest(task({ kind }), { conversation: true, runner: "" }).eventStream;
  assert.deepEqual(["Stream", "Interactive", "Oneshot"].map(of), [true, false, false]);
});

test("one-tap resume is for a finished, non-background task", () => {
  assert.equal(oneTapAvailable(task()), true);
  assert.equal(oneTapAvailable(task({ status: "Detached" })), false);
  assert.equal(oneTapAvailable(task({ runMode: "background" })), false);
});

test("the explicit four keep the old order: assigned pair, then any pair", () => {
  assert.deepEqual(explicitResumes(task()).map((a) => [a.conversation, a.runner]), [[false, A], [true, A], [false, ""], [true, ""]]);
  assert.equal(explicitResumes(task({ assignedTo: "" })).length, 2);
});

test("errors: runner busy and ambiguous_runner are recognised", () => {
  assert.equal(isRunnerBusy(new Error("interactive: runner busy")), true);
  assert.equal(isRunnerBusy(new Error("other")), false);
  const e = Object.assign(new Error("x"), { code: "ambiguous_runner", candidates: [] });
  assert.equal(isAmbiguous(e), true);
  assert.equal(isAmbiguous(new Error("x")), false);
});
