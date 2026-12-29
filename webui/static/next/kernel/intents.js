// Cross-unit calls (architecture spec §4.6).
//
// IN:  a call that switches to another unit's view or opens another unit's
//      dialog / overlay.
// OUT: fetching data (the unit's own bridge facade) and shared state
//      (kernel/store.js).
//
// INTENTS is the whole set. provide() refuses a name not declared here, a
// provider other than the declared unit, and a second provider. invoke() of a
// declared name nobody provides yet shows a notice and rejects — the state a
// phase 1 consumer is in before its provider lands. Names are string literals
// at every call site (kernel/structure_test.mjs, I1). New names are added here
// by the kernel's owner only.
import { pushNotice } from "../kit/notice.js";

export const INTENTS = {
  // kernel
  refreshSnapshot: { unit: "kernel", args: "()" },
  navigate: { unit: "kernel", args: "(viewId, param?)" },
  // The command line's `overview` (a WebUIDispatch Local fn). There is no
  // overview screen (IA N4, DECIDED): what it showed is in the task list's
  // state groups, so the kernel opens the task list.
  overviewView: { unit: "kernel", args: "()" },
  // The server ended this browser's login: forget its key and reload.
  loggedOut: { unit: "kernel", args: "()" },
  // tasks
  revealTask: { unit: "tasks", args: "(taskId)" },
  openTaskActions: { unit: "tasks", args: "(taskId)" },
  showInTree: { unit: "tasks", args: "(taskId)" },
  enterReach: { unit: "tasks", args: "(taskId)" },
  showWhatIf: { unit: "tasks", args: "(result)" },
  showUserTasks: { unit: "tasks", args: "(userId)" },
  // session
  showTerminal: { unit: "session", args: "(taskId)" },
  reattach: { unit: "session", args: "(taskId)" },
  openChatFor: { unit: "session", args: "(taskId, opts?)" },
  openSessionPreview: { unit: "session", args: "(taskId)" },
  openGridSet: { unit: "session", args: "({mode, anchor, ids})" },
  openWatchMenu: { unit: "session", args: "(taskId)" },
  openRecords: { unit: "session", args: "(taskId)" },
  openTranscripts: { unit: "session", args: "(taskId)" },
  resumeOneClick: { unit: "session", args: "(task, {conversation, anyRunner})" },
  // ⇄ foreground / background (ledger T-031, T-032, S-011): the detail's ⇄
  // calls it; session asks for the deadline in its own dialog (the old page
  // used window.prompt, main.js:8915-8918) and calls sessionMode.
  switchRunMode: { unit: "session", args: "(task)" },
  // The runner picker for an ambiguous_runner rejection (S-009; the old
  // pickRunnerAndRetry, main.js:7127). One picker for every open that can be
  // ambiguous: session's one-tap resumes and manage's compose / Resume… /
  // cmdline `session new`. Answers Promise<{pin, agent} | null> — null when
  // cancelled; the caller re-issues its own request pinned to pin + agent.
  pickRunner: { unit: "session", args: "(candidates) → Promise<{pin, agent} | null>" },
  // manage
  openSession: { unit: "manage", args: "(spec)" },
  openResumeDialog: { unit: "manage", args: "(task)" },
  openRegrant: { unit: "manage", args: "(task, opts?)" },
  openParent: { unit: "manage", args: "(task)" },
  renameTask: { unit: "manage", args: "(task)" },
  openSchedules: { unit: "manage", args: "(opts?)" },
  openIssues: { unit: "manage", args: "(opts?)" },
  openCredentials: { unit: "manage", args: "(opts?)" },
  revokeCredential: { unit: "manage", args: "(id)" },
  openActionRun: { unit: "manage", args: "(task)" },
  showCredentialSecret: { unit: "manage", args: "(result)" },
  // data
  openFiles: { unit: "data", args: "(taskId, opts?)" },
  openGit: { unit: "data", args: "(taskId, opts?)" },
  openFilePreview: { unit: "data", args: "(spec)" },
  connsView: { unit: "data", args: "(opts?)" },
  topologyView: { unit: "data", args: "()" },
  forwardLsView: { unit: "data", args: "(opts?)" },
  execToOutput: { unit: "data", args: "(taskId, argv, opts)" },
};

const provided = new Map();

export function provide(unit, name, fn) {
  const d = INTENTS[name];
  if (!d) throw new Error(`intents: ${name} is not declared in kernel/intents.js`);
  if (d.unit !== unit) throw new Error(`intents: ${name} is provided by ${d.unit}, not ${unit}`);
  if (provided.has(name)) throw new Error(`intents: ${name} is already provided`);
  provided.set(name, fn);
}

export function isProvided(name) { return provided.has(name); }

export async function invoke(name, ...args) {
  if (!INTENTS[name]) throw new Error(`intents: ${name} is not declared`);
  const fn = provided.get(name);
  if (!fn) {
    pushNotice({ level: "warn", text: `未実装: ${name}(${INTENTS[name].unit})` });
    throw new Error(`未実装: ${name}`);
  }
  return fn(...args);
}
