import test from "node:test";
import assert from "node:assert/strict";
import { visibleIssueRows } from "./issues_model.js";

const rows = [
  { id: "a", stateKind: "open" },
  { id: "b", stateKind: "closed" },
  { id: "c", stateKind: "running" },
  { id: "d", stateKind: "closed" },
];

test("closed issues are hidden by default and counted", () => {
  const r = visibleIssueRows(rows, false, "");
  assert.deepEqual(r.shown.map((x) => x.id), ["a", "c"]);
  assert.equal(r.closed, 2);
});

test("showClosed shows every row", () => {
  assert.deepEqual(visibleIssueRows(rows, true, "").shown.map((x) => x.id), ["a", "b", "c", "d"]);
});

test("the open detail's row stays even when closed", () => {
  assert.deepEqual(visibleIssueRows(rows, false, "d").shown.map((x) => x.id), ["a", "c", "d"]);
});

test("no rows", () => {
  assert.deepEqual(visibleIssueRows(undefined, false, ""), { shown: [], closed: 0 });
});
