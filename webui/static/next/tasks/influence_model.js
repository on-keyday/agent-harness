// The influence view's model: one task in the middle, the tasks that act on it
// above and the tasks it acts on below (`caps reach --around`; the answer is
// harness.influenceOf). No DOM, no Preact.

// VIA_LABEL: why the holder reaches the target (authority.Via), said from the
// pair rather than from either side, since both halves of the view use it.
export const VIA_LABEL = {
  parent: "親→子",
  ancestor: "先祖→子孫",
  id: "id 指定",
  global: "global",
};

// linkText: one reason with its capabilities. A via this page does not know
// (a newer wasm) shows as it came.
export function linkText(l) {
  return `${l.caps} (${VIA_LABEL[l.via] || l.via})${l.condition ? ` 条件: ${l.condition}` : ""}`;
}

// sideRows: a side as cards. A task is a card; finished tasks with the
// same reasons are one card that opens (a group of several is always that); the see-only tasks are the last.
// key is stable across polls, so an opened card stays open.
export function sideRows(name, side, open) {
  const rows = side.groups.map((g) => {
    const links = g.links.map(linkText);
    if (g.ids.length === 1) return { key: `${name}:${g.ids[0]}`, kind: "task", ids: g.ids, links, open: true };
    const key = `${name}:finished:${links.join(";")}`;
    return { key, kind: "finished", ids: g.ids, links, open: !!open[key] };
  });
  if (side.seeOnly.length) {
    const key = `${name}:see`;
    rows.push({ key, kind: "see", ids: side.seeOnly, links: [], open: !!open[key] });
  }
  return rows;
}

// recenter / goBack: the middle task and the ones it was on before.
export function recenter(around, taskId) {
  if (taskId === around.taskId) return around;
  return { taskId, trail: [...around.trail, around.taskId] };
}
export function goBack(around) {
  if (!around.trail.length) return around;
  return { taskId: around.trail[around.trail.length - 1], trail: around.trail.slice(0, -1) };
}
