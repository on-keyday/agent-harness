// One-tap resume of a finished task (IA §5.2 D3, DECIDED operator 2026-12-09).
//
// Two buttons — 「▶ 会話を継いで再開」 and 「▶ 新しく再開」 — and the button picks
// the runner: the task's assigned runner when it can take the open, otherwise
// any runner, and the label says which before it is pressed. What "can take
// it" means is the server's behaviour as read (IA §5.2's table):
//   - assigned runner not connected: the pinned open is refused PinnedNotFound;
//   - connected but Busy (ActiveTasks >= MaxTasks): an interactive open is
//     refused RunnerBusy at once — it does not queue;
//   - connected and Draining (runner drain): refused runner_draining;
//   - connected and Idle: accepted.
// So assigned only when the runner is in the snapshot with status Idle.
//
// The request is the old one-click resume's (resumeDirect, main.js:6949-6968,
// through sessionReq main.js:402-479): the task's own agent ("" = the server
// takes the task's profile), the task's own args (resumeArgsModel), and no
// re-grant — every *Present / override flag false, scope and scope-for empty,
// because a resume rewrites only what the caller typed (resumeRegrantFlags).
import { resumeArgsModel, taskResumeActionsModel } from "../kernel/classic.js";

// resumeTarget answers {runner, host, any, why}: runner is the identity to pin
// ("" = any runner), host the label's name for it.
export function resumeTarget(task, runners) {
  const assigned = task && typeof task.assignedTo === "string" ? task.assignedTo : "";
  if (!assigned) return { runner: "", host: "", any: true, why: "" };
  const r = (runners || []).find((x) => x.id === assigned);
  const host = (r && r.hostname) || assigned.slice(0, 8);
  if (!r) return { runner: "", host, any: true, why: `${host} は未接続` };
  if (r.status !== "Idle") return { runner: "", host, any: true, why: `${host} は${{ Busy: "満杯", Draining: "割り当て停止中" }[r.status] || r.status}` };
  return { runner: assigned, host, any: false, why: "" };
}

// resumeLabel is the button's text: 「▶ 会話を継いで再開 → host-a」 or
// 「▶ 新しく再開 → any runner(host-a は満杯)」.
export function resumeLabel(conversation, target) {
  const head = conversation ? "▶ 会話を継いで再開" : "▶ 新しく再開";
  if (!target.any) return `${head} → ${target.host}`;
  return `${head} → any runner${target.why ? `(${target.why})` : ""}`;
}

// oneTapAvailable: a background task resumes through Resume… (it needs a
// prompt and a deadline, old main.js:6941-6953, 6974), and only a finished
// task resumes.
export function oneTapAvailable(task) {
  return !!task && ["Succeeded", "Failed", "Cancelled"].includes(task.status) && task.runMode !== "background";
}

// resumeRequest is the bridge request (harness.startInteractive's keys) for a
// one-tap or explicit resume of task. runner "" = any runner.
export function resumeRequest(task, { conversation, runner }) {
  const req = {
    repo: "", task: "", host: "", agent: "",
    agentArgs: resumeArgsModel(task, ""),
    resumeTaskId: task.id,
    resumeConversation: !!conversation,
    // An event stream stays one (its agent may serve no terminal); Resume…
    // chooses another kind.
    eventStream: task.kind === "Stream",
    scope: "", scopeFor: [], grantConditions: [],
    resumeCapsOverride: false, scopePresent: false,
    delegateCapsPresent: false, delegateScopePresent: false,
    spawnDepthPresent: false, maxDescendantsPresent: false,
    resumeExact: false,
    prompt: "", runMode: "", deadlineMs: 0, quietMs: 0, blockedMs: 0, queueTimeoutMs: 0, turnEnd: "",
    rows: 0, cols: 0, record: "", oneshot: false, pty: "", worktree: "", inject: "", detached: false,
  };
  if (runner) req.runner = runner;
  return req;
}

// explicitResumes: the four explicit buttons (assigned / any × conversation),
// for the detail's 「再開」 group (tasks C19-C22), as {label, conversation, runner}.
export function explicitResumes(task) {
  return taskResumeActionsModel(task).map((a) => ({ label: a.label, conversation: a.conversation, runner: a.runner }));
}

// isRunnerBusy: the bridge's error for a pinned open whose runner filled up
// after the snapshot (cli/open_interactive_wasm.go: "runner busy").
export function isRunnerBusy(err) {
  return /runner busy/i.test(String((err && err.message) || err || ""));
}

// isAmbiguous: the bridge's ambiguous_runner rejection with its candidates.
export function isAmbiguous(err) {
  return !!err && err.code === "ambiguous_runner" && Array.isArray(err.candidates);
}
