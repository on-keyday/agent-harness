// The manage unit's wasm bridge declaration (architecture spec §4.4): every
// bridge function this unit calls, by name. A call to harness.<name> not
// listed here fails kernel/structure_test.mjs (B2); a name the bridge does
// not export fails it too (B1). Seeded from the inventories; the unit's
// owner edits it to match the code.
import { bridgeFor } from "../kernel/bridge.js";

export const harness = bridgeFor("manage", [
  "startInteractive", "capList", "scopeSpec", "parseAuthority", "parseCommand", "setCaps",
  "setParent", "taskRename", "whatIf", "capsAudit", "capsAuditOrder", "scheduleCreate",
  "scheduleEdit", "scheduleDelete", "scheduleRun", "scheduleList", "scheduleShow", "scheduleForm",
  "scheduleEditArgs", "issueNew", "issueEdit", "issuePropose", "issueDecide", "issueReopen",
  "issueRm", "issueList", "issueShow", "credentialNew", "credentialRekey", "credentialList",
  "credentialRevoke", "actionViews", "actionPutForm", "actionFormCheck", "actionTokenValid",
  "actionRemove", "runnerKeyViews", "runnerDialViews", "runnerEnroll", "runnerUnenrollOffer",
  "runnerDialAdd", "runnerDialRemove", "serverDialRunner", "runnerKickOffer", "runnerLog",
  "serverLog",
]);
