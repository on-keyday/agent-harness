// Caps requests on the WebUI (docs/superpowers/specs/2026-12-10-caps-request-design.md):
// the pure half of the dialog behind the 🛡 button. The words are Go's
// (cli.CapsRequest*, through harness.capsRequestList); this only arranges
// them and builds the decision's argument line, which the bridge parses with
// the verb table's own grammar.

// capsRequestButtonLabel is the button: the pending count, 0 included, once a
// list has answered; "?" before.
function capsRequestButtonLabel(pending) {
  return "🛡 Caps requests (" + (pending === undefined || pending === null ? "?" : String(pending)) + ")";
}

// capsRequestGroups is the list per task, in the order the rows came (cli's:
// tasks with pending bits first). Each group says which of its bits are
// pending, so the dialog can offer "approve every pending bit".
function capsRequestGroups(rows) {
  const out = [];
  const at = new Map();
  for (const r of rows || []) {
    if (!at.has(r.task)) {
      at.set(r.task, out.length);
      out.push({ task: r.task, short: r.task.slice(0, 8), rows: [], pending: [] });
    }
    const g = out[at.get(r.task)];
    g.rows.push(r);
    if (r.state === "pending") g.pending.push(r.bit);
  }
  return out;
}

// capsRequestActions is what a row offers: a pending bit is approved or
// rejected; a rejected one may still be approved (`caps approve --caps`);
// an approved one offers nothing.
function capsRequestActions(row) {
  if (row.state === "pending") return ["approve", "reject"];
  if (row.state === "rejected") return ["approve"];
  return [];
}

// capsRequestDecideTokens is the argument line of `caps approve` / `caps
// reject`: the task id, then --caps when one bit is named ("" = every pending
// bit of the task).
function capsRequestDecideTokens(task, bit) {
  return bit ? [task, "--caps", bit] : [task];
}

// capsRequestEventLine says whether a watch line is a caps-request event.
function capsRequestEventLine(line) {
  return !!line && line.startsWith("caps-request ");
}

// capsRequestRefresher is what a watch line does: a caps-request line reloads
// (the button's count, and the dialog when open), coalesced -- one load in
// flight and at most one follow-up for a burst. Any other line does nothing.
function capsRequestRefresher(load) {
  let inflight = false, pending = false;
  const run = async () => {
    inflight = true;
    try { await load(); } finally { inflight = false; }
    if (pending) { pending = false; run(); }
  };
  return (line) => {
    if (!capsRequestEventLine(line)) return;
    if (inflight) pending = true;
    else run();
  };
}
