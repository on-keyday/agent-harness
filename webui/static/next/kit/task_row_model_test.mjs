// node --test webui/static/next/kit/task_row_model_test.mjs
import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { TERMINAL, searchKeys, searchTerms, termsHit, rowModel, taskTag, activityBadge, heldFor } from "./task_row_model.js";
import * as list from "../tasks/list_model.js";

const T = (id, o = {}) => ({ id: id.padEnd(32, "0"), status: "Running", kind: "Interactive", repoPath: "/w/repo", outputIdleMs: -1, ...o });

test("B4: busy under 3s, idle with the age, nothing without live output", () => {
  assert.equal(activityBadge(-1), null);
  assert.equal(activityBadge(2999), "busy");
  assert.equal(activityBadge(12000), "idle:12s");
  assert.equal(activityBadge(180000), "idle:3m");
});

test("B1-B8: the row's three lines, name before repo, held_for and err only when present", () => {
  const now = 1_000_000;
  const r = rowModel(T("abcdef12", { name: "fix", agentProfile: "claude", skillsInjected: true, origin: "cli", kindLabel: "interactive", outputIdleMs: 500, progressAt: "5", progress: "テスト中", progressAgeMs: 120000 }), now);
  assert.equal(r.title, "fix");
  assert.equal(r.agent, "claude+skills");
  assert.equal(r.activity, "busy");
  assert.deepEqual([r.line2, r.line2Kind, r.age], ["テスト中", "progress", "2m ago"]);
  assert.deepEqual([r.id8, r.kind, r.origin, r.heldFor, r.err], ["abcdef12", "interactive", "cli", "", ""]);
  const held = rowModel(T("x", { holdDeadline: (now + 30000) * 1e6, errorMsg: "boom" }), now);
  assert.equal(held.heldFor, "30s");
  assert.equal(held.err, "boom");
  assert.equal(held.title, "repo", "no name: the repo's last element");
  assert.equal(heldFor({}, now), "");
  assert.equal(held.tokens, "", "no report is no 0");
  assert.equal(rowModel(T("z", { tokens: "0" }), now).tokens, "0");
  assert.equal(held.owner, "", "the operator's task names nobody");
  assert.equal(rowModel(T("u", { ownerId: "a".repeat(32), owner: "alice" }), now).owner, "alice");
  const cleared = rowModel(T("y", { progressAt: "9", progress: "" }), now);
  assert.deepEqual([cleared.line2, cleared.line2Kind], ["(cleared)", "cleared"]);
});

test("termsHit: every term must hit some key; an id matches by its prefix", () => {
  const t = T("abcd1234", { prompt: "fix login", name: "Login docs" });
  assert.ok(termsHit(t, searchTerms("")));
  assert.ok(termsHit(t, searchTerms("  LOGIN ")));
  assert.ok(termsHit(t, searchTerms("abcd12 repo")));
  assert.ok(!termsHit(t, searchTerms("login beta")));
});

test("tasks/list_model.js restates TERMINAL and searchKeys (a unit's model may not import kit's): they agree", () => {
  assert.deepEqual(list.TERMINAL, TERMINAL);
  const t = T("ab", { status: "Failed", agentProfile: "codex", prompt: "p", name: "n", progress: "g", title: "w" });
  assert.deepEqual(list.searchKeys(t), searchKeys(t));
  assert.deepEqual(list.searchTerms(" A  b "), searchTerms(" A  b "));
});

test("taskTag names a task in a dialog's title: its name, else its repo", () => {
  const tasks = [
    { id: "aaaaaaaa1111", name: "fix login", repoPath: "/x/app", status: "Running" },
    { id: "bbbbbbbb2222", repoPath: "/x/app", status: "Failed" },
  ];
  assert.equal(taskTag("aaaaaaaa1111", tasks), "aaaaaaaa fix login");
  assert.equal(taskTag("bbbbbbbb2222", tasks), "bbbbbbbb app");
  assert.equal(taskTag("cccccccc3333", tasks), "cccccccc", "not in the listing");
  assert.equal(taskTag("", tasks), "");
});
