// node --test webui/static/next/tasks/rows_model_test.mjs
import { test } from "node:test";
import assert from "node:assert/strict";
import { taskRowsModel } from "./rows_model.js";

test("an absent or empty snapshot is zero rows", () => {
  assert.deepEqual(taskRowsModel(null), { count: 0, rows: [], byStatus: {} });
  assert.deepEqual(taskRowsModel({ tasks: [] }), { count: 0, rows: [], byStatus: {} });
});

test("rows keep snapshot order, shorten the id, and name the default profile", () => {
  const m = taskRowsModel({ tasks: [
    { id: "0123456789abcdef0123456789abcdef", status: "Running", agentProfile: "claude" },
    { id: "fedcba9876543210fedcba9876543210", status: "Running", agentProfile: "" },
    { id: "00000000111111112222222233333333", status: "Completed" },
  ] });
  assert.equal(m.count, 3);
  assert.deepEqual(m.rows.map((r) => [r.idShort, r.status, r.agent]), [
    ["01234567", "Running", "claude"],
    ["fedcba98", "Running", "(default)"],
    ["00000000", "Completed", "(default)"],
  ]);
  assert.deepEqual(m.byStatus, { Running: 2, Completed: 1 });
});
