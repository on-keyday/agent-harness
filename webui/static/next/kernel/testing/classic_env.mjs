// Import this FIRST in a node test whose module imports kernel/classic.js: it
// loads the ten classic scripts next/index.html loads, into this process's
// global scope, the way a browser does — each top-level `function` becomes a
// property of globalThis, which is what classic.js reads.
import fs from "node:fs";
import path from "node:path";
import vm from "node:vm";
import { STATIC } from "./source.mjs";

export const CLASSIC_ORDER = [
  "board.js", "task_models.js", "issue_models.js", "caps_request_models.js", "cmdline.js", "files.js", "graph.js",
  "reconnect.js", "lowbandwidth.js", "admin_models.js", "notify_models.js",
];

if (!globalThis.__nextClassicLoaded) {
  for (const f of CLASSIC_ORDER) {
    vm.runInThisContext(fs.readFileSync(path.join(STATIC, f), "utf8"), { filename: f });
  }
  globalThis.__nextClassicLoaded = true;
}
