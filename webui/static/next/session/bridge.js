// The session unit's wasm bridge declaration (architecture spec §4.4): every
// bridge function this unit calls, by name. A call to harness.<name> not
// listed here fails kernel/structure_test.mjs (B2); a name the bridge does
// not export fails it too (B1). Seeded from the inventories; the unit's
// owner edits it to match the code.
import { bridgeFor } from "../kernel/bridge.js";

export const harness = bridgeFor("session", [
  "overview", "gridSet", "attachSession", "sendInteractive", "resizeInteractive",
  "detachInteractive", "sessionMode", "previewStart", "previewInput", "previewStop", "streamStart",
  "streamStop", "streamPaneStart", "streamPaneStop", "streamTurn", "streamApprove", "streamAnswer",
  "streamInterrupt", "streamFinish", "questionSummary", "questionComplete", "recordList",
  "recordGet", "recordDelete", "recordKeep", "recordSwitch", "transcriptSessions",
  "transcriptFiles", "transcriptGet", "watchNotifications", "sendNotification", "awaitIdle",
  "awaitProgress", "awaitIdleList", "awaitIdleKill", "parseDurationMs",
]);
