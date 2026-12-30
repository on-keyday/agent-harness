// The manage unit's wasm bridge declaration (architecture spec §4.4): every
// bridge function this unit calls, by name. A call to harness.<name> not
// listed here fails kernel/structure_test.mjs (B2); a name the bridge does
// not export fails it too (B1). actionFormCheck and actionTokenValid are
// also called by admin_models.js (classic) through window.harness itself.
import { bridgeFor } from "../kernel/bridge.js";

export const harness = bridgeFor("manage", [
  "actionFormCheck", "actionPutForm", "actionRemove", "actionTokenValid", "actionViews", "agentsUnbound", "capList",
  "capsAudit", "capsRequestDecide", "capsRequestForget", "capsRequestList", "condNameText", "credentialList", "credentialNew", "credentialRekey", "credentialRevoke",
  "issueArchive", "issueDecide", "issueEdit", "issueList", "issueNew", "issuePropose", "issueReopen", "issueRm", "issueUnarchive",
  "issueShow", "issueStatsCompute", "issueStatsRows", "parseAuthority", "parseCommand", "runnerDialAdd", "runnerDialRemove",
  "runnerDialViews", "runnerDrain", "runnerEnroll", "runnerServes", "runnerKeyViews", "runnerKickOffer", "runnerLog",
  "runnerUnenrollOffer", "runnerMaintOffer", "serverMaintOffer", "runnerRootsAdd", "runnerRootsSet", "runnerRootsRemove", "runnerMaxTasks", "runnerDataRoutes", "scheduleCreate", "scheduleDelete", "scheduleEdit", "scheduleEditArgs",
  "scheduleForm", "scheduleList", "scheduleRun", "scheduleShow", "scopeSpec", "serverDialRunner",
  "serverLog", "setCaps", "setParent", "onOpenWarning", "startInteractive", "storeKinds", "taskRename", "oidcList", "oidcProviderRm", "oidcProviderSet", "oidcSet",
  "userAdd", "userDisable", "userEnable", "userExpiry", "userInvite", "userList", "userLogins", "userRekey", "userRm", "userUnlink", "whatIf", "workspaceBlank", "workspaceCopies", "workspaceFormCheck",
  "workspaceOpen", "workspacePush", "workspaceRename", "workspaceRm",
]);
