// The manage unit (新規作成・resume の dialog・schedule / issue / credential / action・runner・権限).
//
// register() runs once the wasm bridge is ready (app.js). It fills this unit's
// views (shell.registerView), provides its intents (intents.provide) and
// contributes its command-line ctx keys (command.contribute) — architecture
// spec §3, §4.6, §4.8, §4.10.
import { provide } from "../kernel/intents.js";
import { pushNotice } from "../kit/notice.js";
import { registerCredentialIntents } from "./credentials.js";

// pending: an intent this unit has not implemented yet answers with a notice
// naming it, so a caller sees who owns it.
const pending = (name) => () => {
  pushNotice({ level: "info", text: `準備中: ${name}(manage)` });
};

export function register() {
  provide("manage", "openSession", pending("openSession"));
  provide("manage", "openResumeDialog", pending("openResumeDialog"));
  provide("manage", "openRegrant", pending("openRegrant"));
  provide("manage", "openParent", pending("openParent"));
  provide("manage", "renameTask", pending("renameTask"));
  provide("manage", "openSchedules", pending("openSchedules"));
  provide("manage", "openIssues", pending("openIssues"));
  provide("manage", "openCredentials", pending("openCredentials"));
  provide("manage", "revokeCredential", pending("revokeCredential"));
  provide("manage", "openActionRun", pending("openActionRun"));
  registerCredentialIntents();
}
