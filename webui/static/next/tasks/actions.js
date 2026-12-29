// What each detail action does (IA §5.3; the old sheet's handlers,
// main.js:8723-9043). An action that belongs to another unit is an intent
// (kernel/intents.js); the few the old sheet ran itself through the bridge —
// cancel, clear progress, the run-mode switch — run here.
import { invoke } from "../kernel/intents.js";
import { echo, echoCommand } from "../kernel/command.js";
import { execLine } from "../kernel/exec_line.js";
import { askConfirm, askText } from "../kit/dialog.js";
import { pushNotice } from "../kit/notice.js";
import { writeText } from "../kit/clipboard.js";
import { parseDurationMs } from "../kernel/classic.js";
import { harness } from "./bridge.js";
import { focusNode, setUi } from "./state.js";

const id12 = (t) => `${t.id.slice(0, 12)}…`;

// report: one result line in the command output and as a notice — the
// output is on another screen (IA N8), so a button's result is also shown
// where the button was pressed.
function report(text, level = "info") {
  echo(text);
  pushNotice({ level, text });
}

function refresh() { invoke("refreshSnapshot").catch(() => {}); }

// quiet: an intent call whose failure is reported once. "未実装" is already a
// notice from kernel/intents.js (the provider has not landed yet).
async function quiet(p) {
  try { await p; } catch (e) { if (!/^未実装/.test(e.message)) report(e.message, "error"); }
}

// enterReach (tasks:C26 / F3): the tree in reach mode for one task, through
// harness.reachOf — the same authority functions `caps reach` prints.
export function enterReach(taskId) {
  const first = (harness.reachOf({ taskId, sel: "view" }).bits || [])[0];
  setUi({ tree: true, reach: { taskId, sel: first ? first.name : "view" }, whatIf: null, around: null });
  return invoke("navigate", "tasks");
}

// enterAround: the influence view with one task in the middle.
export function enterAround(taskId) {
  setUi({ tree: true, reach: null, whatIf: null, around: { taskId, trail: [] } });
  return invoke("navigate", "tasks");
}

// showInTree (tasks:C25 / F2): the tree with the node brought into view and
// pulsed; capName, from the caps audit, marks that capability's holders.
export function showInTree(taskId, opts = {}) {
  // 親のみ off: the task, or another holder, may be one it hides.
  const patch = { tree: true, reach: null, whatIf: null, around: null, parents: false };
  if (opts.capName) {
    const c = harness.capsAuditOrder().find((x) => x.name === opts.capName);
    if (c) patch.markBit = c.bit;
  }
  setUi(patch);
  focusNode(taskId);
  return invoke("navigate", "tasks");
}

// showWhatIf (tasks:F4): a what-if answer (harness.whatIf) over the tree;
// reopen returns to the dialog it came from with its edits.
export function showWhatIf(result, opts = {}) {
  setUi({ tree: true, reach: null, around: null, whatIf: { result, reopen: opts.reopen || null, what: opts.what || "" } });
  return invoke("navigate", "tasks");
}

// run(actionId, t, extra): one detail action.
export async function run(actionId, t, extra = {}) {
  switch (actionId) {
    case "copy": {
      const ok = await writeText(t.id);
      pushNotice({ level: ok ? "info" : "warn", text: ok ? `copied ${t.id}` : "copy failed" });
      return;
    }
    case "schedule": return quiet(invoke("openSchedules", { id: t.scheduleId }));
    case "issue": return quiet(invoke("openIssues", { id: t.issueId }));
    case "users": return quiet(invoke("navigate", "users"));
    case "credentials": return quiet(invoke("openCredentials"));
    case "rekey": return quiet(invoke("openCredentials", { rekey: t.id }));
    case "revoke": return quiet(invoke("revokeCredential", t.id));
    case "chat": return quiet(invoke("openChatFor", t.id));
    case "board": return quiet(invoke("navigate", "board", `chat.${t.id.slice(0, 8)}`));
    case "reattach": return quiet(invoke("reattach", t.id));
    case "preview": return quiet(invoke("openSessionPreview", t.id));
    case "watch": return quiet(invoke("openWatchMenu", t.id));
    case "clearProgress":
      try {
        const r = await harness.progressClear(t.id);
        report(`clear progress ${id12(t)}: ${r.status}`);
        refresh();
      } catch (e) { report(`clear progress: ${e.message}`, "error"); }
      return;
    case "toForeground":
      try {
        await harness.sessionMode({ taskId: t.id, runMode: "foreground" });
        report(`session mode ${id12(t)}: foreground`);
        refresh();
      } catch (e) { report(`session mode: ${e.message}`, "error"); }
      return;
    case "toBackground": {
      // A dialog now, where the old sheet needed a native prompt because its
      // inline field was wiped by the poll's rebuild (main.js:8915-8916).
      const dl = await askText({
        title: "background に切替",
        message: `${id12(t)} を background にする。deadline (90s / 5m / 1h30m)`,
        defaultValue: "1h",
        validate: (v) => { try { parseDurationMs("deadline", v); return ""; } catch (e) { return e.message; } },
      });
      if (dl === null) return;
      try {
        await harness.sessionMode({ taskId: t.id, runMode: "background", deadlineMs: parseDurationMs("deadline", dl) });
        report(`session mode ${id12(t)}: background (deadline ${dl})`);
        refresh();
      } catch (e) { report(`session mode: ${e.message}`, "error"); }
      return;
    }
    case "records": return quiet(invoke("openRecords", t.id));
    case "transcripts": return quiet(invoke("openTranscripts", t.id));
    case "gridSubtree": return quiet(invoke("openGridSet", { mode: "subtree", anchor: t.id }));
    case "gridDescendants": return quiet(invoke("openGridSet", { mode: "descendants", anchor: t.id }));
    case "resumeAssigned": return quiet(invoke("resumeOneClick", t, { conversation: false, anyRunner: false, agent: extra.agent || "" }));
    case "resumeConvAssigned": return quiet(invoke("resumeOneClick", t, { conversation: true, anyRunner: false, agent: extra.agent || "" }));
    case "resumeAny": return quiet(invoke("resumeOneClick", t, { conversation: false, anyRunner: true, agent: extra.agent || "" }));
    case "resumeConvAny": return quiet(invoke("resumeOneClick", t, { conversation: true, anyRunner: true, agent: extra.agent || "" }));
    case "resumeDialog": return quiet(invoke("openResumeDialog", t));
    case "tree": return showInTree(t.id);
    case "reach": return enterReach(t.id);
    case "around": return enterAround(t.id);
    case "whatIf": return quiet(invoke("openRegrant", t, { whatIf: true }));
    case "regrant": return quiet(invoke("openRegrant", t));
    case "parent": return quiet(invoke("openParent", t));
    case "rename": return quiet(invoke("renameTask", t));
    case "actionRun": return quiet(invoke("openActionRun", t));
    case "exec": {
      // The checkbox is the exec's place: off runs where the task's agent
      // runs (exec_run), on runs on the runner's host (exec_host). exec_run
      // reaches a task only while it runs (exec-place spec P11), so the
      // message says which form a task that is not live takes; the box is
      // not pre-checked, the host stays an explicit choice.
      const live = t.status === "Running" || t.status === "Detached";
      const asked = await askText({
        title: "コマンド実行",
        message: `${id12(t)} の worktree で実行するコマンド (シェルで解釈)`
          + (live ? "" : "。この task は実行中ではない: task の環境 (exec_run) では拒否される。残った worktree で動かすにはホスト実行を選ぶ"),
        defaultValue: "git status",
        validate: (v) => (v.trim() ? "" : "コマンドを入力"),
        check: { label: "runner のホストで実行 (exec_host; 既定は task の環境 = exec_run)" },
      });
      if (asked === null) return;
      const { value: line, checked: host } = asked;
      echoCommand(execLine(t.id, { line, host }));
      await invoke("navigate", "command");
      // The LINE goes to the runner's shell, not a split argv
      // (main.js:9009-9014): `ls | wc -l` is the first thing anyone tries.
      // The result line (exit code, or why it did not run: a refusal of the
      // exec's place comes back here) is echoed like the action dialog's.
      try {
        const res = await invoke("execToOutput", t.id, [line], { shell: true, host });
        if (typeof res === "string") echo(res);
      } catch (e) { if (!/^未実装/.test(e.message)) report(e.message, "error"); }
      return;
    }
    case "files": return quiet(invoke("openFiles", t.id));
    case "git": return quiet(invoke("openGit", t.id));
    case "cancel": {
      // A last resort (IA UR-8): confirmed, and never among the primary actions.
      if (!await askConfirm({ title: "Cancel", message: `Cancel task ${id12(t)}?`, danger: true, confirmLabel: "✕ Cancel" })) return;
      try {
        await harness.cancel(t.id);
        report(`cancelled ${id12(t)}`);
        refresh();
      } catch (e) { report(`cancel error: ${e.message}`, "error"); }
      return;
    }
    default:
      report(`unknown action ${actionId}`, "error");
  }
}

// resume (the finished task's two primary buttons, IA §5.2 D3): one of
// C19-C22, chosen by resumeTarget. A refusal because the runner filled up
// after the snapshot answers "busy", so the caller can offer any runner
// instead of ending on an error.
export async function resume(t, { conversation, anyRunner }) {
  try {
    await invoke("resumeOneClick", t, { conversation, anyRunner, agent: "" });
    return "ok";
  } catch (e) {
    if (/^未実装/.test(e.message)) return "error";
    if (!anyRunner && /busy/i.test(e.message)) return "busy";
    report(`resume: ${e.message}`, "error");
    return "error";
  }
}
