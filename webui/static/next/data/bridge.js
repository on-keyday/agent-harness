// The data unit's wasm bridge declaration (architecture spec §4.4): every
// bridge function this unit calls, by name. A call to harness.<name> not
// listed here fails kernel/structure_test.mjs (B2); a name the bridge does
// not export fails it too (B1). Seeded from the inventories; the unit's
// owner edits it to match the code.
import { bridgeFor } from "../kernel/bridge.js";

export const harness = bridgeFor("data", [
  "fileLs", "fileDelete", "fileMkdir", "filePushBytes", "filePullBytes", "filePullBytesRange",
  "filePullDirBytes", "fileEditLoad", "fileEditCommit", "fileEditEncode", "gitQuery", "parseGit",
  "boardTopics", "boardRead", "boardThread", "boardPurge", "boardRetract", "boardContactsClear",
  "boardMembership", "boardJoinable", "boardSend", "boardWake", "boardRetain", "boardFlush",
  "boardArchive", "boardArchives", "boardArchiveRead", "boardArchivePurge", "boardUnretain",
  "boardRetainable", "boardRetractThread", "boardPurgeThread", "boardSubscribers", "forwardKill",
  "forwardTap", "forwardList", "execTap", "execRun", "execArgvText", "execRunList", "execRunKill",
  "awaitIdleList", "awaitIdleKill", "trsfState", "parseDurationMs", "rawOpen", "rawSend",
  "topology", "rawSendHTTP", "rawClose", "httpFetch", "previewPinOpen", "previewPinFetch", "previewPinClose",
]);
