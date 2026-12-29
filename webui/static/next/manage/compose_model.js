// 新規作成's form as plain data. The fields a tab reads, the button's words and
// the action are task_models.js's composeTabModel / composeFormFor — the old
// page's rules, not a copy: a field the tab does not read is neither drawn nor
// sent (IA §8.1, acceptance §12-7).
import { composeTabModel, composeFormFor, parseDurationMs, tokenize, argsLine, scheduleFormFromCompose } from "../kernel/classic.js";

export const TABS = ["session", "schedule", "issue"];

// parseComposeParam: the route's param. "" / "session" / "schedule" / "issue"
// pick a tab; "edit-schedule:<id>" and "edit-issue:<id>" open an editor.
export function parseComposeParam(param) {
  const p = String(param || "");
  const m = /^edit-(schedule|issue):([0-9a-fA-F]+)$/.exec(p);
  if (m) return { tab: m[1], edit: m[1], id: m[2] };
  return { tab: TABS.includes(p) ? p : "", edit: "", id: "" };
}

export function newComposeForm() {
  return {
    prompt: "", kind: "interactive", runMode: "foreground",
    pty: "default", worktree: "default", inject: "default", record: "default",
    deadline: "1h", turnEnd: "", quiet: "", blocked: "", queueTimeout: "",
    cron: "", tz: "", target: "", targetId: "", resumeConversation: false,
    title: "", body: "", key: "", proposals: "",
  };
}

// fieldsOf: the set of field names the tab shows, given its choices.
export function fieldsOf(tab, form) {
  return new Set(composeTabModel(tab, { kind: form.kind, runMode: form.runMode }).fields);
}

export function buttonLabel(tab, form, editing) {
  if (editing === "schedule") return "schedule を保存";
  if (editing === "issue") return "issue を保存";
  return composeTabModel(tab, { kind: form.kind, runMode: form.runMode }).label;
}

// submitNeeds is the act the submit button sends (kit/refused.js).
export function submitNeeds(tab, editing) {
  if (editing === "schedule") return "ScheduleEdit";
  if (editing === "issue") return "IssueEdit";
  return { session: "spawn", schedule: "ScheduleCreate", issue: "IssueNew" }[tab];
}

// rawForm: the old composeForm() shape (main.js:5835-5864) from the form, the
// shared selects and the authority flags, before composeFormFor resets what
// the tab does not read. task is the resolved schedule target ("" = new).
export function rawForm(form, sel, flags, task) {
  return {
    cron: form.cron, tz: form.tz,
    repo: sel.repo || "", task: task || "", host: sel.host || "", agent: sel.agent || "",
    agentArgs: sel.args && sel.args.trim() ? tokenize(sel.args.trim()) : [],
    prompt: form.prompt, kind: form.kind, runMode: form.runMode,
    record: form.record, pty: form.pty, worktree: form.worktree, inject: form.inject,
    resumeConversation: !!form.resumeConversation,
    deadline: form.deadline.trim(), turnEnd: form.turnEnd, quiet: form.quiet.trim(),
    blocked: form.blocked.trim(), queueTimeout: form.queueTimeout.trim(),
    caps: flags.caps, scope: flags.scope, scopeFor: flags.scopeFor, grantConditions: flags.grantConditions,
    delegateCaps: flags.delegateCaps, delegateScope: flags.delegateScope,
    spawnDepth: flags.spawnDepth, maxDescendants: flags.maxDescendants,
  };
}

export function formFor(tab, raw) { return composeFormFor(tab, raw); }

// sessionOpts: the session tab's request options for sessionRequest (the
// authority comes from the panel there). Throws on a malformed duration.
export function sessionOpts(f) {
  const o = {
    repo: f.repo, host: f.host, agent: f.agent, agentArgs: f.agentArgs,
    eventStream: f.stream, prompt: f.prompt, oneshot: f.oneshot,
    record: tri(f.record), pty: tri(f.pty), worktree: tri(f.worktree), inject: tri(f.inject),
  };
  if (f.runMode !== "background") return o;
  return {
    ...o,
    runMode: "background",
    deadlineMs: parseDurationMs("deadline", f.deadline),
    quietMs: parseDurationMs("quiet", f.quiet),
    blockedMs: parseDurationMs("blocked", f.blocked),
    queueTimeoutMs: parseDurationMs("queue timeout", f.queueTimeout),
    turnEnd: f.turnEnd,
    // A background run has no xterm to size it from; the conventional 24x80,
    // which the session's own attach then resizes.
    rows: 24, cols: 80,
  };
}

const tri = (v) => (v === "on" || v === "off" ? v : "");

// formFromSchedule: the form fields an existing schedule fills (cli.ScheduleForm
// through harness.scheduleForm, main.js:7314-7349).
export function formFromSchedule(s) {
  return {
    ...newComposeForm(),
    cron: s.cron || "", tz: s.tz || "", prompt: s.prompt || "",
    kind: s.kind || "interactive",
    record: s.record || "default", pty: s.pty || "default",
    worktree: s.worktree || "default", inject: s.inject || "default",
    resumeConversation: !!s.resumeConversation,
    deadline: s.deadline || "", turnEnd: s.turnEnd || "", quiet: s.quiet || "",
    blocked: s.blocked || "", queueTimeout: s.queueTimeout || "",
    target: s.task || "",
  };
}

export function selFromSchedule(s) {
  return { repo: s.repo || "", host: s.host || "", agent: s.agent || "", args: argsLine(s.agentArgs || []) };
}

// scheduleEditForm: the edit's comparable form (cli.ScheduleForm's shape).
export function scheduleEditForm(raw, promptHidden) {
  return scheduleFormFromCompose(composeFormFor("schedule", raw), { promptHidden });
}

// createdId: the id a `… new` result line names first (`schedule new <id>: …`,
// `issue new <id>: filed`), "" when it names none.
export function createdId(text) {
  const m = /\b([0-9a-f]{32})\b/.exec(String(text || ""));
  return m ? m[1] : "";
}
