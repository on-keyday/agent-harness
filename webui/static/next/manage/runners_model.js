// Runners as the 新規作成 selects and the Runners screen need them (ported from
// selects.js, which next/ does not load: architecture spec §4.7).

// runnersInOrder: sorted by (hostname, connectedAt, joined roots, id), so a Go map's
// random iteration order does not shuffle the rows on every poll
// (selects.js sortRunners).
export function runnersInOrder(runners) {
  const key = (r) => [r.hostname || "", Number(r.connectedAt || 0), Array.isArray(r.roots) ? r.roots.join(",") : "", r.id || ""];
  return [...(runners || [])].sort((a, b) => {
    const ka = key(a);
    const kb = key(b);
    for (let i = 0; i < ka.length; i++) {
      if (ka[i] < kb[i]) return -1;
      if (ka[i] > kb[i]) return 1;
    }
    return 0;
  });
}

// runnersEmptyText: what a runner list with no rows shows. A snapshot whose
// runners were withheld (the caller lacks runner_view; runner-view spec D7)
// says so in the words the wasm hands over (cli.RunnersWithheldNote), since
// "no runners" would be a different, false answer.
export function runnersEmptyText(snap, none = "(none)") {
  return snap && snap.runnersWithheld ? `(${snap.runnersWithheldNote || "runner_view"})` : none;
}

// runnersLimitedText: the line a runner list carries when the caller's
// runner_view shows named runners only (runners_limited; runner-view condition
// spec V5), in the wasm's words (cli.RunnersLimitedNote); "" otherwise.
export function runnersLimitedText(snap) {
  return snap && snap.runnersLimited ? `(${snap.runnersLimitedNote || "runner_view"})` : "";
}

// repoOptions: the Repo select. One option per distinct root path, marked with
// an Idle runner's status when one has the root, else the first runner's; only an Idle one is pickable. With no roots at
// all, one option per runner by hostname. (selects.js renderRunnerSelect)
// empty is the label of the one option shown when there is no runner.
export function repoOptions(runners, empty = "(no runners)") {
  const rs = runnersInOrder(runners);
  if (!rs.length) return [{ value: "", label: empty, disabled: false }];
  const seen = new Map();
  for (const r of rs) for (const root of r.roots || []) if (root && (!seen.has(root) || r.status === "Idle")) seen.set(root, r.status);
  if (!seen.size) {
    return rs.map((r) => ({ value: r.hostname || "", label: `${r.hostname || "(unknown)"}  [${r.status}]`, disabled: r.status !== "Idle" }));
  }
  return [...seen].map(([root, status]) => ({ value: root, label: `${root}  [${status}]`, disabled: status !== "Idle" }));
}

// repoPick: the select's value after a rebuild — the previous one while still
// offered, else the first pickable one (selects.js keeps exactly this).
export function repoPick(prev, options) {
  if (prev && options.some((o) => o.value === prev)) return prev;
  const first = options.find((o) => !o.disabled && o.value);
  return first ? first.value : "";
}

// hostOptions: the Host pin select: "(any host)" then each hostname once, with
// its status and OS — the fleet is mixed, and the platform decides a task's
// paths and shell (selects.js renderHostSelect).
export function hostOptions(runners) {
  const out = [{ value: "", label: "(any host)" }];
  const seen = new Set();
  for (const r of runnersInOrder(runners)) {
    const h = r.hostname || "";
    if (h && !seen.has(h)) {
      seen.add(h);
      out.push({ value: h, label: `${h}  [${r.status}]  ${r.goos || "unknown"}` });
    }
  }
  return out;
}

// agentOptions: "(default)" then every profile any runner advertises, first
// seen first; extra (a task's own profile) is kept even when no runner
// advertises it now (selects.js collectAgentProfiles / populateAgentSelect).
export function agentOptions(runners, extra) {
  const names = [];
  for (const r of runnersInOrder(runners)) for (const p of r.agentProfiles || []) if (p && !names.includes(p)) names.push(p);
  if (extra && !names.includes(extra)) names.push(extra);
  return [{ value: "", label: "(default)" }, ...names.map((n) => ({ value: n, label: n }))];
}

// servesChoices: the rows of "whose tasks does this runner take" — the operator,
// the users in the snapshot, and any word in serves neither answers to (a
// disabled user the snapshot left out), so sending the list back does not drop
// it unseen. serves holds "operator", names or whole ids.
export function servesChoices(tasks, serves) {
  const users = (tasks || []).filter((t) => t.isUser).map((t) => ({ word: t.id, label: t.name, on: serves.includes(t.id) || serves.includes(t.name) }))
    .sort((a, b) => a.label.localeCompare(b.label));
  const known = new Set(["operator", ...users.flatMap((u) => [u.word, u.label])]);
  const rest = serves.filter((w) => !known.has(w)).map((w) => ({ word: w, label: `${w.slice(0, 8)} (一覧に無い)`, on: true }));
  return [{ word: "operator", label: "operator", on: serves.includes("operator") }, ...users, ...rest];
}
