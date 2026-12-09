// The task list's pure model: harness.snapshot()'s tasks → what the list
// draws. No DOM and no preact import, so `node --test` loads it as it is
// (task_rows_test.mjs) without the page's import map.

// taskRowsModel returns the row count, one row per task in snapshot order,
// and the count per status. agent is the task's agentProfile; "" (the
// runner's default profile) is shown as "(default)".
export function taskRowsModel(snapshot) {
  const tasks = (snapshot && Array.isArray(snapshot.tasks)) ? snapshot.tasks : [];
  const rows = tasks.map((t) => ({
    id: t.id,
    idShort: String(t.id || "").slice(0, 8),
    status: t.status || "",
    agent: t.agentProfile || "(default)",
  }));
  const byStatus = {};
  for (const r of rows) byStatus[r.status] = (byStatus[r.status] || 0) + 1;
  return { count: rows.length, rows, byStatus };
}
