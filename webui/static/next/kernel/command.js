// The command line's dispatch (architecture spec §4.8): the classic
// runVerbCommand(tokens, ctx) of cmdline.js — the same code the old page runs
// and webui/static/cmd_test.mjs drives against the real bridge — with a ctx
// built here.
//
// CTX names every key cmdline.js reads (kernel/structure_test.mjs, K1, checks
// the set against `ctx.<key>` in cmdline.js) and where its value comes from:
//   "kernel"          supplied here;
//   "intent:<name>"   kernel/intents.js invoke(<name>, ...);
//   "<unit>"          contributed by that unit's index.js through contribute().
// A key whose unit has not contributed yet throws "未実装" when cmdline.js
// calls it, which the command line prints as an error.
import { bridgeFor } from "./bridge.js";
import { getState, defineSlice } from "./store.js";
import { invoke } from "./intents.js";
import { runVerbCommand, tokenize } from "./classic.js";

// cmdline.js reaches the bridge as ctx.harness.<name>; these are those names
// (structure_test.mjs, K2, checks the list against cmdline.js).
const commandHarness = bridgeFor("command", [
  "actionList", "actionPut", "actionRemove", "awaitIdle", "awaitIdleKill", "awaitIdleList",
  "awaitProgress", "cancel", "capsAuditText", "capsCatalog", "capsReachText", "capsRequestDecide",
  "capsRequestForget", "capsRequestList", "capsWhatIfText",
  "credentialList", "credentialNew", "credentialRekey", "credentialRevoke", "execRunKill",
  "execRunList", "forwardKill", "help", "issueClose", "issueDecide", "issueEdit", "issueList",
  "issueNew", "issuePropose", "issueReopen", "issueRm", "issueShow", "issueStats", "list", "parseAuthority",
  "parseCommand", "parseDurationMs", "parseGit", "prune", "restore", "runnerDialAdd",
  "runnerDialList", "runnerDialRemove", "runnerDrain", "runnerEnroll", "runnerServes", "runnerKeys", "runnerKick", "runnerLog",
  "runnerUnenroll", "runnerUpdate", "runnerMaint", "runnerRootsAdd", "runnerRootsSet", "runnerRootsRemove", "runnerMaxTasks", "runnerDataRoutes", "serverMaint", "scheduleCreate", "scheduleDelete", "scheduleEdit", "scheduleList",
  "scheduleRun", "scheduleShow", "serverDialRunner", "serverLog", "setCaps", "setParent", "streamAnswer",
  "streamApprove", "streamFinish", "streamInterrupt", "streamTurn", "taskRename",
  "userAdd", "userDisable", "userEnable", "userExpiry", "userInvite", "userList", "userLogins", "userRekey", "userRm", "userUnlink",
  "logout", "oidcList", "oidcProviderRm", "oidcProviderSet", "oidcSet",
]);

export const CTX = {
  harness: "kernel",
  echo: "kernel",
  allFinished: "kernel",
  forwards: "kernel",
  execs: "kernel",
  refreshSnapshot: "intent:refreshSnapshot",
  openSession: "intent:openSession",
  openChatFor: "intent:openChatFor",
  openSessionPreview: "intent:openSessionPreview",
  openGridSet: "intent:openGridSet",
  overviewView: "intent:overviewView",
  connsView: "intent:connsView",
  topologyView: "intent:topologyView",
  forwardLsView: "intent:forwardLsView",
  openGit: "intent:openGit",
  fileUI: "data",
  credentialSecret: "intent:showCredentialSecret",
  loggedOut: "intent:loggedOut",
  execRunToOutput: "intent:execToOutput",
  composeRepo: "manage",
  composeHost: "manage",
  composeAgent: "manage",
  agentArgs: "manage",
  sessionReq: "manage",
  setParentMessage: "manage",
  routeAmbiguous: "manage",
  spawnDefaults: "manage",
  setSpawnDefaults: "manage",
  schedulesChanged: "manage",
  issuesChanged: "manage",
  credentialsChanged: "manage",
  filteredTaskRows: "tasks",
  chatTaskID: "session",
  findForwardEntry: "data",
  toggleForwardTap: "data",
  tapOpen: "data",
  findExecEntry: "data",
  toggleExecTap: "data",
  execTapOpen: "data",
};

// The command output, newest last, bounded like the old pane (2000 lines).
export const MAX_OUTPUT_LINES = 2000;
const output = defineSlice("kernel", "commandOutput", []);
export const commandOutput = { get: output.get, id: output.id };

export function echo(text) {
  const lines = String(text).split("\n");
  const next = [...output.get(), ...lines];
  output.set(next.length > MAX_OUTPUT_LINES ? next.slice(next.length - MAX_OUTPUT_LINES) : next);
}

export function clearOutput() { output.set([]); }

// The run history, newest first. It lives for the page's lifetime only (K5): a
// line may carry a secret, so it is not written to storage.
const history = defineSlice("kernel", "commandHistory", []);
export const commandHistory = { get: history.get, id: history.id };

// pushHistory: no repeat, at most max.
export function pushHistory(list, line, max = 50) {
  return [line, ...list.filter((h) => h !== line)].slice(0, max);
}

// echoCommand starts a run's block in the output and puts its line in the
// history. The line is one the box can run again: a button that starts a run
// passes the whole command, not a shortened form of it.
export function echoCommand(line) {
  history.set(pushHistory(history.get(), line));
  echo(`> ${line}`);
}

export function clearHistory() { history.set([]); }

const contributed = new Map();

// contribute(unit, {key: fn}): a unit supplies the ctx keys CTX assigns to it.
export function contribute(unit, fns) {
  for (const [key, fn] of Object.entries(fns)) {
    if (CTX[key] !== unit) throw new Error(`command: ctx.${key} belongs to ${CTX[key] || "nobody"}, not ${unit}`);
    if (contributed.has(key)) throw new Error(`command: ctx.${key} is already contributed`);
    contributed.set(key, fn);
  }
}

function buildCtx() {
  const ctx = {};
  for (const [key, src] of Object.entries(CTX)) {
    if (key === "harness") {
      Object.defineProperty(ctx, "harness", { get: () => commandHarness });
    } else if (key === "echo") {
      ctx.echo = (text) => echo(text);
    } else if (key === "allFinished") {
      ctx.allFinished = () => getState().allFinished;
    } else if (key === "forwards") {
      ctx.forwards = () => (getState().snap && getState().snap.forwards) || [];
    } else if (key === "execs") {
      ctx.execs = () => (getState().snap && getState().snap.execs) || [];
    } else if (src.startsWith("intent:")) {
      const name = src.slice("intent:".length);
      ctx[key] = (...args) => invoke(name, ...args);
    } else {
      ctx[key] = (...args) => {
        const fn = contributed.get(key);
        if (!fn) throw new Error(`未実装: ctx.${key}(${src})`);
        return fn(...args);
      };
    }
  }
  return ctx;
}

const ctx = buildCtx();

// runCommand runs one typed line the way the old page's runCmd did
// (main.js:4900-4915): echo it, run it, print what it returned (a case that
// reported through ctx.echo returns undefined), refresh the snapshot. Resolves
// to whether it ran without an error; the output cannot tell a caller that, as
// it may be cleared or cut to MAX_OUTPUT_LINES while the command runs.
export async function runCommand(line) {
  const text = String(line).trim();
  if (!text) return true;
  echoCommand(text);
  try {
    const out = await runVerbCommand(tokenize(text), ctx);
    if (out !== undefined) echo(out);
    invoke("refreshSnapshot").catch(() => {});
    return true;
  } catch (e) {
    echo(`error: ${e.message}`);
    return false;
  }
}
