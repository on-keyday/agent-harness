// The task detail's model (IA §5): which actions a task offers, which of them
// are primary (at most 3, by state), how the rest are grouped under headings,
// and the 「情報」 key / value rows. No DOM, no Preact.
//
// The gates are the old sheet's (buildTaskSheet, main.js:8723-9043): this
// file moves where a button is drawn, not whether it is offered — with the
// two exceptions IA §5.3 names (📁 only for a live task until the server
// change lands, U9; ☑ grid include lives in the grid overlay, D-8 (b)).
import {
  watchChoices, canClearProgress, taskScheduleModel, taskIssueModel, extraArgsLabel,
  taskNowModel, agentLabel,
} from "../kernel/classic.js";
import { isTerminal, isLive, isPTYKind, isStreamKind } from "./list_model.js";

// Every action of the detail, with its inventory row (tasks:C<n>). label is
// what the button says; needs, the act it leads to (kit/refused.js). The two
// resume buttons of a finished task are not inventory rows of their own: each
// sends one of C19-C22, chosen by resumeTarget (IA §5.2 D3).
export const ACTIONS = {
  copy:              { src: "C1",  label: "⧉ Copy id" },
  schedule:          { src: "C2",  label: "⏱ Schedule" },
  issue:             { src: "C3",  label: "⚑ Issue", needs: "IssueList" },
  credentials:       { src: "C4",  label: "🔑 Credentials" },
  rekey:             { src: "C5",  label: "⟳ Re-key…", needs: "CredentialRekey" },
  revoke:            { src: "C6",  label: "✕ Revoke", danger: true, needs: "Cancel" },
  users:             { src: "-",   label: "👥 Users" }, // re-key and disable are there: a user's take no ttl
  chat:              { src: "C7",  label: "💬 チャット", needs: "AttachSession" },
  board:             { src: "C36", label: "💬 Board のやり取り", needs: "BoardRead" },
  reattach:          { src: "C8",  label: "↪ Reattach", needs: "AttachSession" },
  preview:           { src: "C9",  label: "🔍 プレビュー", needs: "AttachSession" },
  watch:             { src: "C11", label: "🔔 知らせる…" },
  clearProgress:     { src: "C12", label: "🧹 進捗を消す", needs: "ProgressClear" },
  toForeground:      { src: "C13", label: "⇄ foreground に切替", needs: "SessionMode" },
  toBackground:      { src: "C14", label: "⇄ background に切替…", needs: "SessionMode" },
  records:           { src: "C15", label: "▤ PTY 記録", needs: "RecordList" },
  transcripts:       { src: "C16", label: "✎ 会話記録", needs: "TranscriptList" },
  gridSubtree:       { src: "C17", label: "▦ この配下をグリッド", needs: "AttachSession" },
  gridDescendants:   { src: "C18", label: "▦ 配下のみ (自分を除く)", needs: "AttachSession" },
  resumeAssigned:    { src: "C19", label: "▶ Resume assigned", needs: "resume" },
  resumeConvAssigned:{ src: "C20", label: "▶ Resume conversation assigned", needs: "resume" },
  resumeAny:         { src: "C21", label: "▶ Resume any runner", needs: "resume" },
  resumeConvAny:     { src: "C22", label: "▶ Resume conversation any runner", needs: "resume" },
  resumeDialog:      { src: "C23", label: "▶ Resume…", needs: "resume" },
  tree:              { src: "C25", label: "🌳 ツリーで見る" },
  reach:             { src: "C26", label: "🎯 到達範囲を見る" },
  around:            { src: "new", label: "⇅ 影響の上下を見る" },
  whatIf:            { src: "C27", label: "🔮 caps set / spawn をプレビュー" },
  regrant:           { src: "C28", label: "🔑 caps/scope 再付与…" },
  parent:            { src: "C29", label: "⇄ 親タスク変更…", needs: "SetParent" },
  rename:            { src: "C30", label: "✎ 名前を変える…" },
  actionRun:         { src: "C31", label: "▶ action を実行…", needs: "OpenExecRun" },
  exec:              { src: "C32", label: "⌨ コマンド実行…", needs: "OpenExecRun" },
  files:             { src: "C33", label: "📁 ファイル", needs: "ListFiles" },
  git:               { src: "C34", label: "⎇ Git", needs: "GitQuery" },
  cancel:            { src: "C35", label: "✕ Cancel", danger: true, needs: "Cancel" },
  resumeContinue:    { src: "C20/C22", label: "▶ 会話を継いで再開", needs: "resume" },
  resumeFresh:       { src: "C19/C21", label: "▶ 新しく再開", needs: "resume" },
};

// The headings of 「その他の操作」 and their order (IA §5.3). C1 sits by the
// id in the header; C10 is in the grid overlay (D-8 (b)); C24 is the agent
// select drawn with 「再開」.
export const CATEGORIES = [
  { title: "見る", ids: ["chat", "reattach", "preview", "board", "gridSubtree", "gridDescendants"] },
  { title: "実行状態", ids: ["watch", "clearProgress", "toForeground", "toBackground"] },
  { title: "再開", ids: ["resumeAssigned", "resumeConvAssigned", "resumeAny", "resumeConvAny", "resumeDialog"] },
  { title: "記録", ids: ["records", "transcripts"] },
  { title: "worktree", ids: ["files", "git", "exec", "actionRun"] },
  { title: "権限", ids: ["around", "reach", "whatIf", "regrant"] },
  { title: "関係と名前", ids: ["tree", "parent", "rename"] },
  { title: "紐づき", ids: ["schedule", "issue", "users", "credentials", "rekey"] },
  { title: "危険", ids: ["cancel", "revoke"] },
];

const AUTHORITY = ["tree", "around", "reach", "whatIf", "regrant", "parent", "rename"];

// offered: the set of actions the task gets at all (the old sheet's gates).
export function offered(t) {
  const on = new Set();
  if (taskScheduleModel(t)) on.add("schedule");
  if (taskIssueModel(t)) on.add("issue");
  if (t.isUser) return new Set([...on, "users", ...AUTHORITY]);
  if (t.kind === "Credential") {
    on.add("credentials"); on.add("rekey");
    AUTHORITY.forEach((a) => on.add(a));
    if (!isTerminal(t)) on.add("revoke");
    return on;
  }
  const live = isLive(t);
  on.add("board"); // chat.<id8> exists for every task, ended ones keep their retained messages
  if (isStreamKind(t) && live) on.add("chat");
  if (isPTYKind(t) && live) { on.add("reattach"); on.add("preview"); }
  if (watchChoices(t).length) on.add("watch");
  if (canClearProgress(t)) on.add("clearProgress");
  if ((live || t.status === "Held") && (isPTYKind(t) || isStreamKind(t))) {
    on.add(t.runMode === "background" ? "toForeground" : "toBackground");
  }
  on.add("records"); on.add("transcripts");
  on.add("gridSubtree"); on.add("gridDescendants");
  if (isTerminal(t)) {
    if (t.runMode !== "background") {
      if (t.assignedTo) { on.add("resumeAssigned"); on.add("resumeConvAssigned"); }
      on.add("resumeAny"); on.add("resumeConvAny");
    }
    on.add("resumeDialog");
  }
  AUTHORITY.forEach((a) => on.add(a));
  on.add("actionRun"); on.add("exec");
  // 📁: the server refuses a task that is not Running / Detached
  // (server/file_transfer.go:31-33). A finished task's kept worktree shows it
  // once the server change of IA U9 = A lands; until then it is hidden.
  if (live) on.add("files");
  on.add("git");
  if (!isTerminal(t)) on.add("cancel");
  return on;
}

// primaryOf: at most 3, by state (IA §5.2). A finished task's resume pair is
// drawn by its own component (resumeContinue / resumeFresh).
export function primaryOf(t, on) {
  const pick = (...ids) => ids.filter((id) => on.has(id) || id === "resumeContinue" || id === "resumeFresh");
  if (t.isUser) return pick("users");
  if (t.kind === "Credential") return isTerminal(t) ? pick("credentials") : pick("rekey", "credentials");
  if (isTerminal(t)) return t.runMode === "background" ? pick("resumeDialog") : pick("resumeContinue", "resumeFresh");
  if (isLive(t) && isPTYKind(t)) return pick("preview", "files", "watch");
  if (isLive(t) && isStreamKind(t)) return pick("chat", "files", "watch");
  if (t.status === "Held") return pick("watch", "toForeground", "toBackground");
  return pick("watch");
}

// detailModel: what the detail draws for t.
export function detailModel(t) {
  const on = offered(t);
  const primary = primaryOf(t, on);
  const prim = new Set(primary);
  const categories = CATEGORIES
    .map((c) => ({ title: c.title, ids: c.ids.filter((id) => on.has(id) && !prim.has(id)) }))
    .filter((c) => c.ids.length);
  // The agent select belongs with the explicit one-click resumes (C24): it is
  // what those four send (main.js:8957-8984).
  const agentSelect = on.has("resumeAny");
  return { primary, categories, agentSelect, offered: on };
}

// resumeTarget: where a finished task's two resume buttons send it (IA §5.2
// D3, DECIDED): the assigned runner when it is connected and has room, else
// any runner, and the label says which and why. What "usable" means is what
// the server answers today: a pinned foreground open to a full runner is
// refused with RunnerBusy and never queued (handleOpenInteractiveWith's
// capacity gate, server/task_handler.go); to a disconnected one,
// PinnedNotFound, to a drained one, RunnerDraining, and to a connected one that does not serve the repo,
// PinnedLacksRoot (its len(cands) == 0 case).
export function resumeTarget(t, runners) {
  if (!t.assignedTo) return { anyRunner: false, assigned: false, label: "any runner" };
  const r = (runners || []).find((x) => x.id === t.assignedTo);
  const name = r ? (r.hostname || r.id.slice(0, 8)) : t.assignedTo.slice(0, 8);
  if (!r || r.status === "Offline") return { anyRunner: true, assigned: true, label: `any runner(${name} は接続なし)` };
  if (r.status === "Busy") return { anyRunner: true, assigned: true, label: `any runner(${name} は満杯)` };
  if (r.status === "Draining") return { anyRunner: true, assigned: true, label: `any runner(${name} は割り当て停止中)` };
  return { anyRunner: false, assigned: true, label: name };
}

// infoRows: 「情報」 as key / value rows (IA §5.4): every meta field of the
// old row (main.js:8596-8668), zeros included where the old row printed them
// (cowrite / viewer / execs), the full id and path (B9), extra args (D1), the
// one-shot note (D2), the credential meta (D3), and the now line in full.
// held is the hold's remaining window as the row shows it (kit/task_row_model.js
// heldFor; the view passes it in, since a unit's model may not import kit's),
// "" when there is no hold.
export function infoRows(t, held, level) {
  const rows = [];
  const add = (label, value, tone) => rows.push({ label, value: String(value), tone: tone || "" });
  add("id", t.id);
  if (t.kind !== "Credential") add("repo", t.repoPath || "-");
  add("status", t.status);
  add("kind", t.kindLabel || t.kind || "");
  if (t.agentProfile) add("agent", agentLabel(t.agentProfile, t.skillsInjected));
  add("from", t.origin || "-");
  if (t.name) add("name", t.name);
  if (t.owner) add("user", t.owner);
  if (t.createdBy) add("by", t.createdBy);
  if (t.resumedBy) add("resumed_by", t.resumedBy);
  const sched = taskScheduleModel(t);
  if (sched) add("schedule", sched.id);
  const iss = taskIssueModel(t);
  if (iss) add("issue", iss.id);
  if (t.credentialMeta) add("credential", t.credentialMeta);
  if (t.caps) add("caps", t.caps);
  if (t.scope) add("scope", t.scope);
  if (t.scopeFor) add("scope-for", `+${t.scopeFor}`);
  if (t.grantConditions) add("conditions", t.grantConditions);
  if (t.actionOverlap) add("action overlap", t.actionOverlap, "warn");
  if (t.agentsUnbound) add("agents unbound", t.agentsUnbound, "warn");
  if (t.delegateCaps !== undefined) { add("delegate", t.delegateCaps); add("delegate-scope", t.delegateScope); }
  if (t.spawnDepth !== undefined) {
    add("spawn-depth", t.spawnDepth.label);
    add("max-descendants", t.maxDescendants.label);
    add("descendants", t.descendants);
  }
  // level: generations below a root, counted from the snapshot (null when the
  // task is not in it, so no row rather than a 0). help rides as the row's
  // tooltip: it says what level is NOT (spawn-depth).
  if (level) { add("level", level.label); rows[rows.length - 1].help = level.help; }
  if (t.authority) add("granter", t.authority);
  if (t.reparent) add("reparent", t.reparent);
  if (held) add("held_for", held, "warn");
  if (isLive(t)) {
    add("cowrite", t.cowriters || 0);
    add("viewer", t.viewers || 0);
    if (t.liveTerminal) add("rec", t.recording ? "on" : "off");
  }
  add("execs", t.execCount || 0);
  // Where an exec through exec_run runs (worded in Go, cli.TaskExecRunPlace):
  // every value shown, "unknown" included; no row before a first run.
  if (t.execRunPlace) add("exec_run", t.execRunPlace);
  // The tokens it used, worded in Go (cli.TaskUsageLines).
  if (t.usage && t.usage.length) add("tokens", t.usage.join("\n"));
  if (t.runStr) add("run", t.runStr);
  if (t.errorMsg) add("err", t.errorMsg, "danger");
  if (t.kind !== "Credential") add("extra args", extraArgsLabel(t.extraArgs));
  const now = taskNowModel(t);
  if (now.progress !== null) add("progress", now.progress === "" ? "(cleared)" : `${now.progress} (${now.age})`);
  if (now.title) add("title", now.title);
  if (t.prompt) add("prompt", t.prompt);
  return rows;
}

// oneshotNote: a resume reuses nothing of the last run (A-D29), so a
// foreground resume of a one-shot opens the interactive argv (main.js:8974-8983).
export function oneshotNote(t) {
  return isTerminal(t) && t.oneshot && t.runMode !== "background"
    ? "one-shot の run: 再開は対話セッションとして開く (--oneshot は引き継がない)" : "";
}

// stateKey: what changes the primary set; a change of it arms the tap guard
// (IA §5.1 D2).
export function stateKey(t) {
  return `${t.kind}|${t.status}|${t.runMode || ""}`;
}

// stateChange: the "old → new" text between two stateKeys, "" when there is
// none. An empty key means the task is not in a snapshot (not read yet, or
// gone from the list), which is not a state to change from or to.
export function stateChange(prev, key) {
  if (!prev || !key || prev === key) return "";
  return `${prev.split("|")[1]} → ${key.split("|")[1]}`;
}
