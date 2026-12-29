// node --test webui/static/next/tasks/detail_model_test.mjs
import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { ACTIONS, CATEGORIES, detailModel, offered, resumeTarget, infoRows, oneshotNote, stateKey, stateChange } from "./detail_model.js";

const T = (o = {}) => ({ id: "a".repeat(32), status: "Detached", kind: "Interactive", repoPath: "/w/r", runMode: "foreground", ...o });
const all = (m) => [...m.primary, ...m.categories.flatMap((c) => c.ids)];

test("S1 / IA §5.3: every one of the 34 sheet buttons has one place", () => {
  const srcs = new Set(Object.values(ACTIONS).map((a) => a.src).filter((s) => /^C\d+$/.test(s)));
  // C10 lives in the grid overlay (D-8 (b)), C24 is the agent select; the
  // other 33 inventory buttons are actions here.
  for (let i = 1; i <= 35; i++) if (i !== 10 && i !== 24) assert.ok(srcs.has(`C${i}`), `C${i}`);
  const placed = CATEGORIES.flatMap((c) => c.ids);
  assert.equal(new Set(placed).size, placed.length, "no action under two headings");
  for (const id of Object.keys(ACTIONS)) {
    if (["copy", "resumeContinue", "resumeFresh"].includes(id)) continue;
    assert.ok(placed.includes(id), `${id} has a heading`);
  }
});

test("IA §5.2: a live PTY task's primary is preview, files, notify; Reattach and Cancel are not primary", () => {
  const m = detailModel(T());
  assert.deepEqual(m.primary, ["preview", "files", "watch"]);
  assert.ok(!m.primary.includes("reattach") && !m.primary.includes("cancel"));
  assert.ok(m.categories.find((c) => c.title === "見る").ids.includes("reattach"));
  assert.deepEqual(m.categories.find((c) => c.title === "危険").ids, ["cancel"]);
  assert.equal(new Set(all(m)).size, all(m).length, "a primary action is not repeated below");
  // 21 on the old sheet (tasks §3) plus 💬 Board and ⇅ 影響の上下: the 21 here, ⧉ Copy id by the id, and
  // ☑ grid include, now in the grid overlay.
  assert.equal(all(m).length + 2, 23);
});

test("IA §5.2: stream, held, queued, finished, credential", () => {
  assert.deepEqual(detailModel(T({ kind: "Stream" })).primary, ["chat", "files", "watch"]);
  assert.deepEqual(detailModel(T({ status: "Held" })).primary, ["watch", "toBackground"]);
  assert.deepEqual(detailModel(T({ status: "Held", runMode: "background" })).primary, ["watch", "toForeground"]);
  assert.deepEqual(detailModel(T({ status: "Queued" })).primary, ["watch"]);
  const fin = detailModel(T({ status: "Failed", assignedTo: "r".repeat(32) }));
  assert.deepEqual(fin.primary, ["resumeContinue", "resumeFresh"]);
  const re = fin.categories.find((c) => c.title === "再開").ids;
  assert.deepEqual(re, ["resumeAssigned", "resumeConvAssigned", "resumeAny", "resumeConvAny", "resumeDialog"]);
  assert.ok(fin.agentSelect);
  assert.deepEqual(detailModel(T({ status: "Failed", runMode: "background" })).primary, ["resumeDialog"]);
  assert.deepEqual(detailModel(T({ kind: "Credential", status: "Running" })).primary, ["rekey", "credentials"]);
  assert.deepEqual(detailModel(T({ kind: "Credential", status: "Succeeded" })).primary, ["credentials"]);
  // A user's row: its re-key takes no ttl, so the credential forms are not offered.
  const user = detailModel(T({ kind: "Credential", isUser: true, status: "Active" }));
  assert.deepEqual(user.primary, ["users"]);
  const ids = user.categories.flatMap((c) => c.ids);
  for (const id of ["credentials", "rekey", "revoke", "cancel"]) assert.ok(!ids.includes(id), id);
  assert.ok(ids.includes("regrant"));
});

test("old sheet gates: no assigned resumes without assignedTo, no cancel when ended, revoke only for a live credential", () => {
  const fin = offered(T({ status: "Succeeded" }));
  assert.ok(!fin.has("resumeAssigned") && fin.has("resumeAny") && !fin.has("cancel"));
  assert.ok(offered(T({ kind: "Credential", status: "Running" })).has("revoke"));
  assert.ok(!offered(T({ kind: "Credential", status: "Cancelled" })).has("revoke"));
  assert.ok(!offered(T({ kind: "Credential", status: "Running" })).has("records"), "a credential has no session");
  assert.ok(offered(T({ scheduleId: "s".repeat(32) })).has("schedule"));
  assert.ok(offered(T({ progressAt: "3", progress: "x" })).has("clearProgress"));
});

test("U9 = A: 📁 only on a live task until the server change lands; Git on every task", () => {
  assert.ok(offered(T()).has("files"));
  for (const status of ["Failed", "Succeeded", "Held", "Queued"]) {
    assert.ok(!offered(T({ status })).has("files"), status);
    assert.ok(offered(T({ status })).has("git"), status);
  }
});

test("D3: the resume target is assigned when usable, else any runner with the reason", () => {
  const id = "r".repeat(32);
  const t = T({ status: "Failed", assignedTo: id });
  assert.deepEqual(resumeTarget(t, [{ id, hostname: "h1", status: "Idle" }]), { anyRunner: false, assigned: true, label: "h1" });
  assert.equal(resumeTarget(t, [{ id, hostname: "h1", status: "Busy" }]).label, "any runner(h1 は満杯)");
  assert.ok(resumeTarget(t, [{ id, hostname: "h1", status: "Busy" }]).anyRunner);
  assert.deepEqual(resumeTarget(t, [{ id, hostname: "h1", status: "Draining" }]), { anyRunner: true, assigned: true, label: "any runner(h1 は割り当て停止中)" });
  assert.ok(resumeTarget(t, []).anyRunner, "a disconnected runner is not usable");
  assert.equal(resumeTarget(T({ status: "Failed" }), []).label, "any runner");
});

test("B6 / IA §5.4: 情報 prints the zeros the old row printed", () => {
  const rows = infoRows(T({ cowriters: 0, viewers: 0, execCount: 0, liveTerminal: true, recording: false, extraArgs: [] }), "");
  const v = Object.fromEntries(rows.map((r) => [r.label, r.value]));
  assert.equal(v.cowrite, "0");
  assert.equal(v.viewer, "0");
  assert.equal(v.execs, "0");
  assert.equal(v.rec, "off");
  assert.equal(v["extra args"], "none");
  assert.equal(v.id, "a".repeat(32));
  assert.ok(!("held_for" in v), "no hold, no held_for");
  assert.equal(Object.fromEntries(infoRows(T(), "30s").map((r) => [r.label, r.value])).held_for, "30s");
  const ended = Object.fromEntries(infoRows(T({ status: "Failed" }), "").map((r) => [r.label, r.value]));
  assert.equal(ended.execs, "0", "execs is printed for an ended task too");
  assert.ok(!("cowrite" in ended), "cowrite / viewer belong to a live session");
});

test("exec-place P10: 情報 shows where exec_run runs, unknown included, and no row before a first run", () => {
  const of = (o) => Object.fromEntries(infoRows(T(o), "").map((r) => [r.label, r.value]));
  assert.equal(of({ execRunPlace: "sandbox" }).exec_run, "sandbox");
  assert.equal(of({ execRunPlace: "host" }).exec_run, "host");
  assert.equal(of({ execRunPlace: "refused" }).exec_run, "refused");
  assert.equal(of({ execRunPlace: "unknown" }).exec_run, "unknown");
  assert.ok(!("exec_run" in of({ execRunPlace: "" })), "a task that has started no run has nothing to place");
  assert.equal(of({ usage: ["0: input 0", "cost: not reported by the agent"] }).tokens, "0: input 0\ncost: not reported by the agent");
  assert.ok(!("tokens" in of({ usage: [] })), "nothing to say of a task that has not started");
});

test("D2: the one-shot note on a foreground one-shot that ended", () => {
  assert.match(oneshotNote(T({ status: "Failed", oneshot: true })), /--oneshot は引き継がない/);
  assert.equal(oneshotNote(T({ status: "Failed", oneshot: true, runMode: "background" })), "");
  assert.equal(oneshotNote(T({ oneshot: true })), "");
});

test("infoRows: level row beside the spawn limits, with its help, only when counted", () => {
  const spawn = { spawnDepth: { label: "2" }, maxDescendants: { label: "unbounded" }, descendants: 0 };
  const rows = infoRows(T(spawn), "", { label: "2", help: "spawn-depth vs level" });
  const i = rows.findIndex((r) => r.label === "level");
  assert.ok(i > rows.findIndex((r) => r.label === "descendants"));
  assert.equal(rows[i].value, "2");
  assert.equal(rows[i].help, "spawn-depth vs level");
  assert.equal(infoRows(T(spawn), "", null).some((r) => r.label === "level"), false);
});

test("a state change is told between two states, not from or to a task that is not read", () => {
  const detached = stateKey(T()), running = stateKey(T({ status: "Running" }));
  assert.equal(stateChange(running, detached), "Running → Detached");
  assert.equal(stateChange(detached, detached), "");
  assert.equal(stateChange("", detached), "", "the first snapshot after a reload");
  assert.equal(stateChange(detached, ""), "");
});

test("情報 warns of a start bit left open beside a conditioned one, and has no row without", () => {
  const of = (o) => Object.fromEntries(infoRows(T(o), "").map((r) => [r.label, r.value]));
  assert.equal(of({ agentsUnbound: "warn=agents_unbound:resume" })["agents unbound"], "warn=agents_unbound:resume");
  assert.ok(!("agents unbound" in of({ agentsUnbound: "" })));
});
