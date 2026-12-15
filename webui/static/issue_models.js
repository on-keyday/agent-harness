// The issue list on the WebUI (docs/superpowers/specs/2026-12-09-issue-tracker-design.md):
// the pure helpers the Issues dialog and the 新規作成 issue tab arrange. Every
// word the dialog shows is rendered in Go (cli.Issue*) and only arranged here;
// the request a form makes is serialized to the verb's own argument line, so the
// grammar stays in Go (the bridge parses it again into the typed action).

// issueStateLabel is a row's state as `issue ls` words it: the Go cell, so a
// closed issue carries its reason (closed:task_succeeded, closed:dropped, …).
function issueStateLabel(row) {
  return String((row && row.state) || "");
}

// issueActions is the buttons a state shows, in order. An open issue can be
// answered (decide), have a way proposed, be dropped or be edited; a running
// one is the task's now and shows none; a closed one can be put back or
// deleted.
function issueActions(row) {
  switch (row && row.stateKind) {
    case "open": return ["propose", "decide", "drop", "edit"];
    case "closed": return ["reopen", "archive", "rm"];
    default: return [];
  }
}

// issueRowModel is one list row, as arranged text.
function issueRowModel(r) {
  return {
    id: r.id,
    idShort: String(r.id).slice(0, 8),
    state: issueStateLabel(r),
    stateKind: r.stateKind,
    title: r.title,
    repo: r.repo || "-",
    key: r.key || "",
    proposals: r.proposals,
    tasks: r.tasks,
    filed: r.filed,
    line: r.line,
    editedAtNs: r.editedAtNs || "",
  };
}

// issueDetailModel arranges the detail. The body is the filer's words, and the
// view labels them so (a task or an agent wrote it: data, not instructions).
function issueDetailModel(d) {
  return {
    id: d.id,
    row: issueRowModel(d.row),
    agent: d.agent || "",
    // The issue's own agent args, raw (an edit form fills from them).
    agentArgs: d.agentArgs || [],
    bodyLabel: "written by the filer",
    body: d.body || "",
    proposals: (d.proposals || []).map((p) => ({ n: p.n, text: p.text, by: p.by })),
    decision: d.decision || "",
    tasks: d.tasks || [],
    history: (d.history || []).map((text, n) => ({ n, text })),
    // An archived issue is read-only: it can be brought back or deleted, and
    // reopening it would reach the live list, where it is not.
    archived: !!d.archived,
    actions: d.archived ? ["unarchive", "rm"] : issueActions(d.row),
  };
}

// issueDeliverChoices is the decision form's delivery selector, first = the
// default (`issue decide --deliver`, whose grammar refuses any other word).
function issueDeliverChoices() {
  return [
    { value: "commit", label: "commit", title: "commit on its own branch, leave nothing uncommitted, do not land; uncommitted changes at the end close the issue as unfinished" },
    { value: "land", label: "land", title: "commit and land as the repository's rules say; uncommitted changes at the end close the issue as unfinished" },
    { value: "none", label: "none", title: "an investigation: leave nothing in the repository; not checked" },
  ];
}

// issueDecideRequest turns the decision form into the request: the issue id and
// the argument line `issue decide` parses. form: {id, proposal (number or null
// for none), text, deadline, deliver, authority, drop}, where authority is the new-session
// default the 新規作成 権限 panel holds ({caps, scope, scopeFor,
// grantConditions, delegateCaps, delegateScope, spawnDepth, maxDescendants}).
//
// `parse` is the bridge's parseCommand: the line is checked with the verb's own
// grammar BEFORE anything is sent, so a decision that names nothing is refused
// with the words the CLI uses (and the server would), not a second copy of them.
//
// drop: "do not do this". No task is started, so the argument line is the
// reason and the staleness check only: the proposal, deadline and authority are
// the task's and a drop refuses them (the grammar says so). A drop with no text
// is refused by the same grammar (--drop needs --text).
//
// task (32 hex, "" = start a new one) names an ended task to resume instead
// (`--task`, issue-tracker spec Amendment 4); resumeConversation adds
// `--resume-conversation`. The grammar refuses the second without the first.
//
// agent ("" = the issue's) and agentArgs (an array, one `--agent-arg` each)
// are the run's agent profile and per-task agent args for this decision only
// (`--agent` / `--agent-arg`, issue-tracker spec Amendment 7). A drop sends
// neither.
//
// The rest of `session new`'s run options (Amendment 14), each sent only when
// the form names it: kind ("oneshot" | "stream"; "" or "interactive" = the
// default), turnEnd ("" = any), quiet / blocked / queueTimeout (durations, ""
// = the default; queueTimeout "0" = none), and record / pty / worktree /
// inject ("on" | "off"; "" or "default" = the server's, the kind's or the
// root's). A drop sends none of them.
function issueDecideRequest(form, parse) {
  const t = [];
  if (form.drop) {
    t.push("--drop");
    const reason = String(form.text || "");
    if (reason.trim() !== "") t.push("--text", reason);
    if (form.seenEditedAt) t.push("--seen-edited-at", String(form.seenEditedAt));
    const dropTokens = [form.id, ...t];
    if (typeof parse === "function") {
      const b = parse(["issue", "decide", ...dropTokens]);
      if (b && b.error) throw new Error(b.error);
    }
    return { id: form.id, tokens: dropTokens };
  }
  if (form.proposal !== null && form.proposal !== undefined && form.proposal !== "") t.push("--proposal", String(form.proposal));
  const text = String(form.text || "");
  if (text.trim() !== "") t.push("--text", text);
  const dl = String(form.deadline || "").trim();
  if (dl) t.push("--deadline", dl);
  if (form.deliver) t.push("--deliver", String(form.deliver));
  if (form.seenEditedAt) t.push("--seen-edited-at", String(form.seenEditedAt));
  if (form.task) t.push("--task", String(form.task));
  if (form.resumeConversation) t.push("--resume-conversation");
  if (form.agent) t.push("--agent", String(form.agent));
  for (const arg of form.agentArgs || []) t.push("--agent-arg", String(arg));
  if (form.kind === "oneshot") t.push("--oneshot");
  if (form.kind === "stream") t.push("--stream");
  if (form.turnEnd) t.push("--turn-end", String(form.turnEnd));
  for (const [key, flag] of [["quiet", "--quiet"], ["blocked", "--blocked"], ["queueTimeout", "--queue-timeout"]]) {
    const v = String(form[key] || "").trim();
    if (v) t.push(flag, v);
  }
  for (const [key, on, off] of [["record", "--record", "--no-record"], ["pty", "--pty", "--no-pty"],
    ["worktree", "--worktree", "--no-worktree"], ["inject", "--inject", "--no-inject"]]) {
    if (form[key] === "on") t.push(on);
    else if (form[key] === "off") t.push(off);
  }
  const a = form.authority || {};
  if (a.caps) t.push("--caps", a.caps);
  if (a.scope) t.push("--scope", a.scope);
  for (const s of a.scopeFor || []) t.push("--scope-for", s);
  for (const g of a.grantConditions || []) t.push("--grant-condition", g);
  if (a.delegateCaps) t.push("--delegate-caps", a.delegateCaps);
  if (a.delegateScope) t.push("--delegate-scope", a.delegateScope);
  if (a.spawnDepth && a.spawnDepth !== "unbounded") t.push("--spawn-depth", String(a.spawnDepth));
  if (a.maxDescendants && a.maxDescendants !== "unbounded") t.push("--max-descendants", String(a.maxDescendants));
  const tokens = [form.id, ...t];
  if (typeof parse === "function") {
    const b = parse(["issue", "decide", ...tokens]);
    if (b && b.error) throw new Error(b.error);
  }
  return { id: form.id, tokens };
}

// issueResumableTasks is what a decision may name with --task: the snapshot's
// ended tasks (Succeeded / Failed / Cancelled, not a credential task), newest
// ended first, narrowed by a search text with the task list's rule
// (whitespace-separated terms, every one must hit the id, repo, status, agent,
// prompt or name). The server checks again (task_running / no_such_task).
function issueResumableTasks(tasks, text) {
  const ended = new Set(["Succeeded", "Failed", "Cancelled"]);
  const terms = String(text || "").trim().toLowerCase().split(/\s+/).filter(Boolean);
  return (tasks || [])
    .filter((t) => t && ended.has(t.status) && t.kind !== "Credential")
    .filter((t) => {
      if (!terms.length) return true;
      const keys = [t.id, t.repoPath, t.status, t.agentProfile, t.prompt, t.name]
        .map((v) => String(v || "").toLowerCase());
      return terms.every((term) => keys.some((k) => k.includes(term)));
    })
    .sort((a, b) => (Number(b.endedAt) || 0) - (Number(a.endedAt) || 0));
}

// issueResumeRowLabel is one row of that list: id8, status, repo, and what the
// task is: its name, else the issue that last ran it (an issue's prompt opens
// with the same boilerplate for every task, so its start says nothing), else
// the start of its prompt.
function issueResumeRowLabel(t) {
  const what = t.name || (t.issueId ? `issue=${String(t.issueId).slice(0, 8)}` : String(t.prompt || "").replace(/\s+/g, " ").slice(0, 40));
  return `${String(t.id).slice(0, 8)} ${t.status} ${t.repoPath || "-"} ${what}`;
}

// issueNewTokens is the 新規作成 issue tab as `issue new`'s argument line.
// form: {title, body, key, repo, agent, proposals: [text…]}.
function issueNewTokens(form) {
  const title = String(form.title || "").trim();
  if (!title) throw new Error("issue new: a title is required");
  const t = ["--title", title];
  if (String(form.body || "") !== "") t.push("--body", form.body);
  if (form.key) t.push("--key", form.key);
  if (form.repo) t.push("--repo", form.repo);
  if (form.agent) t.push("--agent", form.agent);
  for (const a of form.agentArgs || []) t.push("--agent-arg", String(a));
  for (const p of form.proposals || []) {
    const s = String(p || "").trim();
    if (s) t.push("--proposal", s);
  }
  return t;
}

// issueEditTokens is `issue edit`'s argument line for the fields that differ
// between was (as opened) and now: an edit keeps whatever is not named. A body
// emptied on purpose is said explicitly (--body ""). agentArgs (arrays) that
// differ are sent whole, since --agent-arg replaces the list; emptied, as the
// lone --agent-arg "" that clears it. proposals (arrays of texts, by number) are
// rewritten in place: a changed one is `--proposal N --text T`. The wire names
// one proposal per edit and a proposal is never emptied (there is no removing
// one), so two changed, or one emptied, throws with the reason instead.
function issueEditTokens(id, was, now) {
  const t = [id];
  for (const k of ["title", "repo", "agent"]) {
    if ((was[k] || "") !== (now[k] || "")) t.push(`--${k}`, now[k] || "");
  }
  if ((was.body || "") !== (now.body || "")) t.push("--body", now.body || "");
  const wa = was.agentArgs || [], na = now.agentArgs || [];
  if (JSON.stringify(wa) !== JSON.stringify(na)) {
    if (na.length === 0) t.push("--agent-arg", "");
    for (const a of na) t.push("--agent-arg", String(a));
  }
  const wp = was.proposals || [], np = now.proposals || [];
  const changed = wp.map((_, n) => n).filter((n) => n < np.length && String(np[n]) !== String(wp[n]));
  if (changed.length > 1) {
    throw new Error(`issue edit: proposals ${changed.map((n) => `[${n}]`).join(", ")} changed: an edit rewrites one proposal; save one, then edit again`);
  }
  if (changed.length === 1) {
    const n = changed[0], text = String(np[n]).trim();
    if (!text) throw new Error(`issue edit: proposal [${n}] cannot be emptied: there is no removing a proposal`);
    t.push("--proposal", String(n), "--text", text);
  }
  return t;
}

// taskIssueModel names the issue whose decision started a task, from the
// snapshot's raw issueId: issue=<id8> as an ls row prints it, the full id for
// the sheet. null when no issue started it — gated on the binding existing,
// never on its value.
function taskIssueModel(t) {
  if (!t || !t.issueId) return null;
  return { label: `issue=${t.issueId.slice(0, 8)}`, id: t.issueId };
}

// issueEventRefresher is what a watch line does to an open Issues dialog: a
// line naming an issue (`issue <id8> kind=…` from issues.status, or a task
// event tagged issue=<id8>) reloads it, coalesced — one load in flight and at
// most one follow-up for the burst that arrived meanwhile. A closed dialog and
// an unrelated line do nothing.
function issueEventRefresher({ isOpen, load }) {
  let inflight = false, pending = false;
  const run = async () => {
    inflight = true;
    try { await load(); } finally { inflight = false; }
    if (pending) { pending = false; run(); }
  };
  return (line) => {
    if (!isOpen() || !line || !(line.startsWith("issue ") || line.includes(" issue="))) return;
    if (inflight) pending = true;
    else run();
  };
}
