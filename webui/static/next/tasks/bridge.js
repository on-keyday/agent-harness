// The tasks unit's wasm bridge declaration (architecture spec §4.4): every
// bridge function this unit calls, by name. A call to harness.<name> not
// listed here fails kernel/structure_test.mjs (B2); a name the bridge does
// not export fails it too (B1).
//
//   orderTasks      the list's order and groups (cli.OrderTasks)
//   reachOf         reach mode (tasks:F3, C26)
//   influenceOf     the influence view: what acts on a task, what it acts on
//   capsAuditOrder  権限で強調's selector (tasks:F2)
//   cancel          ✕ Cancel (tasks:C35)
//   progressClear   🧹 進捗を消す (tasks:C12)
//   sessionMode     ⇄ foreground / background (tasks:C13, C14)
//   restorable      the 削除済み list: what a prune forgot and a restore could put back
//   restore         復元 (the ids come from restorable)
//   prune           🧹 整理: forget the finished tasks picked in the list
//   transcriptLastMessage  情報's "last message" row: the agent's last text (issue b3f4bca4)
//   transcriptTiming       情報's 時間 row: where the newest session's time went (issue 8e590833)
//   transcriptUsage        情報's トークン row: the tokens the task used (issue 4da8d0ab)
import { bridgeFor } from "../kernel/bridge.js";

export const harness = bridgeFor("tasks", [
  "orderTasks", "reachOf", "influenceOf", "capsAuditOrder", "cancel", "progressClear", "sessionMode",
  "restorable", "restore", "prune", "transcriptLastMessage", "transcriptTiming", "transcriptUsage",
]);
