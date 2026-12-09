// The module entry of the next WebUI (architecture spec §3, §4.1).
//
// hooks.js first: it defines the 17 window.harness_* the wasm calls, and Go
// skips a hook that is not defined yet. The shell is drawn before the wasm
// loads; the four units register once the bridge is ready.
import "./kernel/hooks.js";
import { mountShell } from "./kernel/shell.js";
import { startKernel } from "./kernel/runtime.js";
import { register as registerTasks } from "./tasks/index.js";
import { register as registerSession } from "./session/index.js";
import { register as registerManage } from "./manage/index.js";
import { register as registerData } from "./data/index.js";

mountShell(document.getElementById("root"));
startKernel({
  onBridgeReady() {
    registerTasks();
    registerSession();
    registerManage();
    registerData();
  },
});
