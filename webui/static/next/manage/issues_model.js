// The issue list's visible rows. A closed issue (dropped, or finished by its
// task) stays in `issue ls` until it is deleted, so the list shows it only when
// asked — it is what Reopen and Delete act on, but nothing to look at otherwise.
// The row for the issue whose detail is open stays, so the list never drops the
// row the detail beside it belongs to.
export function visibleIssueRows(rows, showClosed, currentId) {
  const all = rows || [];
  const closed = all.filter((r) => r.stateKind === "closed").length;
  const shown = showClosed ? all : all.filter((r) => r.stateKind !== "closed" || r.id === currentId);
  return { shown, closed };
}
