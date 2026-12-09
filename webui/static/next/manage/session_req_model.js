// The one request shape harness.startInteractive consumes (ported from the old
// page's sessionReq, main.js:391-480). Every session request — 新規作成, the
// command line's `session new`, a resume, the runner picker's retry — is built
// here, so the JS↔Go key names cannot drift. Keys MUST match
// cmd/harness-webui-wasm/main.go's opts.Get("…") names.
//
// panel is the spawn defaults in flag form (caps_model.authorityFlags): what a
// FRESH spawn carries when the caller did not type the half. A resume re-grants
// only what the caller gave (resumeRegrantFlags), never the panel's leftovers —
// silently applying it to a resumed task is the invisible rewrite
// scope_present exists to prevent.
import { resumeRegrantFlags, sessionScopeFields } from "../kernel/classic.js";

export function sessionRequest({
  repo = "", task = "", host = "", runner = "", ip = "", agent = "",
  agentArgs = [], resumeTaskId = "", resumeConversation = false,
  eventStream = false, resumeExact = false,
  caps = null, scope = null, scopeFor = null, grantConditions = null,
  delegateCaps = null, delegateScope = null,
  spawnDepth = null, maxDescendants = null,
  prompt = "", runMode = "", deadlineMs = 0, quietMs = 0,
  blockedMs = 0, queueTimeoutMs = 0, turnEnd = "",
  rows = 0, cols = 0, record = "", oneshot = false,
  pty = "", worktree = "", inject = "", detached = false,
} = {}, panel) {
  // An exact resume takes the task's recorded agent, args, prompt, --oneshot,
  // caps and scope, and the server refuses a request carrying any of them.
  if (resumeExact) {
    agent = "";
    agentArgs = [];
    prompt = "";
    oneshot = false;
  }
  const req = {
    repo, task, host, agent,
    agentArgs,
    resumeTaskId,
    resumeConversation,
    eventStream,
    // A typed --caps wins over the panel (the declaration's ladder: flag beats
    // surface context).
    caps: caps !== null ? caps : panel.capsMask,
    ...sessionScopeFields({ resumeTaskId, scope, scopeFor, grantConditions },
      { scope: panel.scope, scopeFor: panel.scopeFor, grantConditions: panel.grantConditions }),
    ...resumeRegrantFlags({ resumeTaskId, resumeExact, caps, scope, scopeFor }),
    // The bound and the limits: a typed flag wins, and only a typed flag
    // re-grants on a resume.
    delegateCaps: delegateCaps !== null ? delegateCaps : panel.delegateCapsMask,
    delegateScope: delegateScope !== null ? delegateScope : panel.delegateScope,
    delegateCapsPresent: delegateCaps !== null && !!resumeTaskId && !resumeExact,
    delegateScopePresent: !!resumeTaskId && !resumeExact && delegateScope !== null,
    spawnDepth: spawnDepth !== null ? spawnDepth : panel.spawnDepth,
    maxDescendants: maxDescendants !== null ? maxDescendants : panel.maxDescendants,
    spawnDepthPresent: !!resumeTaskId && !resumeExact && spawnDepth !== null,
    maxDescendantsPresent: !!resumeTaskId && !resumeExact && maxDescendants !== null,
    resumeExact,
    prompt, runMode, deadlineMs, quietMs, blockedMs, queueTimeoutMs, turnEnd,
    rows, cols,
    record,
    oneshot: !!oneshot,
    pty,
    worktree, inject,
    detached: !!detached,
  };
  if (runner) req.runner = runner;
  if (ip) req.ip = ip;
  return req;
}

// openKind: how a request opens (openSession, main.js:7227-7264): queued in
// background or opened detached (nothing mounts), streamed into the chat, or
// attached to the shared terminal.
export function openKind(req) {
  if (req.runMode === "background" || (req.detached && !req.eventStream)) return "detached";
  if (req.eventStream) return "chat";
  return "terminal";
}

// retryRequest: the runner picker's re-issue of a request refused as
// ambiguous_runner, pinned by the candidate's pin and with the picked agent;
// host and ip cleared, since the pin is unambiguous even when a hostname is
// not (main.js:7119-7126, 7178-7180).
export function retryRequest(baseReq, candidate, agent) {
  return { ...baseReq, host: "", ip: "", runner: candidate.pin, agent };
}
