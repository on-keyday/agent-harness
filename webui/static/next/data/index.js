// The data unit (ファイル・Git・Board・接続・HTML preview).
//
// register() runs once the wasm bridge is ready (app.js). It fills this unit's
// views (shell.registerView), provides its intents (intents.provide) and
// contributes its command-line ctx keys (command.contribute).
import { provide } from "../kernel/intents.js";
import { pushNotice } from "../kit/notice.js";

function pending(name) {
  pushNotice({ level: "info", text: `準備中: ${name}(data)` });
}

export function register() {
  provide("data", "openFiles", () => pending("openFiles"));
  provide("data", "openGit", () => pending("openGit"));
  provide("data", "openFilePreview", () => pending("openFilePreview"));
  provide("data", "connsView", () => pending("connsView"));
  provide("data", "forwardLsView", () => pending("forwardLsView"));
  provide("data", "execToOutput", () => pending("execToOutput"));
}
