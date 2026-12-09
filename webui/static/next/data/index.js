// The data unit (ファイル・Git・Board・接続・HTML preview).
//
// register() fills this unit's views (shell.registerView), provides its 6
// intents (intents.provide) and contributes its 6 command-line ctx keys
// (command.contribute).
import { registerView } from "../kernel/shell.js";
import { registerLayer } from "../kernel/layers.js";
import { provide, invoke } from "../kernel/intents.js";
import { contribute } from "../kernel/command.js";
import { getState } from "../kernel/store.js";
import { pushNotice } from "../kit/notice.js";
import { harness } from "./bridge.js";
import { fileTarget, gitTarget, connsFocus } from "./slices.js";
import { isFileTaskEligible } from "./files_model.js";
import { FilesView } from "./files.js";
import { GitView } from "./git.js";
import { BoardView } from "./board.js";
import { ConnsView } from "./conns.js";
import { DataLayer, openPreviewOverlay } from "./preview.js";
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
  registerLayer("data", DataLayer);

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

  provide("data", "connsView", async (opts = {}) => {
    connsFocus.set({ section: "conns", trsf: opts && opts.trsf ? opts.trsf : null, seq: Date.now() });
    await invoke("navigate", "conns");
  });

  provide("data", "forwardLsView", async (opts = {}) => {
    connsFocus.set({ section: "forwards", trsf: null, seq: Date.now() });
    await invoke("navigate", "conns");
    if (opts && opts.askEndpoints) {
      return harness.forwardList({ askEndpoints: true });
    }
    return (getState().snap && getState().snap.forwards) || [];
  });

  provide("data", "execToOutput", (taskId, argv, opts) => execToOutput(taskId, argv, opts));

  contribute("data", {
    findForwardEntry,
    toggleForwardTap,
    tapOpen,
    findExecEntry,
    toggleExecTap,
    execTapOpen,
  });
}
