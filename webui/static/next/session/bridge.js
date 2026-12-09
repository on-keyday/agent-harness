// The session unit's wasm bridge declaration (architecture spec §4.4): every
// bridge function this unit calls, by name. A call to harness.<name> not
// listed here fails kernel/structure_test.mjs (B2); a name the bridge does
// not export fails it too (B1).
//
// sendInteractive / resizeInteractive / detachInteractive / previewInput /
// previewStop / questionSummary / questionComplete / orderTasks are
// synchronous; the rest answer Promises. bridgeFor passes either through.
import { bridgeFor } from "../kernel/bridge.js";

export const harness = bridgeFor("session", [
  // the shared terminal (terminal.js)
  "attachSession", "startInteractive", "sendInteractive", "resizeInteractive", "detachInteractive",
  "sessionMode",
  // preview / grid panes (pane.js); probeConnection for reconnect.js's retryTimedOutStart
  "previewStart", "previewInput", "previewStop", "probeConnection", "gridSet", "orderTasks",
  // event-stream chat and stream cells (stream.js)
  "streamStart", "streamStop", "streamPaneStart", "streamPaneStop", "streamTurn", "streamApprove",
  "streamAnswer", "streamInterrupt", "streamFinish", "questionSummary", "questionComplete",
  // records (records.js)
  "recordList", "recordGet", "recordDelete", "recordKeep", "recordSwitch",
  "transcriptSessions", "transcriptFiles", "transcriptGet",
  // notifications and watchers (notify.js)
  "watchNotifications", "sendNotification", "awaitIdle", "awaitProgress", "awaitIdleKill",
]);
