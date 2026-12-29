// The manage unit (新規作成・resume の dialog・schedule / issue / credential / action・runner・権限).
//
// register() runs once the wasm bridge is ready (app.js). It fills this unit's
// views (shell.registerView), provides its intents (intents.provide) and
// contributes its command-line ctx keys (command.contribute) — architecture
// spec §3, §4.6, §4.8, §4.10.
import { registerView } from "../kernel/shell.js";
import { registerLayer } from "../kernel/layers.js";
import { provide } from "../kernel/intents.js";
import { contribute } from "../kernel/command.js";
import { tokenize } from "../kernel/classic.js";
import { compose, spawnDefaults, loadCapDefs, capDefs, scopeSpec, applyCapsSetDefaults, report } from "./state.js";
import { harness } from "./bridge.js";
import { capsLabelOf, scopeText } from "./caps_model.js";
import { setParentLine } from "./regrant_model.js";
import { sessionReq, openSession, routeAmbiguous } from "./session_open.js";
import { ComposeView } from "./compose.js";
import { SchedulesView, openSchedules, schedulesChanged } from "./schedules.js";
import { IssuesView, openIssues, issuesChanged } from "./issues.js";
import { IssueStatsView } from "./issue_stats.js";
import { WorkspacesView } from "./workspaces.js";
import { CredentialsView, openCredentials, revokeCredential, credentialsChanged } from "./credentials_view.js";
import { UsersView } from "./users.js";
import { OIDCView } from "./oidc.js";
import { registerCredentialIntents } from "./credentials.js";
import { ActionsView, openActionRun } from "./actions.js";
import { RunnersView } from "./runners.js";
import { PermsView } from "./perms.js";
import { openRegrant, openParent, renameTask } from "./task_dialogs.js";
import { openResumeDialog } from "./resume.js";
import { ManageLayer } from "./layer.js";

// A request sessionReq already built carries its presence flags; a bare spec
// from another unit (a one-click resume) is built here with the spawn
// defaults as its panel.
const built = (spec) => spec && Object.hasOwn(spec, "scopePresent") && Object.hasOwn(spec, "delegateCapsPresent");

// openSessionIntent: the command line passes a built request and routes an
// ambiguous runner itself (its own re-issue prints its own line). Another
// unit passes a spec; an ambiguous runner then opens the picker here, and the
// answer is null (the picker's pick opens it).
async function openSessionIntent(spec) {
  if (built(spec)) return openSession(spec);
  const req = sessionReq(spec || {});
  try {
    return await openSession(req);
  } catch (e) {
    if (routeAmbiguous(e, req)) return null;
    throw e;
  }
}

export function register() {
  loadCapDefs();
  harness.onOpenWarning((id, warning) => report(`resume ${id.slice(0, 8)}: ${warning}`, "warn"));

  registerView("manage", "compose", ComposeView);
  registerView("manage", "schedules", SchedulesView);
  registerView("manage", "issues", IssuesView);
  registerView("manage", "issuestats", IssueStatsView);
  registerView("manage", "workspaces", WorkspacesView);
  registerView("manage", "credentials", CredentialsView);
  registerView("manage", "users", UsersView);
  registerView("manage", "oidc", OIDCView);
  registerView("manage", "actions", ActionsView);
  registerView("manage", "runners", RunnersView);
  registerView("manage", "perms", PermsView);
  registerLayer("manage", ManageLayer);

  provide("manage", "openSession", openSessionIntent);
  provide("manage", "openResumeDialog", openResumeDialog);
  provide("manage", "openRegrant", openRegrant);
  provide("manage", "openParent", openParent);
  provide("manage", "renameTask", renameTask);
  provide("manage", "openSchedules", openSchedules);
  provide("manage", "openIssues", openIssues);
  provide("manage", "openCredentials", openCredentials);
  provide("manage", "revokeCredential", revokeCredential);
  provide("manage", "openActionRun", openActionRun);
  registerCredentialIntents();

  contribute("manage", {
    composeRepo: () => compose.get().repo || "",
    composeHost: () => compose.get().host || "",
    composeAgent: () => compose.get().agent || "",
    agentArgs: () => { const a = (compose.get().args || "").trim(); return a ? tokenize(a) : []; },
    sessionReq: (o) => sessionReq(o),
    setParentMessage: (id, swap, r) => setParentLine(id, swap, r),
    routeAmbiguous: (e, req, reissue) => routeAmbiguous(e, req, reissue),
    // The panel's values as `caps set-defaults` with no flags answers them
    // (cmdline.js reads capsLabel, scope, delegateCapsLabel, delegateScope,
    // spawnDepth, maxDescendants).
    spawnDefaults: () => {
      const a = spawnDefaults.get();
      const defs = capDefs();
      return {
        caps: a.caps, capsLabel: capsLabelOf(defs, a.caps), scope: scopeText(a.scope, scopeSpec, true),
        delegateCapsLabel: capsLabelOf(defs, a.deleg.caps), delegateScope: scopeText(a.deleg.scope, scopeSpec, false),
        spawnDepth: a.limits.depth || "unbounded", maxDescendants: a.limits.max || "unbounded",
      };
    },
    setSpawnDefaults: (parsed) => applyCapsSetDefaults(parsed),
    schedulesChanged: () => schedulesChanged(),
    issuesChanged: () => issuesChanged(),
    credentialsChanged: () => credentialsChanged(),
  });
}
