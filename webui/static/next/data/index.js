// The data unit (ファイル・Git・Board・接続・HTML preview).
//
// register() fills this unit's views (shell.registerView), provides its 7
// intents (intents.provide) and contributes its 6 command-line ctx keys
// (command.contribute).
import { registerView } from "../kernel/shell.js";
import { registerLayer } from "../kernel/layers.js";
import { provide, invoke } from "../kernel/intents.js";
import { contribute } from "../kernel/command.js";
import { getState } from "../kernel/store.js";
import { html } from "../kit/html.js";
import { pushNotice } from "../kit/notice.js";
import { harness } from "./bridge.js";
import { fileTarget, gitTarget, connsFocus } from "./slices.js";
import { isFileTaskEligible } from "./files_model.js";
import { FilesView } from "./files.js";
import { GitView } from "./git.js";
import { BoardView } from "./board.js";
import { ConnsView } from "./conns.js";
import { MachinesView } from "./machines.js";
import { DataLayer, openPreviewOverlay } from "./preview.js";
import { FilePickHost, fileUI } from "./file_ui.js";
import { execToOutput } from "./exec.js";
import {
  findForwardEntry, toggleForwardTap, tapOpen,
  findExecEntry, toggleExecTap, execTapOpen,
} from "./taps.js";

// Exported marker for parity ledger D-027 (task_models.js classic reuse).
export function dataUnitReady() { return true; }

export function register() {
  registerView("data", "files", FilesView);
  registerView("data", "git", GitView);
  registerView("data", "board", BoardView);
  registerView("data", "conns", ConnsView);
  registerView("data", "machines", MachinesView);
  registerLayer("data", () => html`<${DataLayer} /><${FilePickHost} />`);

  provide("data", "openFiles", async (taskId, opts = {}) => {
    if (taskId) {
      const tasks = (getState().snap && getState().snap.tasks) || [];
      const found = tasks.find((t) => t.id === taskId);
      if (found && !isFileTaskEligible(found)) {
        pushNotice({ level: "warn", text: "終了または未起動の task のファイルは server 対応後に閲覧できます" });
        return;
      }
      fileTarget.set({ taskId, dir: (opts && opts.dir) || "", seq: Date.now() });
    }
    await invoke("navigate", "files");
  });

  provide("data", "openGit", async (taskId, opts = {}) => {
    if (taskId) {
      gitTarget.set({ taskId, sub: (opts && opts.sub) || "", opts: opts || {}, seq: Date.now() });
    }
    await invoke("navigate", "git");
  });

  provide("data", "openFilePreview", async (spec) => {
    openPreviewOverlay(spec || {});
  });

  // `conns` from the command line. With --trsf, --runner / --client aim the
  // reading and --watch paces it before the panel opens, as the classic page's
  // connsView did; dropping them opened the panel on the server, at 1s.
  provide("data", "connsView", async (opts = {}) => {
    let watchMs = 0;
    if (opts.trsf && opts.watch) {
      // Parsed in Go, by the time.ParseDuration the CLI uses.
      const p = harness.parseDurationMs(opts.watch);
      if (p.error) throw new Error(`conns --watch ${opts.watch}: ${p.error}`);
      watchMs = p.ms;
    }
    connsFocus.set({
      section: "conns",
      trsf: opts.trsf ? opts.trsf : null,
      runner: opts.trsf ? opts.runner || "" : "",
      client: opts.trsf ? opts.client || "" : "",
      watchMs,
      watchLabel: watchMs ? opts.watch : "",
      seq: Date.now(),
    });
    await invoke("navigate", "conns");
  });

  // `topology` from the command line.
  provide("data", "topologyView", async () => {
    await invoke("navigate", "machines");
    return "topology: showing the 機械 screen";
  });

  provide("data", "forwardLsView", async (opts = {}) => {
    connsFocus.set({ section: "forwards", trsf: null, seq: Date.now() });
    await invoke("navigate", "conns");
    // --drops asks the two ends of each forward, which the snapshot never does.
    const rows = opts.drops
      ? await harness.forwardList({ askEndpoints: true })
      : (getState().snap && getState().snap.forwards) || [];
    return rows.filter((f) => !opts.task || f.task === opts.task);
  });

  provide("data", "execToOutput", (taskId, argv, opts) => execToOutput(taskId, argv, opts));

  contribute("data", {
    fileUI,
    findForwardEntry,
    toggleForwardTap,
    tapOpen,
    findExecEntry,
    toggleExecTap,
    execTapOpen,
  });
}
