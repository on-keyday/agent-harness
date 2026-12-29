"use strict";

// Task row models: the now line, the lifecycle and program badges,
// tree-node progress, watcher banners, runner rows.

// taskNowModel is the "now" line under a task row: the task's self-reported
// progress with its server-computed age, and its window title. null means
// "not shown". A line never written ("0" stamp) shows nothing; a cleared one
// (empty text with a stamp) is cleared: true, which the row draws as a gray
// "(cleared)" MARKER — a styled element, never text — so it cannot be
// mistaken for a task that wrote "(cleared)" itself. The title shows on a
// live terminal. Ages mirror cli.AgeStr.
function taskNowModel(t) {
  const written = t.progressAt !== undefined && t.progressAt !== "0" && t.progressAt !== "";
  let age = null;
  if (written) {
    const ms = t.progressAgeMs || 0;
    if (ms >= 3600000) age = `${Math.floor(ms / 3600000)}h ago`;
    else if (ms >= 60000) age = `${Math.floor(ms / 60000)}m ago`;
    else age = `${Math.floor(ms / 1000)}s ago`;
  }
  return {
    progress: written ? (t.progress || "") : null,
    cleared: written && !t.progress,
    age,
    title: t.liveTerminal ? (t.title || "") : null,
  };
}

// programStatusLine is the program badge's tooltip, mirroring
// cli.ProgramDetail: the program's own OSC 7501 report, kind only with
// blocked, the msg when it sent one; null when it never reported.
function programStatusLine(t) {
  if (!t.programState) return null;
  let s = t.programState;
  if (t.programKind) s += ` (${t.programKind})`;
  if (t.programMsg) s += ` — ${t.programMsg}`;
  return s;
}

// taskLifecycleModel is the lifecycle badge, mirroring cli.LifecycleBadge:
// work / wait / ready / err with the short age, null for one that has ended.
// Unlike the CLI and the TUI it is also null for a task that never reported:
// here the badge appears only when there is a report, as the program badge
// does, rather than as lc:- (D28 (5)). The words are not the wire names so
// `ready` cannot be read as the activity badge's `idle:3m`. attention marks the
// two that ask for the operator, quiet the one that needs no look.
function taskLifecycleModel(t) {
  if (["Succeeded", "Failed", "Cancelled"].includes(t.status)) return null;
  if (!t.lifecycleAt || t.lifecycleAt === "0") return null;
  const word = { working: "work", waiting: "wait", idle: "ready", error: "err" }[t.lifecycle];
  if (!word) return null;
  const ms = t.lifecycleAgeMs || 0;
  const age = ms >= 60000 ? `${Math.floor(ms / 60000)}m` : `${Math.floor(ms / 1000)}s`;
  return { text: `${word}:${age}`, attention: word === "wait" || word === "err", quiet: word === "work" };
}

// taskProgramModel is the program badge beside it, mirroring cli.ProgramStr:
// `prog blocked:question`, kind only with blocked; the full line, msg
// included, as its tooltip. null without a live terminal or a report. Its
// colors follow the lifecycle badge's three tiers, since for an agent without
// hooks this badge is the only state on the row: blocked / error ask for the
// operator like wait / err, idle / done wait for the next prompt like ready,
// and only working is quiet.
function taskProgramModel(t) {
  if (!t.liveTerminal || !t.programState) return null;
  const s = t.programState;
  return {
    text: `prog ${s}${t.programKind ? ":" + t.programKind : ""}`,
    attention: s === "blocked" || s === "error",
    quiet: s === "working",
    tooltip: programStatusLine(t),
  };
}

// stateBadgeColor is a lifecycle / program badge's colour, by the three tiers
// the TUI uses too: asking for the operator (wait, err, prog blocked / error)
// the Failed red, busy (work, prog working) gray, waiting for the next prompt
// (ready, prog idle / done) the default task blue (taskStatusColor's values).
// Not yellow / green as in the TUI: those are the Detached / Running status
// colours on the same row here, and a badge in them read as a status. "" for
// no badge.
function stateBadgeColor(b) {
  if (!b) return "";
  return b.attention ? "#f14c4c" : b.quiet ? "#888" : "#61afef";
}

// paneAboutText is a session pane header's About text, mirroring the TUI's
// (tui aboutCell): the progress line with its age, else the live window title
// marked "(title)" (a title comes from the first prompt and drifts from the
// work, so it is labelled), else "" -- a pane is already a session, and a
// placeholder like <interactive> would add nothing.
function paneAboutText(t) {
  const now = taskNowModel(t || {});
  if (now.progress) return `${now.progress} (${now.age})`;
  if (now.title) return `(title) ${now.title}`;
  return "";
}

// paneStateBadge is a session pane header's badge: the lifecycle badge, or for
// an agent with no hooks its program's report (the TUI's Life cell rule).
function paneStateBadge(t) {
  return taskLifecycleModel(t) || taskProgramModel(t);
}

// resumeRegrantFlags decides what a resume re-grants: caps when the caller
// gave caps, the scope when it gave a scope or a scope-for, nothing otherwise.
// null means "not given" (a typed flag, or the resume dialog's open override);
// a new task and an exact resume re-grant nothing.
function resumeRegrantFlags({ resumeTaskId, resumeExact, caps, scope, scopeFor }) {
  const on = !!resumeTaskId && !resumeExact;
  return {
    resumeCapsOverride: on && caps !== null && caps !== undefined,
    scopePresent: on && ((scope !== null && scope !== undefined) || (scopeFor !== null && scopeFor !== undefined)),
  };
}

// sessionScopeFields fills the scope and scope-for a request carries. A fresh
// spawn takes the half not given from the 新規作成 panel. A resume never does:
// the server writes the scope and its overrides together (one presence bit),
// so a panel value filled into the other half would rewrite the task's own --
// the half not given is the default ("" = subtree, no overrides), as on the CLI.
// The grant conditions belong to the overrides and go wherever they go: typed
// overrides carry only typed conditions, the panel's carry the panel's.
function sessionScopeFields({ resumeTaskId, scope, scopeFor, grantConditions }, panel) {
  const given = (v) => v !== null && v !== undefined;
  const conds = given(scopeFor) ? (given(grantConditions) ? grantConditions : [])
    : (resumeTaskId ? [] : (panel.grantConditions || []));
  if (resumeTaskId) {
    return { scope: given(scope) ? scope : "", scopeFor: given(scopeFor) ? scopeFor : [], grantConditions: conds };
  }
  return {
    scope: given(scope) ? scope : panel.scope,
    scopeFor: given(scopeFor) ? scopeFor : panel.scopeFor,
    grantConditions: conds,
  };
}

// conditionKindForCaps is the grant-condition kind an override row may carry,
// by its capability names: actions for exec_run / exec_host; to (host and port) for
// the four port-forward bits and runner_admin in any combination; runners
// (a runner and an operation) for runner_maint; shown (the runners it shows)
// for runner_view; agents (the agent profiles it may start, and the args) for
// spawn, resume and resume_exact; stores (the transcript stores it reads) for
// transcript_read; "" otherwise -- so a row cannot build a condition the server would refuse as
// inapplicable (grant conditions C9, C14 as amended 2026-12-22).
function conditionKindForCaps(names) {
  if (!names || names.length === 0) return "";
  if (names.every((n) => n === "exec_run" || n === "exec_host")) return "actions";
  if (names.every((n) => /^forward_(local|remote)(_host)?$/.test(n) || n === "runner_admin")) return "to";
  if (names.every((n) => n === "runner_maint")) return "runners";
  if (names.every((n) => n === "runner_view")) return "shown";
  if (names.every((n) => n === "spawn" || n === "resume" || n === "resume_exact")) return "agents";
  if (names.every((n) => n === "transcript_read")) return "stores";
  return "";
}

// conditionEditRefusal is why an override row holding cond may not go from the
// capabilities `before` to `after` (names), "" when it may: the new bits would
// not take the condition, and the row without it grants more. A row with no
// condition, and one left with no capability, are never refused.
function conditionEditRefusal(before, after, cond) {
  const c = String(cond || "").trim();
  if (!c || !after || after.length === 0) return "";
  const kind = conditionKindForCaps(after);
  if (kind && kind === conditionKindForCaps(before)) return "";
  return `この行には条件がある (${c})。別の行に足すか、先に条件を外す`;
}

// TO_CONDITION_TITLE says what a host and port condition bounds, for the
// title of every control that edits one.
const TO_CONDITION_TITLE = "この絞り込みが使える接続先の host と port。forward_local と forward_local_host は runner が接続する先、forward_remote と forward_remote_host は runner が待ち受けるアドレス (指定なしは 127.0.0.1)、runner_admin は dial record に書ける接続先。"
  + "host は 名前、.ドメイン (その下すべて)、IP アドレス、CIDR (10.0.0.0/24 など)、* (どの host も)。名前は解決しないので、名前の条件は IP に、IP の条件は名前に一致しない。port は P、P-Q、* (どの port も)";

// conditionInputHint is the typed condition field's placeholder and title for
// a kind that is typed (to, runners, shown, agents and stores, on the old page's one field; the new
// page uses item chips and a checklist); null for one that is not. label is
// the old page's text before the field.
function conditionInputHint(kind) {
  // The field holds the items only; conditionFromField adds the kind word.
  if (kind === "to") {
    return {
      label: "条件: 接続先の host:port (任意) ",
      placeholder: "db.internal:5432,*:8000-8100,[::1]:22",
      title: TO_CONDITION_TITLE + "。HOST:PORT をカンマ区切り (':' を含むアドレスは [ ] で囲む)。空 = 条件なし",
    };
  }
  if (kind === "runners") {
    return {
      label: "条件: 対象の runner と操作 (任意) ",
      placeholder: "gate-1:update,gate-2:*",
      title: "runner maint / runner update を使える runner と操作。RUNNER:OP をカンマ区切り。RUNNER は鍵のラベル、鍵の先頭 8 桁以上の hex、または * (scope が届くどの runner も)。"
        + "名指しした runner には scope に関係なく届く。OP は update などの操作名、または * (どの操作も)。空 = 条件なし",
    };
  }
  if (kind === "shown") {
    return {
      label: "条件: 見せる runner (任意) ",
      placeholder: "gate-1,gate-2",
      title: "runner_view が見せる runner。RUNNER をカンマ区切り (最大 8)。RUNNER は鍵のラベル、または鍵の先頭 8 桁以上の hex。"
        + "ほかの runner は一覧・接続・ログなど runner についてのどの答えにも出ない。空 = 条件なし (どの runner も見せる)",
    };
  }
  if (kind === "agents") {
    return {
      label: "条件: 起動できる agent (spawn は必須) ",
      placeholder: "sandbox-claude,sandbox-bash+args:--model:opus",
      title: "起動・再開できる agent の profile 名。カンマ区切り (最大 8)。--agent-arg は既定で拒否され、許すものだけを +args: の後に書く"
        + " (1 組の引数は : で、組どうしは , で区切る。--model opus は --model:opus。, : + % と空白は %XX)。空 = 条件なし (どの agent も)。spawn の絞り込みは条件なしでは受け付けられない",
    };
  }
  if (kind === "stores") {
    return {
      label: "条件: 読める transcript の種類 (任意) ",
      placeholder: "claude,codex",
      title: "transcript_read が読める transcript store の種類。カンマ区切り (最大 8)。ls / get / time / usage のどれも、ほかの種類の記録を返さない。空 = 条件なし (どの種類も)",
    };
  }
  return null;
}

// conditionForOverride is the condition ("to:…" / "actions:…") a task's
// grantConditionSpecs hold for the override whose capability list is exactly
// capsLabel, "" when it has none.
function conditionForOverride(capsLabel, specs) {
  for (const s of specs || []) {
    const eq = s.indexOf("=");
    if (eq >= 0 && s.slice(0, eq) === capsLabel) return s.slice(eq + 1);
  }
  return "";
}

// orderedRowsModel lays the task list out from harness.orderTasks' groups
// ([{group, ids}], ordered by Go's cli.OrderTasks): a {head} row before each
// labelled group, counting the rows under it, then a {task} row per task.
// tasks are the rows the filter admits; a group id not among them is skipped,
// and a task no group named (the wasm's snapshot lagged the page's) is kept,
// last and without a header.
function orderedRowsModel(groups, tasks) {
  const byId = new Map(tasks.map((t) => [t.id, t]));
  const seen = new Set();
  const rows = [];
  for (const g of groups || []) {
    const members = [];
    for (const id of g.ids || []) {
      const t = byId.get(id);
      if (t && !seen.has(id)) {
        seen.add(id);
        members.push({ task: t });
      }
    }
    if (members.length === 0) continue;
    if (g.group) rows.push({ head: `${g.group} (${members.length})` });
    rows.push(...members);
  }
  for (const t of tasks) if (!seen.has(t.id)) rows.push({ task: t });
  return rows;
}

// treeNodeProgress is what a task-tree node shows of the task's progress: a
// fourth line cut to the node's slot (a node is 132px wide), and tooltip lines
// with the full text, its age and the window title. Built on taskNowModel, so
// the tree and the list agree: never written shows no line, cleared is the
// same gray "(cleared)" marker. null when there is nothing to show at all.
const TREE_PROGRESS_MAX = 20;
function treeNodeProgress(t) {
  const now = taskNowModel(t);
  if (now.progress === null && now.title === null) return null;
  const tooltip = [];
  let line = null;
  if (now.progress !== null) {
    if (now.cleared) {
      line = "(cleared)";
      tooltip.push(`progress: (cleared) (${now.age})`);
    } else {
      const chars = Array.from(now.progress);
      line = chars.length > TREE_PROGRESS_MAX ? chars.slice(0, TREE_PROGRESS_MAX - 1).join("") + "…" : now.progress;
      tooltip.push(`progress: ${now.progress} (${now.age})`);
    }
  }
  if (now.title) tooltip.push(`title: ${now.title}`);
  if (line === null && tooltip.length === 0) return null;
  return { line, cleared: now.cleared, tooltip };
}

// watcherWaitsFor is the condition cell of a watcher row. The wording is Go's
// (cli.AwaitWatcherWaitsFor), carried on the snapshot row as waits_for, so the
// page never respells it.
function watcherWaitsFor(w) {
  return w.waits_for;
}

// taskEventBanner is the command-output line for a task event, or null for a
// routine one: a busy/idle edge, a progress write, a usage report or a schedule binding change fires per session per
// change, and a banner each time would bury the lifecycle lines. The caller
// still refreshes for the routine kinds that change a row's text.
function taskEventBanner(line) {
  if (!line || line.includes("kind=TaskActivity") || line.includes("kind=TaskProgress") ||
      line.includes("kind=TaskLifecycle") || line.includes("kind=TaskSchedule") ||
      line.includes("kind=TaskUsage")) return null;
  return line;
}

// canArmProgress: await-progress needs no live session (a oneshot task writes
// progress too), so any task that can still write — any non-terminal one —
// can be watched.
function canArmProgress(t) {
  return !["Succeeded", "Failed", "Cancelled"].includes(t.status);
}

// watchChoices is the one watch menu (🔔): what a task can be watched for.
// The four await-idle signals need a live session; the next progress line
// works on any task that can still write. The CLI keeps the two verbs apart;
// the page asks one question — "wake me when what?". The TUI's `w`/`W`
// picker offers the same five in the same order.
const WATCH_CHOICES = [
  { key: "quiet", label: "出力が止まったら", signal: "quiet" },
  { key: "lifecycle", label: "hook が turn の終わりを報告したら", signal: "lifecycle" },
  { key: "program", label: "program が状態で知らせたら", signal: "program" },
  { key: "any", label: "どれか早いもの", signal: "any" },
  { key: "progress", label: "次の進捗行が書かれたら", progress: true },
];
function watchChoices(t) {
  const live = (t.kind === "Interactive" || t.kind === "Oneshot" || t.kind === "Stream") &&
    (t.status === "Running" || t.status === "Detached");
  return WATCH_CHOICES.filter((c) => (c.progress ? canArmProgress(t) : live));
}

// watchArm is the bridge call a choice makes: the verb and its options. Every
// menu arm notifies (the menu is the "tell me later" button); the progress
// baseline is the row's progressAt, an exact decimal string.
function watchArm(c, t) {
  if (c.progress) return { fn: "awaitProgress", opts: { taskId: t.id, since: t.progressAt || "0", sink: "notify" } };
  return { fn: "awaitIdle", opts: { taskId: t.id, sink: "notify", signal: c.signal } };
}

// canClearProgress: the sheet offers to empty a line only when there is one;
// whether this operator may (cancel + scope) is the server's answer.
function canClearProgress(t) {
  return !!t.progress && t.progressAt !== undefined && t.progressAt !== "0" && t.progressAt !== "";
}

// runnerRowModel is what one runner row in the Runners list shows, before any
// DOM: the list is rows like the task list's, and this keeps what a row says
// separate from how it is drawn. A field a runner did not report reads as
// that, not as blank: "-" host and id, "unknown" os, "(any)" roots.
function runnerRowModel(r) {
  let agents = (r.agentProfiles && r.agentProfiles.length > 0) ? r.agentProfiles.slice() : [];
  if (agents.length === 0 && r.agentBin) agents = [r.agentBin];
  return {
    status: r.status,
    host: r.hostname || "-",
    // Always shown, "unknown" included: a runner has a platform whether or
    // not it reported one, and it decides which shell an `ssh host cmd`
    // reaches on it.
    os: r.goos || "unknown",
    // The commit the runner process runs, as `ls` prints rev= (12 hex,
    // "unreported" / "unstamped" spelled out by the bridge), and the full
    // commit with its meaning for a tooltip or detail line.
    rev: r.rev || "-",
    revDetail: r.revDetail || "-",
    load: `${r.tasks}/${r.maxTasks}`,
    full: r.maxTasks > 0 && r.tasks >= r.maxTasks,
    // Drained: given no new task (runner drain); load says what is left on it.
    // The button both pages draw is the other way round.
    draining: r.status === "Draining",
    drainLabel: r.status === "Draining" ? "▶ Undrain" : "⏸ Drain",
    drainTitle: r.status === "Draining"
      ? "give this runner new tasks again (runner drain --off); its restart does too"
      : "give this runner no new task, before a restart of it; what it runs goes on (runner drain)",
    // No runner-wide "+skills": whether a task gets the skills is its root's
    // setting, which rootLabels marks per root (cli.RootLabel).
    agents,
    // rootLabels: the roots as `ls` marks them (cli.RootLabel); roots is the
    // bare paths, which the selects match repos against.
    roots: (r.rootLabels && r.rootLabels.length > 0) ? r.rootLabels.slice()
      : (r.roots && r.roots.length > 0) ? r.roots.slice() : ["(any)"],
    id: r.id ? r.id.slice(0, 8) : "-",
    cid: r.cid || "-",
    // The enrolled key's label or its prefix — the same string `ls` prints
    // as key=, rendered by the bridge (cli.RunnerKeyStr).
    key: r.keyLabel || "-",
    // What this runner's machine offers — the string `ls` prints as maint=
    // (maintenance operations, cli.MaintOpsStr); "none" is a reading, not an
    // absence.
    maint: (r.maint && r.maint.text) || "none",
    // Each operation's last record ({name, text}, ls last_<name>=); empty
    // when none since the server started.
    lastMaint: (r.maint && r.maint.records) ? r.maint.records.slice() : [],
    // The tasks the runner's key binds it to — the string `ls` prints as
    // binding=, rendered by the bridge (cli.BindingLabel). "unbound" is an
    // answer, so it is shown, never left out.
    binding: r.binding || "unbound",
    // Whose tasks it takes, as `ls` prints serves=.
    serves: r.serves || "operator",
    // How it is connected — in / out / dial:<id> / via:<id>, the string `ls`
    // prints as link=, rendered by the bridge (cli.RunnerLinkStr).
    link: r.link || "-",
    // The dial-record URL a named cid (@<hex>) stands for, as `ls` prints
    // target=; "" when the runner has none.
    target: r.linkTarget || "",
    // The runner this one is reached through, as `ls` prints relay= (8 hex): a dial
    // record's runner behind another record's. A one-shot via runner says so in link
    // (via:<id>) and the bridge leaves linkVia empty for a direct one.
    relay: r.linkVia && r.link && !r.link.startsWith("via:") ? r.linkVia.slice(0, 8) : "",
    // Why the runner's last reread of its roots file failed; "" when it read
    // well (roots-reload spec R4). Its roots above are then the ones in use.
    rootsFileError: r.rootsFileError || "",
    // The same for its agents file: `agents` is then the list in use.
    agentsFileError: r.agentsFileError || "",
    // The runner's machine as the bridge rendered it (cli.HostReading: the
    // gauges, the ls fields, the detail lines, stale); null when it has
    // reported none, which the next page's runners screen shows as
    // "unreported", never as nothing. The old page draws none of it: it takes
    // bug fixes only (next/kernel/ratchet_test.mjs).
    machine: r.host || null,
  };
}

// runnerTasks is the live tasks a runner holds, for its row in the Runners
// list: joined on identity (task.assignedTo is the runner's id), live only and
// in id order — the rule tasksOnRunner applies for the connection view.
function runnerTasks(tasks, runnerId) {
  if (!runnerId) return [];
  return (tasks || [])
    .filter((t) => isActiveTask(t) && t.assignedTo === runnerId)
    .sort((a, b) => (a.id < b.id ? -1 : a.id > b.id ? 1 : 0))
    .map((t) => ({ id: t.id, status: t.status, agent: agentLabel(t.agentProfile, t.skillsInjected), repoPath: t.repoPath || "" }));
}

function runnerStatusColor(status) {
  switch (status) {
    case "Idle":    return "#2d5";
    case "Busy":
    case "Draining": return "#e5c07b";
    case "Offline": return "#888";
    default:        return "#61afef";
  }
}

// runnerMetaLine is the line under a runner's row: its id, key, binding, how it is connected
// (link=, a URL's target=, and relay= for a record's runner behind another record's) and its cid.
function runnerMetaLine(m) {
  return `${m.id}…  key=${m.key}  binding=${m.binding}  serves=${m.serves}  link=${m.link}${m.target ? `  target=${m.target}` : ""}${m.relay ? `  relay=${m.relay}` : ""}  ${m.cid}`;
}

// renderRunnerRows draws the Runners list into container, one row per runner:
// status and host, then the agents it offers as chips, then its roots one per
// line, then its id and connection, then the live tasks it holds. The runner
// row itself is display only; a task line jumps to that task's row (via.onTask).
// via carries what lives in the page's scope: tasks, statusColor, repoTail.
function renderRunnerRows(container, runners, via) {
  const v = via || {};
  container.innerHTML = "";
  const say = (text) => {
    const el = document.createElement("div");
    el.className = "task-empty";
    el.textContent = text;
    container.appendChild(el);
  };
  // The grant shows named runners only (runners_limited): said above the rows,
  // and above "(none)" when none of them is connected.
  if (v.noteText) say(v.noteText);
  if (!runners || runners.length === 0) {
    // A list withheld for want of runner_view says so (runner-view spec D7).
    say(v.emptyText || "(none)");
    return;
  }
  const span = (cls, text) => {
    const el = document.createElement("span");
    el.className = cls;
    el.textContent = text;
    return el;
  };
  for (const r of runners) {
    const m = runnerRowModel(r);
    const row = document.createElement("div");
    row.className = "runner-row";
    row.title = r.id || "";

    const line1 = document.createElement("div");
    line1.className = "runner-row-line1";
    const dot = span("task-status-dot", "");
    dot.style.background = runnerStatusColor(m.status);
    const st = span("task-status-label", m.status);
    st.style.color = runnerStatusColor(m.status);
    const load = span(m.full ? "runner-load is-full" : "runner-load", m.load);
    const rev = span("runner-os", `rev=${m.rev}`);
    rev.title = m.revDetail;
    // How the build stands to the server's, as `ls` prints vs-server=
    // (cli.BuildRelation.Token: same / 3-older / 2-newer / diverged / differs
    // / unknown), its sentence and the build's place in the history on hover.
    const vs = span("runner-os", `vs-server=${r.revVsToken || "unknown"}`);
    vs.title = [r.revVsDetail, r.revOrder].filter(Boolean).join("\n");
    line1.append(dot, st, span("runner-host", m.host), load, span("runner-os", m.os), rev, vs);
    const button = (on, text, title) => {
      if (!on) return;
      const b = document.createElement("button");
      b.type = "button";
      b.className = "cap-quick";
      b.textContent = text;
      b.title = title;
      b.addEventListener("click", (e) => { e.stopPropagation(); on(r); });
      line1.appendChild(b);
    };
    button(v.onLog, "📜 Log", "read this runner's process log (runner log)");
    button(v.onDrain, m.drainLabel, m.drainTitle);
    button(v.onKick, "⏏ Kick", "make this runner leave: it ends its tasks and exits (runner kick)");

    const agents = document.createElement("div");
    agents.className = "runner-agents";
    for (const a of m.agents) agents.appendChild(span("runner-agent-chip", a));
    if (m.agentsFileError) agents.appendChild(span("task-err", `agents file: not reread — ${m.agentsFileError}`));

    const roots = document.createElement("div");
    roots.className = "runner-roots";
    for (const root of m.roots) roots.appendChild(span("runner-root", root));
    if (m.rootsFileError) roots.appendChild(span("task-err", `roots file: not reread — ${m.rootsFileError}`));

    const meta = document.createElement("div");
    meta.className = "task-row-meta";
    meta.textContent = runnerMetaLine(m);

    row.append(line1, agents, roots, meta);
    // Nothing for a runner holding no task: its load already reads 0/N.
    for (const t of runnerTasks(v.tasks, r.id)) {
      const line = document.createElement("div");
      line.className = "runner-task";
      line.title = t.id;
      const tdot = span("task-status-dot", "");
      if (v.statusColor) tdot.style.background = v.statusColor(t.status);
      const tst = span("task-status-label", t.status);
      if (v.statusColor) tst.style.color = v.statusColor(t.status);
      line.append(tdot, tst, span("runner-task-id", t.id.slice(0, 8) + "…"), span("task-agent", t.agent),
        span("runner-task-repo", v.repoTail ? v.repoTail(t.repoPath) : t.repoPath));
      if (v.onTask) line.addEventListener("click", () => v.onTask(t.id));
      row.appendChild(line);
    }
    container.appendChild(row);
  }
}

// --- PTY records (pillar A spec, A-D28) -------------------------------------

// composeRecordOption is Compose's record select as the open's `record`
// option: "" (the server's --record default), "on" or "off".
function composeRecordOption(v) {
  return v === "on" || v === "off" ? v : "";
}

// composePtyOption is Compose's PTY select as the open's `pty` option (A-D33):
// "" (the mode's default, which the server resolves), "on" or "off".
function composePtyOption(v) {
  return v === "on" || v === "off" ? v : "";
}

// composeLayoutOption is Compose's worktree / inject select as the open's
// option (roots-file spec D10): "" (the recorded mode, or the root's), "on"
// or "off".
function composeLayoutOption(v) {
  return v === "on" || v === "off" ? v : "";
}

// composeBoxesFromTask is the kind half of prefilling the Resume… dialog from
// a task: the stream box, the one-shot box (A3, A-D29) and the PTY select
// (A-D33) each say what its last run was. The select names the PTY choice only where it differs
// from the mode's default (a PTY for an interactive run, none for a one-shot),
// so the prefilled open resolves to what the last run had.
function composeBoxesFromTask(t) {
  const stream = !!t && t.kind === "Stream";
  const oneshot = !!t && (t.kind === "Oneshot" || !!t.oneshot);
  let pty = "default";
  if (t && !stream && !!t.noPty !== oneshot) pty = t.noPty ? "off" : "on";
  return { stream, oneshot, pty };
}

// recordDownloadName names a downloaded record by its task and run.
function recordDownloadName(taskId, run, format) {
  const ext = { asciicast: "cast", text: "txt" }[format] || "raw";
  return `${String(taskId).slice(0, 8)}-run${run}.${ext}`;
}

// --- Agent transcripts (pillar B) --------------------------------------------

// transcriptDownloadName names a downloaded transcript by its task, agent and
// session: the whole session as a .tar, one file by its own base name (a
// companion's directories do not become the download's).
function transcriptDownloadName(taskId, agent, session, file) {
  const head = `${String(taskId).slice(0, 8)}-${agent}-${String(session).slice(0, 8)}`;
  if (!file) return `${head}.tar`;
  const parts = String(file).split("/");
  return `${head}-${parts[parts.length - 1]}`;
}

// transcriptSheetModel is what the transcripts dialog shows for a task's
// agent sessions, newest first: each session's row (rendered in Go as
// `transcript ls` renders it) with its actions, the files of each session the
// operator opened (null when not opened), and the note naming any store that
// could not be read.
function transcriptSheetModel(list, filesBySession) {
  const files = filesBySession || new Map();
  const sessions = [...((list && list.sessions) || [])].sort((a, b) => (b.updatedMs || 0) - (a.updatedMs || 0));
  return {
    note: (list && list.note) || "",
    rows: sessions.map((s) => ({
      agent: s.agent,
      id: s.id,
      text: s.row,
      actions: ["files", "tar"],
      files: files.has(s.id) ? files.get(s.id).map((f) => ({ name: f.name, text: f.row })) : null,
    })),
  };
}

// recordSheetModel is what the task sheet shows for a task's records: each
// record's row (size and expiry, rendered in Go as `record ls` renders it)
// with what can be done to it, and which switch a live terminal offers ("on",
// "off", or "" when there is no live terminal to record).
function recordSheetModel(t, recs) {
  const live = !!t.liveTerminal && (t.status === "Running" || t.status === "Detached");
  return {
    rows: (recs || []).map((r) => ({
      run: r.run,
      text: r.row + (r.recording ? "  (recording)" : ""),
      actions: ["raw", "asciicast", "text", "keep", "delete"],
    })),
    switchTo: live ? (t.recording ? "off" : "on") : "",
  };
}

// --- Server-kept cron schedules (pillar S) -------------------------------------
//
// Every word here was rendered in Go (cli.Schedule*Cell, cli.ScheduleDetailParts
// -- the cells the TUI table and `schedule ls` / `schedule show` print); these
// models only arrange it, so the page holds no second spelling of a time, a
// task cell or a wait statistic.

// scheduleRowModel is one row of the Schedules dialog from the bridge's row.
// taskLink is true only for a bound task, whose id the row can open; a
// schedule with no task yet says so in words (created-at-first-firing,
// no-task), never a blank cell. Nothing is dropped at zero: a schedule that
// never fired reads last=none, one with nothing due next=none.
function scheduleRowModel(r) {
  const bound = r.taskState === "bound" && !!r.taskId;
  return {
    id: r.id,
    id8: String(r.id).slice(0, 8),
    cron: r.cron,
    zone: r.tz,
    next: r.next,
    last: r.last,
    taskText: r.task,
    taskId: bound ? r.taskId : "",
    taskLink: bound,
    taskState: r.taskState,
    agent: r.agent,
    repo: r.repo,
    about: r.about,
    line: r.line,
  };
}

// scheduleDetailModel is the dialog's detail view: the definition lines, the
// wait statistics, and the history in the order Go rendered it (oldest first,
// each time in the schedule's zone with its absolute instant beside it).
function scheduleDetailModel(d) {
  return {
    id: d.id,
    head: [...(d.head || [])],
    waits: d.waits,
    waitN: d.waitN || 0,
    waitMedianMs: d.waitMedianMs || 0,
    waitMaxMs: d.waitMaxMs || 0,
    historyTitle: d.historyTitle,
    history: (d.history || []).map((text, n) => ({ n, text })),
  };
}

// taskScheduleModel names the schedule a task is bound to, from the snapshot's
// raw scheduleId: schedule=<id8> as an ls row prints it, the full id for the
// sheet. null only when the task is bound to none -- gated on the binding
// existing, never on its value.
function taskScheduleModel(t) {
  if (!t || !t.scheduleId) return null;
  return { label: `schedule=${t.scheduleId.slice(0, 8)}`, id: t.scheduleId };
}

// taskEventRefreshes says whether a watch event re-reads the rows. Every
// kind does -- a task_schedule event (a binding changed) included, since the
// row's schedule= comes from the snapshot -- except a busy/idle edge, which
// fires per session per change and is kept current by the poll.
function taskEventRefreshes(line) {
  return !(line && line.includes("kind=TaskActivity"));
}

// scheduleZoneOptions is Compose's zone select: the server's own zone first as
// the empty value (the page cannot read it; the server resolves "" to it and
// stores it by name), then the IANA names the browser knows.
function scheduleZoneOptions(zones) {
  return [{ value: "", label: "(server's zone)" }, ...(zones || []).map((z) => ({ value: z, label: z }))];
}

// composeScheduleTokens serializes Compose's form to the argument line of
// `schedule new`, so the PARSER stays in Go (cli/verb) and the form cannot
// accept what the CLI refuses. A foreground-only option is refused here with a
// message instead of being dropped.
function composeScheduleTokens(f) {
  const t = ["--cron", String(f.cron).trim()];
  const tz = String(f.tz || "").trim();
  if (tz) t.push("--tz", tz);
  if (f.task) t.push("--task", f.task);
  else if (f.repo) t.push("--repo", f.repo);
  else throw new Error("schedule: select a repo (or pick a task under 対象 to bind it)");
  if (f.host) t.push("--host", f.host);
  if (f.agent) t.push("--agent", f.agent);
  for (const a of f.agentArgs || []) t.push("--agent-arg", a);
  if (f.prompt) t.push("--prompt", f.prompt);
  if (f.deadline) t.push("--deadline", f.deadline);
  if (f.turnEnd) t.push("--turn-end", f.turnEnd);
  if (f.quiet) t.push("--quiet", f.quiet);
  if (f.blocked) t.push("--blocked", f.blocked);
  if (f.queueTimeout) t.push("--queue-timeout", f.queueTimeout);
  if (f.oneshot) t.push("--oneshot");
  // The task kind each firing runs (2026-11-17-schedule-stream-kind-design.md).
  if (f.stream) t.push("--stream");
  if (f.record === "on") t.push("--record");
  else if (f.record === "off") t.push("--no-record");
  if (f.pty === "on") t.push("--pty");
  else if (f.pty === "off") t.push("--no-pty");
  if (f.worktree === "on") t.push("--worktree");
  else if (f.worktree === "off") t.push("--no-worktree");
  if (f.inject === "on") t.push("--inject");
  else if (f.inject === "off") t.push("--no-inject");
  if (f.resumeConversation) t.push("--resume-conversation");
  // The authority block, as the chips and pickers hold it: the stored
  // authority is bounded by the operator's, from the same flags session new has.
  if (f.caps) t.push("--caps", f.caps);
  if (f.scope) t.push("--scope", f.scope);
  for (const s of f.scopeFor || []) t.push("--scope-for", s);
  for (const g of f.grantConditions || []) t.push("--grant-condition", g);
  if (f.delegateCaps) t.push("--delegate-caps", f.delegateCaps);
  if (f.delegateScope) t.push("--delegate-scope", f.delegateScope);
  if (f.spawnDepth && f.spawnDepth !== "unbounded") t.push("--spawn-depth", f.spawnDepth);
  if (f.maxDescendants && f.maxDescendants !== "unbounded") t.push("--max-descendants", f.maxDescendants);
  return t;
}

// --- Schedules: refresh, failures, Compose routing (pillar S, fix round 1) ----

// scheduleEventRefresher is what a task event does to an open Schedules
// dialog: an event naming a schedule (kind=TaskSchedule, or any event of a
// bound task, which the watch line tags schedule=<id8>) reloads the dialog,
// coalesced -- one load in flight and at most one follow-up for the burst that
// arrived meanwhile. A closed dialog and an unbound task's event do nothing.
function scheduleEventRefresher({ isOpen, load }) {
  let inflight = false, pending = false;
  const run = async () => {
    inflight = true;
    try { await load(); } finally { inflight = false; }
    if (pending) { pending = false; run(); }
  };
  return (line) => {
    if (!isOpen() || !line || !(line.includes("kind=TaskSchedule") || line.includes(" schedule="))) return;
    if (inflight) pending = true;
    else run();
  };
}

// scheduleFailureLine is a failed Run now / Delete as the result surface says
// it: the verb and the schedule (id8), then cli's status and message without
// its own `<verb>: ` prefix, as the TUI's scheduleFailureLine words it.
function scheduleFailureLine(verbName, id, err) {
  const msg = String((err && err.message) || err);
  return `${verbName} ${String(id).slice(0, 8)}: ${msg.startsWith(verbName + ": ") ? msg.slice(verbName.length + 2) : msg}`;
}

// The 新規作成 (Compose) form's tabs. The tab alone decides what the button
// does, and the button names it: no field's content changes the action.
// The tabs are WHAT the button makes: a session, or a schedule. The task
// kind (interactive / one-shot / event-stream) and the run mode (foreground /
// background) are one choice each inside them, as `session new` takes them
// (--oneshot / --stream, --background): one value each, so a pair the server
// refuses (one-shot with event-stream) cannot be picked.
const COMPOSE_TABS = ["session", "schedule", "issue"];

// The fields every tab reads, and each tab's own. Keys are composeForm()'s;
// the authority panel, the PTY record and the worktree / inject choice are
// shared and always read (a directory is made for every kind).
const COMPOSE_SHARED_FIELDS = ["repo", "host", "agent", "agentArgs", "prompt", "record", "worktree", "inject",
  "caps", "scope", "scopeFor", "grantConditions", "delegateCaps", "delegateScope", "spawnDepth", "maxDescendants",
  "authority", "misc"];
const COMPOSE_COND_FIELDS = ["deadline", "turnEnd", "quiet", "blocked", "queueTimeout"];

// composeTabModel is a tab's button label, its action and the fields it reads,
// given the kind and run mode chosen in it (choice: {kind, runMode}). The end
// conditions belong to a run nobody watches (background, a schedule's
// firings); an event-stream session has no PTY to configure.
function composeTabModel(tab, choice) {
  const kind = (choice && choice.kind) || "interactive";
  const background = !!choice && choice.runMode === "background";
  const pty = kind === "stream" ? [] : ["pty"];
  // The issue tab files an issue (issue new): a title, body, key and proposals
  // and the repo and agent the decision's task will use. Nothing else is read:
  // filing starts nothing, so there is no prompt, run mode or authority to
  // choose (the decision carries them, from the Issues dialog).
  if (tab === "issue") {
    return { label: "issue を起票", action: "create-issue", fields: ["repo", "agent", "issue"] };
  }
  if (tab === "schedule") {
    return { label: "schedule を作る", action: "create-schedule",
      fields: [...COMPOSE_SHARED_FIELDS, ...COMPOSE_COND_FIELDS, "cron", "tz", "task", "kind", ...pty, "resumeConversation"] };
  }
  const label = background ? "background で投入" : kind === "oneshot" ? "one-shot を実行" : kind === "stream" ? "chat を開く" : "session を開く";
  return { label, action: "open-session",
    fields: [...COMPOSE_SHARED_FIELDS, "kind", "runMode", ...pty, ...(background ? COMPOSE_COND_FIELDS : [])] };
}

// composeFormFor is raw (composeForm()) with every field the tab and its
// choices do not read reset to its empty value — what is not shown is never
// sent — and the kind spelled as the two flags the requests take.
function composeFormFor(tab, raw) {
  const read = new Set(composeTabModel(tab, raw).fields);
  const out = { ...raw };
  for (const k of Object.keys(out)) {
    if (read.has(k)) continue;
    const v = out[k];
    out[k] = typeof v === "boolean" ? false : Array.isArray(v) ? [] : ["pty", "record", "worktree", "inject"].includes(k) ? "default" : "";
  }
  out.oneshot = read.has("kind") && raw.kind === "oneshot";
  out.stream = read.has("kind") && raw.kind === "stream";
  return out;
}

// composeTargetOptions is the schedule tab's target select: 新規に作る (the
// first firing creates the task), each listed task a schedule can bind (ended,
// or live in background), and "id で指定" for a pasted id.
function composeTargetOptions(tasks) {
  const ended = new Set(["Succeeded", "Failed", "Cancelled"]);
  const out = [{ value: "", label: "新規に作る" }];
  for (const t of tasks || []) {
    if (!ended.has(t.status) && t.runMode !== "background") continue;
    // A credential has no process to resume; the server refuses it as a
    // schedule's task, naming the kind.
    if (t.kind === "Credential") continue;
    const about = paneAboutText(t);
    out.push({ value: t.id, label: `${t.id.slice(0, 8)} ${repoTail(t.repoPath || "")}${about ? " " + about : ""}` });
  }
  out.push({ value: "#id", label: "id で指定" });
  return out;
}

// composeTargetPick keeps the target across a rebuilt option list. A picked
// task no longer listed (pruned, or now unbindable) stays the pick as a
// pasted id with a note, so the create binds it or fails loudly -- never a
// silent switch to 新規に作る.
function composeTargetPick(keep, options) {
  if (!keep || keep === "#id" || (options || []).some((o) => o.value === keep)) {
    return { value: keep || "", idText: null, note: "" };
  }
  return { value: "#id", idText: keep, note: `対象 ${keep.slice(0, 8)} は一覧から外れました (id で指定に切り替え)` };
}

// resolveTaskIdInput reads a pasted task id: a full id or a unique prefix
// (any case, spaces trimmed) names one task.
function resolveTaskIdInput(input, tasks) {
  const q = String(input || "").trim().toLowerCase();
  if (!q) return { kind: "empty" };
  const hits = (tasks || []).filter((t) => t.id.startsWith(q));
  if (hits.length === 1) return { kind: "one", task: hits[0] };
  if (hits.length > 1) return { kind: "many", tasks: hits };
  return { kind: "none" };
}

// taskResumeActionsModel is a finished task's one-click resumes: where it last
// ran (assignedTo, when it has one) then any runner, each without and with the
// agent's conversation. Assigned mirrors the TUI's r/R, any runner u/U.
function taskResumeActionsModel(t) {
  const runner = typeof t.assignedTo === "string" ? t.assignedTo : "";
  const out = [];
  if (runner) {
    out.push({ label: "▶ Resume assigned", note: "resumed assigned", conversation: false, runner });
    out.push({ label: "▶ Resume conversation assigned", note: "resumed conversation assigned", conversation: true, runner });
  }
  out.push({ label: "▶ Resume any runner", note: "resumed any runner", conversation: false, runner: "" });
  out.push({ label: "▶ Resume conversation any runner", note: "resumed conversation any runner", conversation: true, runner: "" });
  return out;
}

// resumeArgsModel is the agent args a one-click resume of t sends: the ones
// its current run was opened with (t.extraArgs), mirroring the TUI's r
// (tui resumeArgs). Only under the task's own agent: the args belong to that
// agent, and a sandbox wrapper flag is an unknown option to another. agent ""
// leaves the profile to the server, which takes the task's (A-D5).
function resumeArgsModel(t, agent) {
  if (!t || (agent && agent !== (t.agentProfile || ""))) return [];
  return t.extraArgs || [];
}

// extraArgsLabel mirrors cli.ExtraArgsLabel: each arg quoted, or "none".
function extraArgsLabel(args) {
  return args && args.length ? args.map((a) => JSON.stringify(a)).join(" ") : "none";
}

// parseDurationMs reads Go's duration grammar ("90s", "5m", "1h30m"); blank
// is 0, which the server reads as "its default" (none for a deadline). name
// heads the error.
const DUR_UNIT_MS = { ms: 1, s: 1000, m: 60000, h: 3600000 };
function parseDurationMs(name, v) {
  v = (v || "").trim();
  if (v === "") return 0;
  const re = /(\d+(?:\.\d+)?)(ms|s|m|h)/gy;
  let total = 0, at = 0, m;
  while ((m = re.exec(v)) !== null) {
    total += parseFloat(m[1]) * DUR_UNIT_MS[m[2]];
    at = re.lastIndex;
  }
  if (at !== v.length || at === 0) throw new Error(`${name}: "${v}" is not a duration (e.g. 90s, 5m, 1h)`);
  return Math.round(total);
}

// msDurationStr is parseDurationMs's inverse for a prefill ("" for 0).
function msDurationStr(ms) {
  if (!ms) return "";
  const h = Math.floor(ms / 3600000), m = Math.floor(ms % 3600000 / 60000), s = (ms % 60000) / 1000;
  return `${h ? h + "h" : ""}${m ? m + "m" : ""}${s ? s + "s" : ""}`;
}

// resumeDialogDefaults is the Resume… dialog's starting values: the task's
// last run (its kind, run mode, and a background run's conditions),
// where it last ran when that runner takes tasks (connectedRunnerIds, without
// the draining: a background open is never refused for no runner, so a pin to
// a gone one would queue it forever, and one to a drained one is refused), its own agent, and the agent's conversation on. A
// resume reuses nothing of the last run (A-D7), so these are only what the
// form starts from.
function resumeDialogDefaults(t, connectedRunnerIds) {
  const boxes = composeBoxesFromTask(t);
  const c = t.conditions || {};
  return {
    // The task's own agent args, for the dialog's args box (editable).
    args: t.extraArgs || [],
    kind: boxes.stream ? "stream" : boxes.oneshot ? "oneshot" : "interactive",
    runMode: t.runMode === "background" ? "background" : "foreground",
    runner: typeof t.assignedTo === "string" && t.assignedTo && (connectedRunnerIds || []).includes(t.assignedTo) ? "assigned" : "any",
    conversation: true,
    agent: t.agentProfile || "",
    cond: {
      deadline: msDurationStr(c.deadlineMs) || "1h",
      turnEnd: c.turnEnd && c.turnEnd !== "unset" ? c.turnEnd : "",
      quiet: msDurationStr(c.quietMs), blocked: msDurationStr(c.blockedMs), queueTimeout: msDurationStr(c.queueTimeoutMs),
    },
  };
}

// capHas / capOr / capXor are the page's capability-mask arithmetic. A mask
// is a Number from the wasm bridge (exact to 2^53, capability_width_test.go
// holds Capability under that); JavaScript's & | ^ truncate to 32 signed bits,
// so the bits are combined as BigInts. Every bit test on a cap mask goes
// through these.
// An unset mask (undefined / null) reads as 0, as it did under & | ^.
function capBig(v) { return BigInt(v || 0); }
function capHas(mask, bit) {
  const b = capBig(bit);
  return (capBig(mask) & b) === b;
}
function capOr(a, b) { return Number(capBig(a) | capBig(b)); }
function capXor(a, b) { return Number(capBig(a) ^ capBig(b)); }

// composeAuthoritySummary is the 新規作成 権限 section's closed line: caps,
// scope, and the scope-for overrides when there are any.
function composeAuthoritySummary(capsLabel, scope, scopeFor, grantConditions) {
  let line = `権限  caps: ${capsLabel} · scope: ${scope || "subtree"}`;
  if (scopeFor && scopeFor.length > 0) line += "  +scope-for " + scopeFor.join(" ");
  if (grantConditions && grantConditions.length > 0) line += "  +grant-condition " + grantConditions.join(" ");
  return line;
}

// findTaskFresh is lookup(), asking the server once (refresh) when the last
// listing does not have the task yet — a feed entry can name a task the poll
// has not shown. null when the server does not list it either.
async function findTaskFresh(lookup, refresh) {
  const t = lookup();
  if (t) return t;
  await refresh();
  return lookup() || null;
}

// resumeDialogRequest turns the dialog's form into sessionReq's argument. The
// kind (interactive / oneshot / stream, one of them, as in Compose) and the run
// mode decide the run; a background resume needs a prompt and takes the
// conditions. The authority is
// re-granted only when the override is open (null = not given).
function resumeDialogRequest(f, t) {
  if (!["interactive", "oneshot", "stream"].includes(f.kind)) throw new Error(`kind ${f.kind}: want interactive, oneshot or stream`);
  const bg = f.runMode === "background";
  if (bg && !String(f.prompt || "").trim()) throw new Error("prompt: a background resume needs one");
  const r = {
    resumeTaskId: t.id, agent: f.agent || "", agentArgs: f.args || [],
    resumeConversation: !!f.conversation,
    runner: f.runner === "assigned" && typeof t.assignedTo === "string" ? t.assignedTo : "",
    prompt: f.prompt || "",
    oneshot: f.kind === "oneshot",
    eventStream: f.kind === "stream",
    // Always named: an unset run mode follows the task's recorded one, so a
    // background task resumed with "foreground" chosen would reopen as
    // background and be refused detach_required (a background open is detached).
    runMode: bg ? "background" : "foreground",
    caps: f.override ? f.caps : null,
    scope: f.override ? f.scope : null,
    // The dialog does not edit per-cap overrides; an open override keeps the
    // task's own, since they travel with the scope -- and their grant
    // conditions with them, or the re-grant would widen the task.
    scopeFor: f.override ? (t.scopeForSpecs || []) : null,
    grantConditions: f.override ? (t.grantConditionSpecs || []) : null,
    // A resume may move the task into or out of a worktree (roots-file spec
    // D10); the server refuses that with the conversation kept.
    worktree: composeLayoutOption(f.worktree),
    inject: composeLayoutOption(f.inject),
  };
  if (bg) {
    const c = f.cond || {};
    r.deadlineMs = parseDurationMs("deadline", c.deadline);
    r.quietMs = parseDurationMs("quiet", c.quiet);
    r.blockedMs = parseDurationMs("blocked", c.blocked);
    r.queueTimeoutMs = parseDurationMs("queue timeout", c.queueTimeout);
    r.turnEnd = c.turnEnd || "";
  }
  return r;
}

// taskIdDialogModel is which actions the id dialog offers, gated as the task
// sheet and the notification feed gate them: a terminal reattach only for a
// live PTY session, the chat for a live event stream, resume once it ended.
function taskIdDialogModel(t) {
  const alive = t.status === "Running" || t.status === "Detached";
  return {
    reattach: alive && (t.kind === "Interactive" || t.kind === "Oneshot"),
    chat: alive && t.kind === "Stream",
    resume: ["Succeeded", "Failed", "Cancelled"].includes(t.status),
  };
}

// latestLoad lets only the newest of overlapping async loads render.
function latestLoad() {
  let n = 0;
  return { begin: () => ++n, current: (t) => t === n };
}

// --- Credential tasks (docs/superpowers/specs/2026-11-21-credential-tasks-design.md)
//
// The words are Go's (cli.CredentialExpiryLabel / CredentialLastUsedLabel /
// CredentialRowLine, via harness.credentialList); these models only arrange
// them, and say `unknown` / `-` rather than leave a cell blank.

// credentialRowModel is one row of the Credentials dialog from the bridge's
// row. A zero last-use reading is `unknown` (the server keeps it in memory, so
// it means "not seen since the server started", never "never used"); live is
// whether there is anything to revoke.
function credentialRowModel(r) {
  return {
    id: r.id,
    id8: String(r.id).slice(0, 8),
    status: r.status,
    live: r.status === "Active",
    name: r.name || "-",
    expires: r.expires,
    lastUsed: r.lastUsedAt ? r.lastUsed : "unknown",
    caps: r.caps,
    scope: r.scope,
    line: r.line,
  };
}

// credentialIssueTokens serializes the dialog's issue / re-key form to the
// argument line of `credential new` / `credential rekey`, so the PARSER stays
// in Go (cli/verb) and the form cannot send what the CLI refuses. f.mode is
// "new" or "rekey" (f.id then names the credential); f.key is "generate" or
// "pubkey" (f.pubkey the 64 hex). caps and scope are new-only: a re-key from
// the dialog keeps what the credential recorded (narrowing one is typed on
// the command line).
function credentialIssueTokens(f) {
  const ttl = String(f.ttl || "").trim();
  if (!ttl) throw new Error("credential: a ttl is required (30d, 12h, 1d12h; at most 90d)");
  const out = f.mode === "rekey" ? [f.id, "--ttl", ttl] : ["--ttl", ttl];
  if (f.mode !== "rekey") {
    const name = String(f.name || "").trim();
    if (name) out.push("--name", name);
    if (f.caps) out.push("--caps", f.caps);
    if (f.scope) out.push("--scope", f.scope);
  }
  if (f.key === "pubkey") {
    const pk = String(f.pubkey || "").trim();
    if (!pk) throw new Error("credential: paste the holder's public key (64 hex, from `credential keygen`)");
    out.push("--pubkey", pk);
  }
  return out;
}

// credentialSecretModel is the one-time view of a generated secret: what to
// show, the download's file name, and how a script uses it. The secret is
// shown here and nowhere else; the page drops it when the dialog closes.
function credentialSecretModel(r) {
  const id8 = String(r.id).slice(0, 8);
  // An invitation (user invite, user add --invite): no key, a link that works once.
  if (r.invite) {
    return {
      title: `user ${r.name}: invitation`,
      head: r.text,
      secret: r.invite,
      filename: `${r.name}-invitation.txt`,
      once: `shown once: give this link to ${r.name}. It works once, until ${r.inviteExpires}: whoever opens it first and logs in at a provider becomes this user.`,
      hint: "in a terminal: harness-cli login - (it asks for the link). A new invitation replaces an unused one.",
    };
  }
  // A user's (r.login): the login link is what a person opens; the secret in a
  // file is for harness-cli and harness-tui.
  if (r.login) {
    return {
      title: `user ${r.name}: login`,
      head: r.text,
      secret: r.secret,
      login: r.login,
      filename: `${r.name}.cred`,
      once: "shown once: copy the link or download the file now. Leaving this view removes both, and nothing here keeps a copy.",
      hint: "whoever has the link or the file is this user. For harness-cli and harness-tui: save the file readable by them only (chmod 600) and set HARNESS_CREDENTIAL_FILE=<that file>",
    };
  }
  return {
    title: `credential ${id8}: secret`,
    head: r.text,
    secret: r.secret,
    filename: `credential-${id8}.cred`,
    once: "shown once: copy or download it now. Closing this dialog removes it, and nothing here keeps a copy.",
    hint: "save it as a file only you can read (chmod 600), then run the script with HARNESS_CREDENTIAL_FILE=<that file>",
  };
}

// scheduleFormFromCompose is Compose's schedule fields (composeFormFor) in the
// shape and spellings of cli.ScheduleForm, which ScheduleEditArgs compares:
// the controls' "default" / "" mean the verb's unset, unbounded or subtree.
function scheduleFormFromCompose(f, extra) {
  const tri = (v) => (v === "on" || v === "off" ? v : "");
  return {
    cron: f.cron || "", tz: f.tz || "", repo: f.repo || "", task: f.task || "", host: f.host || "",
    agent: f.agent || "", agentArgs: [...(f.agentArgs || [])],
    prompt: f.prompt || "", promptHidden: !!(extra && extra.promptHidden),
    kind: f.kind || "interactive", record: tri(f.record), pty: tri(f.pty),
    worktree: tri(f.worktree), inject: tri(f.inject),
    resumeConversation: !!f.resumeConversation,
    deadline: f.deadline || "", turnEnd: f.turnEnd || "", quiet: f.quiet || "", blocked: f.blocked || "",
    queueTimeout: f.queueTimeout || "",
    caps: f.caps || "none", scope: f.scope || "subtree",
    scopeFor: [...(f.scopeFor || [])], grantConditions: [...(f.grantConditions || [])],
    delegateCaps: f.delegateCaps || "none", delegateScope: f.delegateScope || "subtree",
    spawnDepth: f.spawnDepth || "unbounded", maxDescendants: f.maxDescendants || "unbounded",
  };
}
