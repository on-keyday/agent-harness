import test from "node:test";
import assert from "node:assert/strict";
import { issueListView, issueAgentOptions } from "./issues_model.js";

const data = {
  rows: [{ id: "a", stateKind: "open" }],
  chips: [{ state: "all", count: 4 }, { state: "open", count: 1 }, { state: "running", count: 1 }, { state: "closed", count: 2 }],
  repoChips: [{ repo: "", label: "all", count: 4 }, { repo: "/src/a", label: "/src/a", count: 3 }, { repo: "-", label: "-", count: 1 }],
  total: 4,
};

test("the chips are the bridge's, in its order, the current one pressed", () => {
  const v = issueListView(data, "open");
  assert.deepEqual(v.chips.map((c) => `${c.state} ${c.count} ${c.pressed}`),
    ["all 4 false", "open 1 true", "running 1 false", "closed 2 false"]);
  assert.deepEqual(v.rows.map((r) => r.id), ["a"]);
  assert.equal(v.note, "");
});

test("a filter that admits nothing says how many it hid; an empty list says so", () => {
  assert.equal(issueListView({ ...data, rows: [] }, "running").note, "一致する issue はありません(全 4 件)");
  assert.equal(issueListView({ rows: [], chips: [], total: 0 }, "all").note, "no issues");
});

test("before the first answer: nothing, and no note", () => {
  assert.deepEqual(issueListView(null, "all"), { chips: [], repoChips: [], rows: [], groups: null, note: "" });
});

test("the repo chips are the bridge's, all first, the current one pressed; - is the no-repo chip", () => {
  const v = issueListView(data, "all", "-");
  assert.deepEqual(v.repoChips.map((c) => `${c.label} ${c.count} ${c.pressed}`), ["all 4 false", "/src/a 3 false", "- 1 true"]);
  assert.equal(issueListView(data, "all").repoChips[0].pressed, true, "no repo chosen = all");
});

test("groups are the bridge's when it sends them, else null (an ungrouped list)", () => {
  assert.equal(issueListView(data, "all").groups, null);
  const groups = [{ repo: "/src/a", heading: "/src/a", rows: [{ id: "a" }] }, { repo: "-", heading: "-", rows: [] }];
  assert.deepEqual(issueListView({ ...data, groups }, "all").groups, groups);
});

test("the decision's agent choices: keep the issue's first, then what the runners report", () => {
  const runners = [{ agentProfiles: ["claude", "codex"] }, { agentProfiles: ["codex", "bash"] }];
  const o = issueAgentOptions(runners, "claude", "");
  assert.deepEqual(o.map((x) => x.value), ["", "claude", "codex", "bash"]);
  assert.equal(o[0].label, "(issue: claude)");
  // A choice no runner reports still shows, so the select never drops it.
  assert.ok(issueAgentOptions([], "", "gone").some((x) => x.value === "gone"));
  assert.equal(issueAgentOptions([], "", "")[0].label, "(issue: -)");
});
